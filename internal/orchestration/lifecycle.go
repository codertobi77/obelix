package orchestration

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/obelix-agency/obelix/internal/artifact"
	"github.com/obelix-agency/obelix/internal/storage"
	"github.com/obelix-agency/obelix/internal/verify"
	"github.com/obelix-agency/obelix/internal/workflow"
	"github.com/obelix-agency/obelix/internal/workspace"
)

// This file implements the lifecycle operations attached to a step: the
// deterministic work the engine performs around the agent, never instead of
// the evidence. Operations are selected by `operation` in a workflow step and
// are a closed set; a workflow file cannot invent engine behavior.

// checkScope enforces the optional path scope of a Development step. A change
// outside the declared prefixes is a blocking policy finding, not a warning:
// the step fails before it can advance or be approved. An empty scope means
// the whole project.
func (e *Engine) checkScope(step workflow.Step, change *capturedChange) error {
	if len(step.Scope) == 0 || change == nil {
		return nil
	}
	var outside []string
	for _, f := range change.Files {
		path := filepath.ToSlash(f.Path)
		if !withinScope(step.Scope, path) {
			outside = append(outside, path)
			continue
		}
		if f.PreviousPath != "" && !withinScope(step.Scope, filepath.ToSlash(f.PreviousPath)) {
			outside = append(outside, filepath.ToSlash(f.PreviousPath))
		}
	}
	if len(outside) > 0 {
		return fmt.Errorf("change set violates the declared scope %s: %s",
			strings.Join(step.Scope, ", "), strings.Join(outside, ", "))
	}
	return nil
}

func withinScope(scope []string, path string) bool {
	if len(scope) == 0 {
		return true
	}
	clean := filepath.ToSlash(filepath.Clean(path))
	for _, prefix := range scope {
		p := filepath.ToSlash(filepath.Clean(prefix))
		if p == "." || p == "" {
			return true
		}
		if clean == p || strings.HasPrefix(clean, p+"/") {
			return true
		}
	}
	return false
}

