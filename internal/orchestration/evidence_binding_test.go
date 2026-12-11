package orchestration

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/obelix-agency/obelix/internal/config"
	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/storage"
	"github.com/obelix-agency/obelix/internal/verify"
	"github.com/obelix-agency/obelix/internal/workflow"
	"github.com/obelix-agency/obelix/internal/workspace"
)

// seedBoundChangeSet records a verified development change set of a run.
func seedBoundChangeSet(t *testing.T, h *harness, runID, csID, devAttempt string) storage.ChangeSet {
	t.Helper()
	now := core.FormatTime(time.Now())
	snap := storage.WorkspaceSnapshot{
		ID: "wsp_" + csID, ProjectID: h.proj.ID, RunID: runID, TaskID: "tsk_dev",
		AttemptID: devAttempt, Step: "development", Mode: "copy", Path: h.projDir,
		CreatedAt: now,
	}
	if err := h.store.CreateWorkspaceSnapshot(snap); err != nil {
		t.Fatal(err)
	}
	cs := storage.ChangeSet{
		ID: csID, ProjectID: h.proj.ID, RunID: runID, TaskID: "tsk_dev",
		AttemptID: devAttempt, Step: "development", WorkspaceID: snap.ID,
		Status: storage.ChangeSetVerified, PatchSHA256: "patchhash-" + csID, CreatedAt: now,
	}
	if err := h.store.CreateChangeSet(cs, nil); err != nil {
		t.Fatal(err)
	}
	return cs
}

func insertCampaign(t *testing.T, h *harness, runID, step, csID, status string) {
	t.Helper()
	if err := h.store.CreateVerificationRun(storage.VerificationRun{
		ID: core.NewID("ver"), ProjectID: h.proj.ID, RunID: runID, Step: step,
		Status: status, ChangeSetID: csID, Checks: 1, CreatedAt: core.FormatTime(time.Now()),
	}, nil); err != nil {
		t.Fatal(err)
	}
}

func insertBoundCampaign(t *testing.T, h *harness, runID, step string, cs storage.ChangeSet, status string) {
	t.Helper()
	if err := h.store.CreateVerificationRun(storage.VerificationRun{
		ID: core.NewID("ver"), ProjectID: h.proj.ID, RunID: runID, Step: step,
		Status: status, Phase: storage.VerificationPhasePostAgent,
		ChangeSetID: cs.ID, ChangeSetHash: verify.FingerprintChangeSet(&cs, nil),
		DevelopmentAttemptID: cs.AttemptID, Checks: 1, CreatedAt: core.FormatTime(time.Now()),
	}, nil); err != nil {
		t.Fatal(err)
	}
}

// TestEnsurePriorVerificationsRejectsStaleChangeSetEvidence reproduces F-01:
// QA/Security campaigns bound to an older change set must not authorise
// delivery of a newer one.
func TestEnsurePriorVerificationsRejectsStaleChangeSetEvidence(t *testing.T) {
	h := newHarness(t, successScript, nil)
	h.engine.deps.Verifier = verify.New(h.store, core.SystemClock())
	run := mustStart(h, false)
	seedBoundChangeSet(t, h, run.ID, "chs_new", "att_dev_new")
	// Both gates passed, but for the previous change set.
	insertCampaign(t, h, run.ID, "quality_assurance", "chs_old", storage.VerificationPassed)
	insertCampaign(t, h, run.ID, "security_review", "chs_old", storage.VerificationPassed)

	err := h.engine.ensurePriorVerifications(run)
	if err == nil || !strings.Contains(err.Error(), "quality_assurance") {
		t.Fatalf("delivery must be blocked by stale QA evidence, got %v", err)
	}
}

