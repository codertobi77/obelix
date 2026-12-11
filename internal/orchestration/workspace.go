package orchestration

import (
	"encoding/json"
	"fmt"

	"github.com/obelix-agency/obelix/internal/artifact"
	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/storage"
	"github.com/obelix-agency/obelix/internal/workflow"
	"github.com/obelix-agency/obelix/internal/workspace"
)

// workspaceNote renders the isolated working tree for the mission context.
func workspaceNote(ws *workspace.Workspace) string {
	if ws == nil {
		return ""
	}
	return fmt.Sprintf("%s (%s)", ws.Path, ws.Mode)
}

// saveWorkspace persists the baseline of an isolated attempt before the
// agent runs. The inventory hash is the reference used by the change set.
func (e *Engine) saveWorkspace(ws *workspace.Workspace, proj *storage.Project, run *storage.WorkflowRun, task storage.Task, step workflow.Step, attemptID string) error {
	status := "copied"
	if ws.Mode == workspace.ModeGitWorktree {
		status = "clean"
	}
	return e.deps.Store.CreateWorkspaceSnapshot(storage.WorkspaceSnapshot{
		ID:            ws.ID,
		ProjectID:     proj.ID,
		RunID:         run.ID,
		TaskID:        task.ID,
		AttemptID:     attemptID,
		Step:          string(step.State),
		Mode:          ws.Mode,
		Path:          ws.Path,
		BaseRef:       ws.BaseRef,
		Branch:        ws.Branch,
		Status:        status,
		Files:         len(ws.Baseline.Files),
		Bytes:         ws.Baseline.Total,
		InventoryHash: ws.BaselineHash,
		CreatedAt:     core.FormatTime(e.deps.Clock()),
	})
}

// capturedChange is the durable result of one captured attempt: the
// persisted identity, the in-memory change set and its file rows (used by
// the verifier while the workspace still exists).
type capturedChange struct {
	ID        string
	AttemptID string
	Set       *workspace.ChangeSet
	Files     []storage.ChangedFile
}

// captureChangeSet records what the attempt changed, verifies it against
// the workspace and attaches a human-readable summary artifact. The patch
// and per-file rows are bounded; the full content stays in the workspace.
func (e *Engine) captureChangeSet(proj *storage.Project, run *storage.WorkflowRun, task storage.Task, step workflow.Step, attempt int, agentID string, ws *workspace.Workspace) (*capturedChange, error) {
	cs, err := e.deps.Workspaces.Capture(ws)
	if err != nil {
		return nil, fmt.Errorf("capture change set: %w", err)
	}
	now := core.FormatTime(e.deps.Clock())
	changeSetID := core.NewID("chs")
	added, modified, deleted, renamed := cs.Counts()
	findings, err := json.Marshal(cs.Findings)
	if err != nil {
		return nil, fmt.Errorf("encode findings: %w", err)
	}
	record := storage.ChangeSet{
		ID:             changeSetID,
		ProjectID:      proj.ID,
		RunID:          run.ID,
		TaskID:         task.ID,
		AttemptID:      attemptID(task),
		Step:           string(step.State),
		WorkspaceID:    ws.ID,
		AgentID:        agentID,
		Status:         storage.ChangeSetCaptured,
		FilesAdded:     added,
		FilesModified:  modified,
		FilesDeleted:   deleted,
		FilesRenamed:   renamed,
		PatchSHA256:    cs.PatchSHA256,
		AfterHash:      cs.AfterHash,
		PatchTruncated: cs.PatchTruncated,
		Patch:          cs.Patch,
		Findings:       string(findings),
		CreatedAt:      now,
	}
	files := make([]storage.ChangedFile, 0, len(cs.Files()))
	for _, change := range cs.Files() {
		files = append(files, storage.ChangedFile{
			ID:             core.NewID("chf"),
			ChangeSetID:    changeSetID,
			Path:           change.Path,
			PreviousPath:   change.PreviousPath,
			Status:         change.Status,
			Binary:         change.Binary,
			Mode:           change.Mode,
			Size:           change.Size,
			SHA256:         change.SHA256,
			PreviousSHA256: change.PreviousSHA256,
			Patch:          change.Patch,
			Note:           change.Note,
			CreatedAt:      now,
		})
	}
	if err := e.deps.Store.CreateChangeSet(record, files); err != nil {
		return nil, err
	}
	status := storage.ChangeSetVerified
	if err := e.deps.Workspaces.Verify(ws.Path, files); err != nil {
		status = storage.ChangeSetFailed
		if serr := e.deps.Store.SetChangeSetStatus(changeSetID, status); serr != nil {
			return nil, fmt.Errorf("change set verification: %w; also recording failed status: %v", err, serr)
		}
		return nil, fmt.Errorf("change set verification: %w", err)
	}
	if err := e.deps.Store.SetChangeSetStatus(changeSetID, status); err != nil {
		return nil, err
	}
	if err := e.deps.Store.SetWorkspaceState(ws.ID, storage.WorkspaceStateCaptured); err != nil {
		return nil, fmt.Errorf("record workspace state: %w", err)
	}
	if e.deps.Artifacts != nil {
		summary := cs.SummaryMarkdown(proj.ID, run.ID, string(step.State))
		if _, err := e.deps.Artifacts.SaveWith(proj, artifact.Options{
			Kind: "change-set", SubDir: string(step.State), Content: summary, RunID: run.ID,
			Format: artifact.Markdown,
			Provenance: artifact.Provenance{
				Producer: "obelix", Step: string(step.State), TaskID: task.ID,
				AttemptID: attemptID(task), ChangeSetID: changeSetID, Source: "engine",
			},
		}); err != nil {
			return nil, fmt.Errorf("save change set artifact: %w", err)
		}
	}
	return &capturedChange{ID: changeSetID, AttemptID: attemptID(task), Set: cs, Files: files}, nil
}