// checkCapabilities refuses a route whose agent does not expose the
// capabilities the step requires. Missing capabilities are an explicit
// error: the engine never silently substitutes an agent.
func checkCapabilities(step workflow.Step, route *agentRoute) error {
	if route == nil || len(step.RequiredCapabilities) == 0 {
		return nil
	}
	have := make(map[string]bool, len(route.Capabilities))
	for _, c := range route.Capabilities {
		have[c] = true
	}
	var missing []string
	for _, required := range step.RequiredCapabilities {
		if !have[required] {
			missing = append(missing, required)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("agent %q does not provide required capabilities: %s",
			route.AgentID, strings.Join(missing, ", "))
	}
	return nil
}

// agentRoute is the subset of agent.Route the lifecycle needs. Keeping it
// local avoids importing the agent package into the operation helpers.
type agentRoute struct {
	AgentID      string
	Capabilities []string
}

// prepareDelivery produces the deterministic delivery evidence of the
// Delivery step: the release manifest (JSON, hashes, change sets,
// verifications) and the release notes (Markdown). It first proves that the
// Quality Assurance and Security Review steps of this run have a passing
// verification: the delivery of unchecked code is refused.
func (e *Engine) prepareDelivery(proj *storage.Project, run *storage.WorkflowRun, task storage.Task, step workflow.Step) error {
	if err := e.ensurePriorVerifications(run); err != nil {
		return err
	}
	arts, err := e.deps.Store.ListRunArtifacts(run.ID)
	if err != nil {
		return fmt.Errorf("delivery: list artifacts: %w", err)
	}
	if e.deps.Artifacts == nil {
		return errors.New("delivery blocked: artifact service is not configured")
	}
	for _, a := range arts {
		if err := e.deps.Artifacts.Verify(proj, a); err != nil {
			return fmt.Errorf("delivery blocked: artifact %s failed integrity verification: %w", a.ID, err)
		}
	}
	sets, err := e.deps.Store.ListRunChangeSets(run.ID)
	if err != nil {
		return fmt.Errorf("delivery: list change sets: %w", err)
	}
	vers, err := e.deps.Store.ListRunVerifications(run.ID)
	if err != nil {
		return fmt.Errorf("delivery: list verifications: %w", err)
	}
	now := e.deps.Clock()

	manifest := struct {
		ProjectID       string                `json:"project_id"`
		RunID           string                `json:"run_id"`
		GeneratedAt     string                `json:"generated_at"`
		Artifacts       []releaseArtifact     `json:"artifacts"`
		ChangeSets      []releaseChange       `json:"change_sets"`
		Verifications   []releaseVerification `json:"verifications"`
		AutomaticDeploy bool                  `json:"automatic_deploy"`
	}{
		ProjectID: proj.ID, RunID: run.ID, GeneratedAt: now.UTC().Format(time.RFC3339),
		AutomaticDeploy: false,
	}
	for _, a := range arts {
		manifest.Artifacts = append(manifest.Artifacts, releaseArtifact{
			ID: a.ID, Kind: a.Kind, Path: a.Path, Format: a.Format, MIME: a.MIME,
			SHA256: a.SHA256, SizeBytes: a.SizeBytes, Step: a.Step,
		})
	}
	for _, cs := range sets {
		files, err := e.deps.Store.ListChangedFiles(cs.ID)
		if err != nil {
			return fmt.Errorf("delivery: list changed files: %w", err)
		}
		paths := make([]string, 0, len(files))
		for _, f := range files {
			paths = append(paths, f.Path)
		}
		manifest.ChangeSets = append(manifest.ChangeSets, releaseChange{
			ID: cs.ID, Step: cs.Step, Files: len(files), PatchSHA: cs.PatchSHA256, Paths: paths,
		})
	}
	for _, v := range vers {
		manifest.Verifications = append(manifest.Verifications, releaseVerification{
			ID: v.ID, Step: v.Step, Status: v.Status, Checks: v.Checks, RequiredFailed: v.RequiredFailed,
			Phase: v.Phase, ChangeSetID: v.ChangeSetID, ChangeSetHash: v.ChangeSetHash, DevelopmentAttemptID: v.DevelopmentAttemptID,
		})
	}
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("delivery: encode manifest: %w", err)
	}
	if _, err := e.deps.Artifacts.SaveWith(proj, artifact.Options{
		Kind: "release-manifest", SubDir: string(step.State), Content: string(encoded), RunID: run.ID,
		Format: artifact.JSON,
		Provenance: artifact.Provenance{
			Producer: "obelix", Step: string(step.State), TaskID: task.ID,
			AttemptID: attemptID(task), Source: "engine",
		},
	}); err != nil {
		return fmt.Errorf("delivery: save release manifest: %w", err)
	}

	notes := renderReleaseNotes(proj, run, step, manifest.Artifacts, manifest.ChangeSets, manifest.Verifications, manifest.GeneratedAt)
	if _, err := e.deps.Artifacts.SaveWith(proj, artifact.Options{
		Kind: "release-notes", SubDir: string(step.State), Content: notes, RunID: run.ID,
		Format: artifact.Markdown,
		Provenance: artifact.Provenance{
			Producer: "obelix", Step: string(step.State), TaskID: task.ID,
			AttemptID: attemptID(task), Source: "engine",
		},
	}); err != nil {
		return fmt.Errorf("delivery: save release notes: %w", err)
	}
	return nil
}

