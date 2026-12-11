package orchestration

import (
	"errors"
	"fmt"
	"strings"

	"github.com/obelix-agency/obelix/internal/artifact"
	"github.com/obelix-agency/obelix/internal/storage"
	"github.com/obelix-agency/obelix/internal/verify"
	"github.com/obelix-agency/obelix/internal/workflow"
	"github.com/obelix-agency/obelix/internal/workspace"
)

// runVerification executes the controlled checks of a step after a
// successful attempt and before the step may advance. The report is
// persisted only after the workspace immutability check passes, so a
// campaign that let a command mutate the captured tree can never be
// recorded (or later reused) as a passed verification.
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
		cs, wsPath, baselineHash, files, err := e.latestChangeContext(run.ID)
		if err != nil {
			return fmt.Errorf("verification context: %w", err)
		}
		if cs != nil {
			in.ChangeSetID = cs.ID
			in.ChangeSet = verify.ChangeSetFromStoredWithBaseline(cs, files, "", baselineHash)
			in.ChangeSetHash = verify.FingerprintChangeSet(cs, files)
			in.DevelopmentAttemptID = cs.AttemptID
			in.WorkspacePath = wsPath
			in.Files = files
		}
	}
	return e.runCheckSuite(proj, run, task, step, in, checks, "verification", ws, change)
}

// runPreAgentChecks executes the checks a step declares as prerequisites
// to the agent call. A required failure fails the attempt before the
// agent is launched. Pre-agent campaigns are recorded with phase
// pre_agent and can never satisfy a delivery gate.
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
		Phase:       storage.VerificationPhasePreAgent,
		Step:        string(step.State),
		ProjectRoot: proj.RootPath,
		Cfg:         e.deps.Cfg,
		Clock:       e.deps.Clock,
	}
	if cs, ws, baselineHash, files, err := e.latestChangeContext(run.ID); err != nil {
		return fmt.Errorf("pre-agent verification context: %w", err)
	} else if cs != nil {
		in.ChangeSetID = cs.ID
		in.ChangeSet = verify.ChangeSetFromStoredWithBaseline(cs, files, "", baselineHash)
		in.ChangeSetHash = verify.FingerprintChangeSet(cs, files)
		in.DevelopmentAttemptID = cs.AttemptID
		in.WorkspacePath = ws
		in.Files = files
	}
	if err := e.runCheckSuite(proj, run, task, step, in, checks, "pre-verification", nil, nil); err != nil {
		return fmt.Errorf("pre-agent checks: %w", err)
	}
	return nil
}

// verificationInput builds the input of a post-attempt verification.
func (e *Engine) verificationInput(proj *storage.Project, run *storage.WorkflowRun, task storage.Task, step workflow.Step, ws *workspace.Workspace, change *capturedChange) verify.Input {
	in := verify.Input{
		Project:     proj,
		Store:       e.deps.Store,
		RunID:       run.ID,
		TaskID:      task.ID,
		AttemptID:   attemptID(task),
		Phase:       storage.VerificationPhasePostAgent,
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
		in.DevelopmentAttemptID = change.AttemptID
		stored := &storage.ChangeSet{
			ID: change.ID, AttemptID: change.AttemptID,
			PatchSHA256: change.Set.PatchSHA256, AfterHash: change.Set.AfterHash,
		}
		in.ChangeSetHash = verify.FingerprintChangeSet(stored, change.Files)
	}
	return in
}

// latestChangeContext returns the most recent change set of a run with
// the path and baseline inventory hash of its workspace snapshot. It is
// used by steps that inspect the work of an earlier Development attempt
// instead of producing their own.
func (e *Engine) latestChangeContext(runID string) (change *storage.ChangeSet, workspacePath string, baselineHash string, files []storage.ChangedFile, err error) {
	sets, err := e.deps.Store.ListRunChangeSets(runID)
	if err != nil {
		return nil, "", "", nil, err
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
			return nil, "", "", nil, err
		}
		return &cs, snap.Path, snap.InventoryHash, changed, nil
	}
	return nil, "", "", nil, nil
}