func insertCampaignPhase(t *testing.T, h *harness, runID, step, phase, csID, hash, devAttempt, status string, at time.Time) {
	t.Helper()
	if err := h.store.CreateVerificationRun(storage.VerificationRun{
		ID: core.NewID("ver"), ProjectID: h.proj.ID, RunID: runID, Step: step,
		Status: status, Phase: phase, ChangeSetID: csID, ChangeSetHash: hash,
		DevelopmentAttemptID: devAttempt, Checks: 1, CreatedAt: core.FormatTime(at),
	}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestEnsurePriorVerificationsRejectsPreAgentOnly(t *testing.T) {
	h := newHarness(t, successScript, nil)
	h.engine.deps.Verifier = verify.New(h.store, core.SystemClock())
	run := mustStart(h, false)
	cs := seedBoundChangeSet(t, h, run.ID, "chs_bound", "att_dev")
	hash := verify.FingerprintChangeSet(&cs, nil)
	for _, step := range []string{"quality_assurance", "security_review"} {
		insertCampaignPhase(t, h, run.ID, step, storage.VerificationPhasePreAgent, cs.ID, hash, cs.AttemptID, storage.VerificationPassed, time.Now())
	}
	if err := h.engine.ensurePriorVerifications(run); err == nil || !strings.Contains(err.Error(), "post-agent") {
		t.Fatalf("pre-agent campaigns must never satisfy delivery, got %v", err)
	}
}

func TestEnsurePriorVerificationsRejectsWrongDevelopmentAttempt(t *testing.T) {
	h := newHarness(t, successScript, nil)
	h.engine.deps.Verifier = verify.New(h.store, core.SystemClock())
	run := mustStart(h, false)
	cs := seedBoundChangeSet(t, h, run.ID, "chs_bound", "att_dev_new")
	hash := verify.FingerprintChangeSet(&cs, nil)
	for _, step := range []string{"quality_assurance", "security_review"} {
		insertCampaignPhase(t, h, run.ID, step, storage.VerificationPhasePostAgent, cs.ID, hash, "att_dev_other", storage.VerificationPassed, time.Now())
	}
	if err := h.engine.ensurePriorVerifications(run); err == nil || !strings.Contains(err.Error(), "different change set") {
		t.Fatalf("campaigns from another development attempt must be refused, got %v", err)
	}
}

func TestEnsurePriorVerificationsRejectsFailedLatestCampaign(t *testing.T) {
	h := newHarness(t, successScript, nil)
	h.engine.deps.Verifier = verify.New(h.store, core.SystemClock())
	run := mustStart(h, false)
	cs := seedBoundChangeSet(t, h, run.ID, "chs_bound", "att_dev")
	for _, step := range []string{"quality_assurance", "security_review"} {
		insertBoundCampaign(t, h, run.ID, step, cs, storage.VerificationPassed)
	}
	// A later failed post-agent campaign supersedes the earlier pass.
	insertCampaignPhase(t, h, run.ID, "quality_assurance", storage.VerificationPhasePostAgent, cs.ID, verify.FingerprintChangeSet(&cs, nil), cs.AttemptID, storage.VerificationFailed, time.Now().Add(time.Second))
	if err := h.engine.ensurePriorVerifications(run); err == nil || !strings.Contains(err.Error(), "quality_assurance") {
		t.Fatalf("latest failed campaign must block delivery, got %v", err)
	}
}

func TestRunCheckSuiteImmutabilityFailureIsNotRecordedPassed(t *testing.T) {
	h := newHarness(t, successScript, nil)
	h.engine.deps.Verifier = verify.New(h.store, core.SystemClock())
	h.engine.deps.Workspaces = workspace.New("", core.SystemClock())
	run := mustStart(h, false)

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("hello"))
	script := writeScript(t, t.TempDir(), "mutate", "printf evil > a.txt\n")
	h.cfg.Verification.Commands = []config.VerificationCommand{{
		Name: "mutate", Executable: script, WorkingDirectory: "workspace",
	}}
	files := []storage.ChangedFile{{
		Path: "a.txt", Status: storage.ChangeCreated,
		SHA256: hex.EncodeToString(sum[:]), Size: 5,
	}}
	in := verify.Input{
		Project: h.proj, Store: h.store, RunID: run.ID, TaskID: "tsk_qa",
		Phase: storage.VerificationPhasePostAgent, Step: "quality_assurance",
		ProjectRoot: h.projDir, WorkspacePath: dir, Files: files, Cfg: h.cfg,
		Clock: core.SystemClock(),
	}
	checks := []verify.Check{{
		ID: "mutate", Type: "command", Required: true,
		Params: map[string]any{"name": "mutate"},
	}}
	err := h.engine.runCheckSuite(h.proj, run, storage.Task{ID: "tsk_qa", RunID: run.ID},
		workflow.Step{State: workflow.StateQualityAssurance}, in, checks, "verification", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "modified the workspace") {
		t.Fatalf("a mutating checker must fail the suite, got %v", err)
	}
	vers, err := h.store.ListRunVerifications(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vers {
		if v.Status == storage.VerificationPassed {
			t.Fatalf("no passed campaign may be persisted after an immutability failure: %+v", v)
		}
	}
}

func TestRunCheckSuiteNewFileIsDetected(t *testing.T) {
	h := newHarness(t, successScript, nil)
	h.engine.deps.Verifier = verify.New(h.store, core.SystemClock())
	h.engine.deps.Workspaces = workspace.New("", core.SystemClock())
	run := mustStart(h, false)

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("hello"))
	script := writeScript(t, t.TempDir(), "create", "printf evil > evil.txt\n")
	h.cfg.Verification.Commands = []config.VerificationCommand{{
		Name: "create", Executable: script, WorkingDirectory: "workspace",
	}}
	files := []storage.ChangedFile{{
		Path: "a.txt", Status: storage.ChangeCreated,
		SHA256: hex.EncodeToString(sum[:]), Size: 5,
	}}
	in := verify.Input{
		Project: h.proj, Store: h.store, RunID: run.ID, TaskID: "tsk_qa",
		Phase: storage.VerificationPhasePostAgent, Step: "quality_assurance",
		ProjectRoot: h.projDir, WorkspacePath: dir, Files: files, Cfg: h.cfg,
		Clock: core.SystemClock(),
	}
	checks := []verify.Check{{
		ID: "create", Type: "command", Required: true,
		Params: map[string]any{"name": "create"},
	}}
	err := h.engine.runCheckSuite(h.proj, run, storage.Task{ID: "tsk_qa", RunID: run.ID},
		workflow.Step{State: workflow.StateQualityAssurance}, in, checks, "verification", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "modified the workspace") {
		t.Fatalf("a checker creating a new file must fail the suite, got %v", err)
	}
	vers, err := h.store.ListRunVerifications(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vers {
		if v.Status == storage.VerificationPassed {
			t.Fatalf("no passed campaign may be persisted when the tree changed: %+v", v)
		}
	}
}

func TestPrepareDeliveryRefusesTamperedArtifact(t *testing.T) {
	h := newHarness(t, successScript, nil)
	h.engine.deps.Verifier = verify.New(h.store, core.SystemClock())
	run := mustStart(h, false)
	cs := seedBoundChangeSet(t, h, run.ID, "chs_bound", "att_dev")
	for _, step := range []string{"quality_assurance", "security_review"} {
		insertBoundCampaign(t, h, run.ID, step, cs, storage.VerificationPassed)
	}
	arts, err := h.store.ListRunArtifacts(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	var brief *storage.Artifact
	for i := range arts {
		if arts[i].Kind == "brief" {
			brief = &arts[i]
		}
	}
	if brief == nil {
		t.Fatalf("brief artifact missing: %+v", arts)
	}
	if err := os.WriteFile(filepath.Join(h.projDir, brief.Path), []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	err = h.engine.prepareDelivery(h.proj, run, storage.Task{ID: "tsk_delivery", RunID: run.ID}, workflow.Step{State: workflow.StateDelivery})
	if err == nil || !strings.Contains(err.Error(), "integrity") {
		t.Fatalf("delivery must refuse a tampered artifact, got %v", err)
	}
	arts, err = h.store.ListRunArtifacts(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range arts {
		if a.Kind == "release-manifest" {
			t.Fatal("no release manifest may be written when delivery is blocked")
		}
	}
}

func TestEnsurePriorVerificationsRejectsBlockingFinding(t *testing.T) {
	h := newHarness(t, successScript, nil)
	h.engine.deps.Verifier = verify.New(h.store, core.SystemClock())
	run := mustStart(h, false)
	now := core.FormatTime(time.Now())
	snap := storage.WorkspaceSnapshot{
		ID: "wsp_block", ProjectID: h.proj.ID, RunID: run.ID, TaskID: "tsk_dev",
		AttemptID: "att_dev", Step: "development", Mode: "copy", Path: h.projDir, CreatedAt: now,
	}
	if err := h.store.CreateWorkspaceSnapshot(snap); err != nil {
		t.Fatal(err)
	}
	cs := storage.ChangeSet{
		ID: "chs_block", ProjectID: h.proj.ID, RunID: run.ID, TaskID: "tsk_dev",
		AttemptID: "att_dev", Step: "development", WorkspaceID: snap.ID,
		Status: storage.ChangeSetVerified, PatchSHA256: "patchhash",
		Findings:  "[{\"kind\":\"bad\",\"severity\":\"blocking\",\"path\":\"a.txt\",\"message\":\"bad thing\"}]",
		CreatedAt: now,
	}
	if err := h.store.CreateChangeSet(cs, nil); err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"quality_assurance", "security_review"} {
		insertBoundCampaign(t, h, run.ID, step, cs, storage.VerificationPassed)
	}
	err := h.engine.ensurePriorVerifications(run)
	if err == nil || !strings.Contains(err.Error(), "blocking finding") {
		t.Fatalf("a blocking finding must refuse delivery, got %v", err)
	}
}

// TestEnsurePriorVerificationsRejectsCorruptedFindings is SUBQ-04: an
// unreadable findings blob must fail closed. Treating it as "no finding"
// would let a corrupted row hide a blocking observation.
func TestEnsurePriorVerificationsRejectsCorruptedFindings(t *testing.T) {
	h := newHarness(t, successScript, nil)
	h.engine.deps.Verifier = verify.New(h.store, core.SystemClock())
	run := mustStart(h, false)
	now := core.FormatTime(time.Now())
	snap := storage.WorkspaceSnapshot{
		ID: "wsp_corrupt", ProjectID: h.proj.ID, RunID: run.ID, TaskID: "tsk_dev",
		AttemptID: "att_dev", Step: "development", Mode: "copy", Path: h.projDir, CreatedAt: now,
	}
	if err := h.store.CreateWorkspaceSnapshot(snap); err != nil {
		t.Fatal(err)
	}
	cs := storage.ChangeSet{
		ID: "chs_corrupt", ProjectID: h.proj.ID, RunID: run.ID, TaskID: "tsk_dev",
		AttemptID: "att_dev", Step: "development", WorkspaceID: snap.ID,
		Status: storage.ChangeSetVerified, PatchSHA256: "patchhash",
		Findings:  `[{"kind":"bad","severity":"blocking"`,
		CreatedAt: now,
	}
	if err := h.store.CreateChangeSet(cs, nil); err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"quality_assurance", "security_review"} {
		insertBoundCampaign(t, h, run.ID, step, cs, storage.VerificationPassed)
	}
	err := h.engine.ensurePriorVerifications(run)
	if err == nil || !strings.Contains(err.Error(), "findings are corrupted") {
		t.Fatalf("corrupted findings must refuse delivery, got %v", err)
	}
}

// TestEnsurePriorVerificationsRejectsUnknownSeverityFinding is NEW-05 at
// the Delivery gate: a finding whose severity this build does not
// understand must block delivery exactly like a blocking finding.
func TestEnsurePriorVerificationsRejectsUnknownSeverityFinding(t *testing.T) {
	h := newHarness(t, successScript, nil)
	h.engine.deps.Verifier = verify.New(h.store, core.SystemClock())
	run := mustStart(h, false)
	now := core.FormatTime(time.Now())
	snap := storage.WorkspaceSnapshot{
		ID: "wsp_sev", ProjectID: h.proj.ID, RunID: run.ID, TaskID: "tsk_dev",
		AttemptID: "att_dev", Step: "development", Mode: "copy", Path: h.projDir, CreatedAt: now,
	}
	if err := h.store.CreateWorkspaceSnapshot(snap); err != nil {
		t.Fatal(err)
	}
	cs := storage.ChangeSet{
		ID: "chs_sev", ProjectID: h.proj.ID, RunID: run.ID, TaskID: "tsk_dev",
		AttemptID: "att_dev", Step: "development", WorkspaceID: snap.ID,
		Status: storage.ChangeSetVerified, PatchSHA256: "patchhash",
		Findings:  `[{"kind":"mystery","severity":"fatal","path":"a.txt","message":"unrecognized severity"}]`,
		CreatedAt: now,
	}
	if err := h.store.CreateChangeSet(cs, nil); err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"quality_assurance", "security_review"} {
		insertBoundCampaign(t, h, run.ID, step, cs, storage.VerificationPassed)
	}
	err := h.engine.ensurePriorVerifications(run)
	if err == nil || !strings.Contains(err.Error(), "blocking finding") {
		t.Fatalf("an unknown-severity finding must refuse delivery, got %v", err)
	}
}

func TestNextAttemptNumberCountsReservedTasks(t *testing.T) {
	h := newHarness(t, successScript, nil)
	run := mustStart(h, false)
	before, err := h.engine.nextAttemptNumber(run.ID, "discovery")
	if err != nil {
		t.Fatal(err)
	}
	// A task reserved by an attempt that died before writing an
	// execution row must still consume its number: the retry must
	// never reuse the same workspace path.
	now := core.FormatTime(time.Now())
	if err := h.store.CreateTask(storage.Task{
		ID: core.NewID("tsk"), RunID: run.ID, Step: "discovery",
		Title: "dead attempt", Status: storage.TaskFailed, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	after, err := h.engine.nextAttemptNumber(run.ID, "discovery")
	if err != nil {
		t.Fatal(err)
	}
	if after != before+1 {
		t.Fatalf("attempt number must grow after a reserved task: %d -> %d", before, after)
	}
}