// ensurePriorVerifications requires a passing verification for the steps
// whose result the delivery claims to ship. It fails closed: a missing or
// non-passing verification blocks delivery.
func (e *Engine) ensurePriorVerifications(run *storage.WorkflowRun) error {
	if e.deps.Verifier == nil {
		return errors.New("delivery blocked: verification service is not configured")
	}
	cs, wsPath, _, files, err := e.latestChangeContext(run.ID)
	if err != nil {
		return fmt.Errorf("delivery: latest change set: %w", err)
	}
	if cs == nil {
		return errors.New("delivery blocked: no development change set captured for this run")
	}
	var problems []string
	if cs.Status != storage.ChangeSetVerified {
		problems = append(problems, fmt.Sprintf("latest change set %s is not verified (status %s)", cs.ID, cs.Status))
	}
	var findings []workspace.Finding
	if cs.Findings != "" {
		// Findings are the persisted policy evidence of the change set.
		// Unreadable findings must block delivery, never be treated as
		// "no finding": a corrupted row could otherwise hide a blocking
		// observation and let delivery proceed.
		if err := json.Unmarshal([]byte(cs.Findings), &findings); err != nil {
			problems = append(problems, fmt.Sprintf("change set %s findings are corrupted: %v", cs.ID, err))
		}
	}
	for _, f := range findings {
		if f.IsBlocking() {
			problems = append(problems, fmt.Sprintf("change set has a blocking finding (%s): %s", f.Kind, f.Message))
		}
	}
	if len(files) > 0 {
		if e.deps.Workspaces == nil {
			problems = append(problems, "workspace manager is not configured")
		} else if err := e.deps.Workspaces.Verify(wsPath, files); err != nil {
			problems = append(problems, fmt.Sprintf("latest change set no longer matches its workspace: %v", err))
		}
	}
	wantHash := verify.FingerprintChangeSet(cs, files)
	vers, err := e.deps.Store.ListRunVerifications(run.ID)
	if err != nil {
		return fmt.Errorf("delivery: list verifications: %w", err)
	}
	for _, step := range []string{
		workflow.OperationQualityAssurance,
		workflow.OperationSecurityReview,
	} {
		var latest *storage.VerificationRun
		for i := range vers {
			if vers[i].Step == step && vers[i].Phase == storage.VerificationPhasePostAgent {
				v := vers[i]
				latest = &v
			}
		}
		switch {
		case latest == nil:
			problems = append(problems, step+" has no post-agent verification")
		case latest.Status != storage.VerificationPassed:
			problems = append(problems, fmt.Sprintf("%s verification is %s", step, latest.Status))
		case latest.ChangeSetID != cs.ID || latest.ChangeSetHash != wantHash || latest.DevelopmentAttemptID != cs.AttemptID:
			problems = append(problems, step+" verification is bound to a different change set or development attempt")
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("delivery blocked: %s", strings.Join(problems, "; "))
	}
	return nil
}

// Release manifest record types, shared by the JSON manifest and the notes.
type releaseArtifact struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Path      string `json:"path"`
	Format    string `json:"format"`
	MIME      string `json:"mime"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
	Step      string `json:"step,omitempty"`
}

type releaseChange struct {
	ID       string   `json:"id"`
	Step     string   `json:"step"`
	Files    int      `json:"files"`
	PatchSHA string   `json:"patch_sha256"`
	Paths    []string `json:"paths"`
}

type releaseVerification struct {
	ID                   string `json:"id"`
	Step                 string `json:"step"`
	Status               string `json:"status"`
	Checks               int    `json:"checks"`
	RequiredFailed       int    `json:"required_failed"`
	Phase                string `json:"phase,omitempty"`
	ChangeSetID          string `json:"change_set_id,omitempty"`
	ChangeSetHash        string `json:"change_set_hash,omitempty"`
	DevelopmentAttemptID string `json:"development_attempt_id,omitempty"`
}

func renderReleaseNotes(proj *storage.Project, run *storage.WorkflowRun, step workflow.Step, arts []releaseArtifact, sets []releaseChange, vers []releaseVerification, generatedAt string) string {
	var b strings.Builder
	b.WriteString("# Release notes\n\n")
	fmt.Fprintf(&b, "- project: %s\n", proj.Name)
	fmt.Fprintf(&b, "- run: %s\n", run.ID)
	fmt.Fprintf(&b, "- step: %s\n", step.State)
	fmt.Fprintf(&b, "- generated: %s\n", generatedAt)
	b.WriteString("- automatic deployment: never (a human approval is required)\n\n")
	b.WriteString("## Artifacts\n\n")
	if len(arts) == 0 {
		b.WriteString("No artifact was recorded for this run.\n")
	} else {
		b.WriteString("| kind | path | sha256 |\n| --- | --- | --- |\n")
		for _, a := range arts {
			fmt.Fprintf(&b, "| %s | %s | %s |\n", a.Kind, a.Path, a.SHA256)
		}
	}
	b.WriteString("\n## Change sets\n\n")
	if len(sets) == 0 {
		b.WriteString("No change set was captured for this run.\n")
	} else {
		for _, cs := range sets {
			fmt.Fprintf(&b, "- %s (%s): %d file(s), patch %s\n", cs.ID, cs.Step, cs.Files, cs.PatchSHA)
			for _, p := range cs.Paths {
				fmt.Fprintf(&b, "  - %s\n", p)
			}
		}
	}
	b.WriteString("\n## Verifications\n\n")
	if len(vers) == 0 {
		b.WriteString("No verification was recorded for this run.\n")
	} else {
		for _, v := range vers {
			fmt.Fprintf(&b, "- %s (%s): %s, %d check(s), %d required failure(s)\n",
				v.ID, v.Step, v.Status, v.Checks, v.RequiredFailed)
		}
	}
	b.WriteString("\n## Build and deploy\n\n")
	b.WriteString("Build with the verification commands declared in the project configuration.\n")
	b.WriteString("Deploy only after the Delivery approval is granted; ΦBelix never deploys by itself.\n")
	return b.String()
}

// retrospectiveData is the deterministic record of a run. The retrospective
// step is written from it: the agent never invents a metric.
type retrospectiveData struct {
	ProjectID     string              `json:"project_id"`
	RunID         string              `json:"run_id"`
	GeneratedAt   string              `json:"generated_at"`
	CurrentState  string              `json:"current_state"`
	Tasks         []retroTask         `json:"tasks"`
	Attempts      int                 `json:"attempts"`
	ChangeSets    []retroChange       `json:"change_sets"`
	Verifications []retroVerification `json:"verifications"`
	Approvals     []retroApproval     `json:"approvals"`
}

type retroTask struct {
	ID     string `json:"id"`
	Step   string `json:"step"`
	Status string `json:"status"`
	Agent  string `json:"agent_id,omitempty"`
}

type retroChange struct {
	ID       string   `json:"id"`
	Step     string   `json:"step"`
	Files    int      `json:"files"`
	Paths    []string `json:"paths"`
	Findings string   `json:"findings,omitempty"`
}

type retroVerification struct {
	ID             string `json:"id"`
	Step           string `json:"step"`
	Status         string `json:"status"`
	Checks         int    `json:"checks"`
	RequiredFailed int    `json:"required_failed"`
}

type retroApproval struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Step   string `json:"step,omitempty"`
	Status string `json:"status"`
}

// buildRetrospective records the real lifecycle of a run and saves it as a
// JSON artifact. The report is authoritative data for the retrospective
// agent; it never contains a secret value and never estimates a metric.
func (e *Engine) buildRetrospective(proj *storage.Project, run *storage.WorkflowRun, task storage.Task, step workflow.Step) (string, error) {
	data := retrospectiveData{
		ProjectID: proj.ID, RunID: run.ID,
		GeneratedAt:  e.deps.Clock().UTC().Format(time.RFC3339),
		CurrentState: run.CurrentState,
	}
	tasks, err := e.deps.Store.ListTasks(run.ID)
	if err != nil {
		return "", fmt.Errorf("retrospective: list tasks: %w", err)
	}
	for _, t := range tasks {
		data.Tasks = append(data.Tasks, retroTask{ID: t.ID, Step: t.Step, Status: t.Status, Agent: t.AgentID})
	}
	attempts, err := e.deps.Store.ListExecutionAttempts(run.ID)
	if err != nil {
		return "", fmt.Errorf("retrospective: list attempts: %w", err)
	}
	data.Attempts = len(attempts)
	sets, err := e.deps.Store.ListRunChangeSets(run.ID)
	if err != nil {
		return "", fmt.Errorf("retrospective: list change sets: %w", err)
	}
	for _, cs := range sets {
		files, err := e.deps.Store.ListChangedFiles(cs.ID)
		if err != nil {
			return "", fmt.Errorf("retrospective: list changed files: %w", err)
		}
		paths := make([]string, 0, len(files))
		for _, f := range files {
			paths = append(paths, f.Path)
		}
		data.ChangeSets = append(data.ChangeSets, retroChange{
			ID: cs.ID, Step: cs.Step, Files: len(files), Paths: paths, Findings: cs.Findings,
		})
	}
	vers, err := e.deps.Store.ListRunVerifications(run.ID)
	if err != nil {
		return "", fmt.Errorf("retrospective: list verifications: %w", err)
	}
	for _, v := range vers {
		data.Verifications = append(data.Verifications, retroVerification{
			ID: v.ID, Step: v.Step, Status: v.Status, Checks: v.Checks, RequiredFailed: v.RequiredFailed,
		})
	}
	approvals, err := e.deps.Store.ListApprovals(proj.ID)
	if err != nil {
		return "", fmt.Errorf("retrospective: list approvals: %w", err)
	}
	for _, a := range approvals {
		if a.RunID != run.ID && a.RunID != "" {
			continue
		}
		data.Approvals = append(data.Approvals, retroApproval{
			ID: a.ID, Kind: a.Kind, Step: a.Subject, Status: a.Status,
		})
	}
	encoded, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return "", fmt.Errorf("retrospective: encode: %w", err)
	}
	content := string(encoded)
	if _, err := e.deps.Artifacts.SaveWith(proj, artifact.Options{
		Kind: "retrospective-data", SubDir: string(step.State), Content: content, RunID: run.ID,
		Format: artifact.JSON,
		Provenance: artifact.Provenance{
			Producer: "obelix", Step: string(step.State), TaskID: task.ID,
			AttemptID: attemptID(task), Source: "engine",
		},
	}); err != nil {
		return "", fmt.Errorf("retrospective: save data: %w", err)
	}
	return content, nil
}

// operationContext renders the deterministic lifecycle data that a step of
// the given operation must receive. It returns an empty string when the
// operation needs no extra data.
func (e *Engine) operationContext(proj *storage.Project, run *storage.WorkflowRun, task storage.Task, step workflow.Step) (string, error) {
	switch step.Operation {
	case workflow.OperationRetrospective:
		content, err := e.buildRetrospective(proj, run, task, step)
		if err != nil {
			return "", err
		}
		if len(content) <= MaxOperationData {
			return content, nil
		}
		var data retrospectiveData
		if err := json.Unmarshal([]byte(content), &data); err == nil {
			return fmt.Sprintf("{\"run_id\":%q,\"summary\":true,\"tasks\":%d,\"attempts\":%d,\"change_sets\":%d,\"verifications\":%d,\"approvals\":%d,\"note\":\"complete record in the retrospective-data artifact\"}", data.RunID, len(data.Tasks), data.Attempts, len(data.ChangeSets), len(data.Verifications), len(data.Approvals)), nil
		}
		return content, nil
	case workflow.OperationQualityAssurance, workflow.OperationSecurityReview:
		if cs, ws, _, files, err := e.latestChangeContext(run.ID); err != nil {
			return "", err
		} else if cs != nil {
			const maxListed = 100
			var b strings.Builder
			fmt.Fprintf(&b, "- change set: %s\n", cs.ID)
			fmt.Fprintf(&b, "- workspace: %s\n", ws)
			fmt.Fprintf(&b, "- changed files: %d\n", len(files))
			for i, f := range files {
				if i >= maxListed {
					break
				}
				fmt.Fprintf(&b, "  - %s (%s, %d bytes)\n", f.Path, f.Status, f.Size)
			}
			if len(files) > maxListed {
				fmt.Fprintf(&b, "  - ... and %d more changed file(s) omitted here; inspect change set %s for the complete list\n", len(files)-maxListed, cs.ID)
			}
			if b.Len() > MaxOperationData {
				return fmt.Sprintf("- change set: %s\n- workspace: %s\n- changed files: %d (file list omitted: exceeds mission budget; inspect change set %s)\n", cs.ID, ws, len(files), cs.ID), nil
			}
			return b.String(), nil
		}
	}
	return "", nil
}
