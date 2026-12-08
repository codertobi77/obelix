package orchestration

import (
	"fmt"
	"strings"

	"github.com/obelix-agency/obelix/internal/artifact"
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
	in := e.verificationInput(proj, run, task, step, ws, change)
	if in.WorkspacePath == "" {
		// Steps that do not own a workspace (Quality Assurance, Security
		// Review, Delivery) verify the change set captured by the latest
		// Development attempt: integrity and secret checks need that
		// context and must inspect the same tree the agent reported on.
		cs, wsPath, files, err := e.latestChangeContext(run.ID)
		if err != nil {
			return fmt.Errorf("verification context: %w", err)
		}
		if cs != nil {
			in.ChangeSetID = cs.ID
			in.ChangeSet = verifyChangeSet(cs)
			in.WorkspacePath = wsPath
			in.Files = files
		}
	}
	return e.runCheckSuite(proj, run, task, step, in, checks, "verification", ws, change)
}

// runPreAgentChecks executes the checks a step declares as prerequisites to
// the agent call (for example build and tests before Quality Assurance is
// asked to write a report). A required failure fails the attempt before the
// agent is ever launched, so the report cannot be written on a broken tree.
//
// Quality Assurance and Security Review do not run in a fresh Development
// workspace: they inspect the change set captured by the latest Development
// attempt. The change set and its workspace are resolved from the run.
func (e *Engine) runPreAgentChecks(proj *storage.Project, run *storage.WorkflowRun, task storage.Task, step workflow.Step) error {
	if e.deps.Verifier == nil || e.deps.Cfg == nil {
		return nil
	}
	names := e.deps.Cfg.Verification.PreAgent[string(step.State)]
	if len(names) == 0 {
		return nil
	}
	checks := verify.Checks(e.deps.Cfg, e.deps.Verifier.Registry, proj.RootPath, names)
	if len(checks) == 0 {
		return nil
	}
	in := verify.Input{
		Project:     proj,
		Store:       e.deps.Store,
		RunID:       run.ID,
		TaskID:      task.ID,
		AttemptID:   attemptID(task),
		Step:        string(step.State),
		ProjectRoot: proj.RootPath,
		Cfg:         e.deps.Cfg,
		Clock:       e.deps.Clock,
	}
	if cs, ws, files, err := e.latestChangeContext(run.ID); err != nil {
		return fmt.Errorf("pre-agent verification context: %w", err)
	} else if cs != nil {
		in.ChangeSetID = cs.ID
		in.ChangeSet = verifyChangeSet(cs)
		in.WorkspacePath = ws
		in.Files = files
	}
	if err := e.runCheckSuite(proj, run, task, step, in, checks, "pre-verification", nil, nil); err != nil {
		return fmt.Errorf("pre-agent checks: %w", err)
	}
	return nil
}

// verifyChangeSet rebuilds the part of a workspace change set that the
// integrity checker needs from its persisted row. The full workspace
// change set is not stored, but the patch and its hash are.
func verifyChangeSet(cs *storage.ChangeSet) *workspace.ChangeSet {
	if cs == nil {
		return nil
	}
	return &workspace.ChangeSet{Patch: cs.Patch, PatchSHA256: cs.PatchSHA256}
}

// verificationInput builds the input of a post-attempt verification.
func (e *Engine) verificationInput(proj *storage.Project, run *storage.WorkflowRun, task storage.Task, step workflow.Step, ws *workspace.Workspace, change *capturedChange) verify.Input {
	in := verify.Input{
		Project:     proj,
		Store:       e.deps.Store,
		RunID:       run.ID,
		TaskID:      task.ID,
		AttemptID:   attemptID(task),
		Step:        string(step.State),
		ProjectRoot: proj.RootPath,
		Cfg:         e.deps.Cfg,
		Clock:       e.deps.Clock,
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
	return in
}

// latestChangeContext returns the most recent change set of a run with the
// path of its workspace snapshot. It is used by steps that inspect the work
// of an earlier Development attempt instead of producing their own.
func (e *Engine) latestChangeContext(runID string) (change *storage.ChangeSet, workspacePath string, files []storage.ChangedFile, err error) {
	sets, err := e.deps.Store.ListRunChangeSets(runID)
	if err != nil {
		return nil, "", nil, err
	}
	for i := len(sets) - 1; i >= 0; i-- {
		cs := sets[i]
		if cs.WorkspaceID == "" {
			continue
		}
		snap, err := e.deps.Store.GetWorkspaceSnapshot(cs.WorkspaceID)
		if err != nil || snap.Path == "" {
			continue
		}
		changed, err := e.deps.Store.ListChangedFiles(cs.ID)
		if err != nil {
			return nil, "", nil, err
		}
		return &cs, snap.Path, changed, nil
	}
	return nil, "", nil, nil
}

// runCheckSuite runs and persists one suite, attaches its Markdown report
// as an artifact, fails on a required failure and re-verifies the workspace
// after commands so a check cannot silently mutate the captured change set.
func (e *Engine) runCheckSuite(proj *storage.Project, run *storage.WorkflowRun, task storage.Task, step workflow.Step, in verify.Input, checks []verify.Check, kind string, ws *workspace.Workspace, change *capturedChange) error {
	report, err := e.deps.Verifier.Run(e.executionContext(), in, checks)
	if err != nil {
		return fmt.Errorf("verification could not be recorded: %w", err)
	}
	if e.deps.Artifacts != nil {
		if _, err := e.deps.Artifacts.SaveWith(proj, artifact.Options{
			Kind: kind, SubDir: string(step.State), Content: report.Markdown(string(step.State)), RunID: run.ID,
			Format: artifact.Markdown,
			Provenance: artifact.Provenance{
				Producer: "obelix", Step: string(step.State), TaskID: task.ID,
				AttemptID: attemptID(task), VerificationID: report.ID,
				ChangeSetID: in.ChangeSetID, Source: "engine",
			},
		}); err != nil {
			return fmt.Errorf("save %s artifact: %w", kind, err)
		}
	}
	if !report.Passed() {
		return fmt.Errorf("%s failed: %s", kind, describeVerificationFailures(report.Failures()))
	}
	if in.WorkspacePath != "" && len(in.Files) > 0 {
		if err := e.deps.Workspaces.Verify(in.WorkspacePath, in.Files); err != nil {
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
