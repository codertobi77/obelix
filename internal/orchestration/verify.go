package orchestration

import (
	"fmt"
	"strings"

	"github.com/obelix-agency/obelix/internal/storage"
	"github.com/obelix-agency/obelix/internal/verify"
	"github.com/obelix-agency/obelix/internal/workflow"
	"github.com/obelix-agency/obelix/internal/workspace"
)

// runVerification executes the controlled checks of a step after a
// successful attempt and before the step may advance. The report is always
// attached as an artifact; a required failure fails the attempt and no
// approval can promote it. Verification must be read-only: if a command
// changed the workspace the captured change set is no longer trustworthy
// and the step fails rather than recording a stale record.
func (e *Engine) runVerification(proj *storage.Project, run *storage.WorkflowRun, task storage.Task, step workflow.Step, ws *workspace.Workspace, change *capturedChange) error {
	if e.deps.Verifier == nil {
		return nil
	}
	checks := verify.ChecksForStep(e.deps.Cfg, e.deps.Verifier.Registry, proj.RootPath, string(step.State))
	if len(checks) == 0 {
		return nil
	}
	in := verify.Input{
		Project:     proj,
		RunID:       run.ID,
		TaskID:      task.ID,
		AttemptID:   attemptID(task),
		Step:        string(step.State),
		ProjectRoot: proj.RootPath,
		Cfg:         e.deps.Cfg,
		Files:       nil,
	}
	if ws != nil {
		in.WorkspacePath = ws.Path
		in.WorkspaceMode = ws.Mode
	}
	if change != nil {
		in.ChangeSetID = change.ID
		in.ChangeSet = change.Set
		in.Files = change.Files
	}
	report, err := e.deps.Verifier.Run(e.executionContext(), in, checks)
	if err != nil {
		return fmt.Errorf("verification could not be recorded: %w", err)
	}
	if e.deps.Artifacts != nil {
		if _, err := e.deps.Artifacts.Save(proj, "verification", string(step.State), report.Markdown(string(step.State)), run.ID); err != nil {
			return fmt.Errorf("save verification artifact: %w", err)
		}
	}
	if !report.Passed() {
		return fmt.Errorf("verification failed: %s", describeVerificationFailures(report.Failures()))
	}
	if ws != nil && change != nil {
		if err := e.deps.Workspaces.Verify(ws.Path, change.Files); err != nil {
			return fmt.Errorf("a verification command modified the workspace: %w", err)
		}
	}
	return nil
}

// describeVerificationFailures renders the blocking checks of a report as
// one bounded error message.
func describeVerificationFailures(failures []verify.Result) string {
	parts := make([]string, 0, len(failures))
	for _, res := range failures {
		part := fmt.Sprintf("%s (%s): %s", res.CheckID, res.Status, res.Summary)
		if len(res.Details) > 0 {
			part += ": " + strings.Join(res.Details, "; ")
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return "required checks did not pass"
	}
	return strings.Join(parts, " | ")
}