// runCheckSuite executes one suite and records it in an order that can
// never leave a passed campaign behind a failed invariant:
//
//  1. execute the checkers (no persistence yet);
//  2. verify workspace immutability — on failure the campaign is
//     recorded as failed, never passed;
//  3. for a passing report, save the report artifact first, then
//     persist the campaign; a persistence failure aborts the step.
func (e *Engine) runCheckSuite(proj *storage.Project, run *storage.WorkflowRun, task storage.Task, step workflow.Step, in verify.Input, checks []verify.Check, kind string, ws *workspace.Workspace, change *capturedChange) error {
	beforeWS, beforeProj, err := e.snapshotVerificationTrees(in, checks)
	if err != nil {
		return err
	}
	report, err := e.deps.Verifier.Execute(e.executionContext(), in, checks)
	if err != nil {
		return fmt.Errorf("verification could not be executed: %w", err)
	}

	if immutErr := e.checkWorkspaceUnchanged(in, beforeWS, beforeProj); immutErr != nil {
		report.AddResult(verify.Result{
			CheckID: "workspace_immutability", Type: "integrity", Required: true,
			Status: verify.Failed, Summary: "workspace changed during verification",
			Error: immutErr.Error(),
		})
		// Recording the failed campaign is best-effort evidence, but its
		// failure is never swallowed: the step fails either way and the
		// combined error keeps both causes visible.
		if perr := e.deps.Verifier.Persist(in, report); perr != nil {
			return fmt.Errorf("a verification command modified the workspace: %w; also recording the failed campaign: %v", immutErr, perr)
		}
		if aerr := e.saveReportArtifact(proj, run, task, step, in, report, kind); aerr != nil {
			return fmt.Errorf("a verification command modified the workspace: %w; also saving the %s artifact: %v", immutErr, kind, aerr)
		}
		return fmt.Errorf("a verification command modified the workspace: %w", immutErr)
	}

	if !report.Passed() {
		if err := e.deps.Verifier.Persist(in, report); err != nil {
			return fmt.Errorf("verification could not be recorded: %w", err)
		}
		if err := e.saveReportArtifact(proj, run, task, step, in, report, kind); err != nil {
			return fmt.Errorf("save %s artifact: %w", kind, err)
		}
		return fmt.Errorf("%s failed: %s", kind, describeVerificationFailures(report.Failures()))
	}

	if err := e.saveReportArtifact(proj, run, task, step, in, report, kind); err != nil {
		return fmt.Errorf("save %s artifact: %w", kind, err)
	}
	if err := e.deps.Verifier.Persist(in, report); err != nil {
		return fmt.Errorf("verification could not be recorded: %w", err)
	}
	return nil
}

// checkWorkspaceUnchanged re-verifies the captured changed files after
// a suite ran. A suite that mutated them invalidates its own report.
func (e *Engine) checkWorkspaceUnchanged(in verify.Input, beforeWS, beforeProj *workspace.Snapshot) error {
	if e.deps.Workspaces == nil {
		if in.WorkspacePath != "" {
			return errors.New("workspace manager is not configured")
		}
		return nil
	}
	if beforeWS != nil {
		after, err := e.deps.Workspaces.SnapshotTree(in.WorkspacePath)
		if err != nil {
			return fmt.Errorf("re-snapshot workspace: %w", err)
		}
		if after.Hash() != beforeWS.Hash() {
			return errors.New("workspace tree changed during verification")
		}
	}
	if beforeProj != nil {
		after, err := e.deps.Workspaces.SnapshotTree(in.ProjectRoot)
		if err != nil {
			return fmt.Errorf("re-snapshot project: %w", err)
		}
		if after.Hash() != beforeProj.Hash() {
			return errors.New("project tree changed during verification")
		}
	}
	if in.WorkspacePath != "" && len(in.Files) > 0 {
		return e.deps.Workspaces.Verify(in.WorkspacePath, in.Files)
	}
	return nil
}

// snapshotVerificationTrees inventories the trees a suite could mutate
// before it runs: the isolated workspace always, and the project root
// when a command in the suite is configured to run there.
func (e *Engine) snapshotVerificationTrees(in verify.Input, checks []verify.Check) (*workspace.Snapshot, *workspace.Snapshot, error) {
	var wsSnap, projSnap *workspace.Snapshot
	if in.WorkspacePath != "" {
		if e.deps.Workspaces == nil {
			return nil, nil, errors.New("workspace manager is not configured")
		}
		snap, err := e.deps.Workspaces.SnapshotTree(in.WorkspacePath)
		if err != nil {
			return nil, nil, fmt.Errorf("snapshot workspace: %w", err)
		}
		wsSnap = &snap
	}
	if in.ProjectRoot != "" && in.ProjectRoot != in.WorkspacePath && suiteUsesProjectDir(in, checks) {
		if e.deps.Workspaces == nil {
			return nil, nil, errors.New("workspace manager is not configured")
		}
		snap, err := e.deps.Workspaces.SnapshotTree(in.ProjectRoot)
		if err != nil {
			return nil, nil, fmt.Errorf("snapshot project: %w", err)
		}
		projSnap = &snap
	}
	return wsSnap, projSnap, nil
}

func suiteUsesProjectDir(in verify.Input, checks []verify.Check) bool {
	if in.Cfg == nil {
		return false
	}
	for _, c := range checks {
		if c.Type != "command" {
			continue
		}
		name, _ := c.Params["name"].(string)
		cmd, ok := in.Cfg.VerificationCommand(in.ProjectRoot, name)
		if !ok {
			continue
		}
		// The effective directory mirrors commandChecker: an explicit
		// "project", or the empty default when no workspace was
		// captured (the command then runs in the project root).
		if cmd.WorkingDirectory == "project" || (cmd.WorkingDirectory == "" && in.WorkspacePath == "") {
			return true
		}
	}
	return false
}

func (e *Engine) saveReportArtifact(proj *storage.Project, run *storage.WorkflowRun, task storage.Task, step workflow.Step, in verify.Input, report *verify.Report, kind string) error {
	if e.deps.Artifacts == nil {
		return nil
	}
	_, err := e.deps.Artifacts.SaveWith(proj, artifact.Options{
		Kind: kind, SubDir: string(step.State), Content: report.Markdown(string(step.State)), RunID: run.ID,
		Format: artifact.Markdown,
		Provenance: artifact.Provenance{
			Producer: "obelix", Step: string(step.State), TaskID: task.ID,
			AttemptID: attemptID(task), VerificationID: report.ID,
			ChangeSetID: in.ChangeSetID, Source: "engine",
		},
	})
	return err
}

// describeVerificationFailures renders the blocking checks of a report
// as one bounded error message.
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
