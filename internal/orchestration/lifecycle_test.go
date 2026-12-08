package orchestration

import (
	"encoding/json"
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
)

func TestWithinScope(t *testing.T) {
	scope := []string{"src", "docs/guides"}
	cases := map[string]bool{
		"src/main.go":        true,
		"src/nested/deep.go": true,
		"docs/guides/a.md":   true,
		"docs/other.md":      false,
		"srcs/main.go":       false,
		"README.md":          false,
		"../escape/src/a.go": false,
	}
	for path, want := range cases {
		if got := withinScope(scope, path); got != want {
			t.Errorf("withinScope(%q) = %v, want %v", path, got, want)
		}
	}
	if !withinScope(nil, "anything") {
		t.Error("an empty scope allows the whole project")
	}
}

func TestCheckScopeRefusesOutOfScopeChange(t *testing.T) {
	e := &Engine{}
	step := workflow.Step{Scope: []string{"src"}}
	change := &capturedChange{Files: []storage.ChangedFile{
		{Path: "src/a.go"}, {Path: "README.md"},
	}}
	err := e.checkScope(step, change)
	if err == nil || !strings.Contains(err.Error(), "README.md") {
		t.Fatalf("an out-of-scope change must fail, got %v", err)
	}
	change.Files = change.Files[:1]
	if err := e.checkScope(step, change); err != nil {
		t.Fatalf("an in-scope change must pass: %v", err)
	}
}

func TestCheckCapabilities(t *testing.T) {
	step := workflow.Step{RequiredCapabilities: []string{"streaming"}}
	if err := checkCapabilities(step, &agentRoute{AgentID: "claude", Capabilities: []string{"streaming", "progress"}}); err != nil {
		t.Fatalf("a capable agent must pass: %v", err)
	}
	err := checkCapabilities(step, &agentRoute{AgentID: "plain", Capabilities: []string{"progress"}})
	if err == nil || !strings.Contains(err.Error(), "streaming") {
		t.Fatalf("a missing capability must be an explicit error, got %v", err)
	}
}

func TestPreAgentChecksBlockBeforeTheAgent(t *testing.T) {
	failing := writeScript(t, t.TempDir(), "fail-verify", "exit 7\n")
	h := newHarness(t, successScript, func(cfg *config.Config) {
		cfg.Verification.Auto = map[string][]string{}
		cfg.Verification.PreAgent = map[string][]string{"discovery": {"must-fail"}}
		cfg.Verification.Commands = []config.VerificationCommand{{
			Name: "must-fail", Executable: failing, WorkingDirectory: "project",
		}}
	})
	h.engine.deps.Verifier = verify.New(h.store, core.SystemClock())

	run, err := h.engine.Start(h.proj, "goal", false)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if run.Status != storage.RunFailed || !strings.Contains(run.Error, "must-fail") {
		t.Fatalf("a failing pre-agent check must fail the run, got %s (%s)", run.Status, run.Error)
	}
	if _, err := os.Stat(filepath.Join(h.captureDir, "captured.md")); !os.IsNotExist(err) {
		t.Fatalf("the agent must never run when a pre-agent check fails (stat: %v)", err)
	}
	runs, err := h.store.ListRuns(h.proj.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 {
		t.Fatalf("runs = %d, want 1", len(runs))
	}
	arts, err := h.store.ListRunArtifacts(runs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range arts {
		if a.Kind == "pre-verification" {
			found = true
		}
	}
	if !found {
		t.Errorf("the pre-agent verification report must be recorded, got %v", arts)
	}
}

func TestEnsurePriorVerificationsBlocksAndPasses(t *testing.T) {
	h := newHarness(t, successScript, nil)
	h.engine.deps.Verifier = verify.New(h.store, core.SystemClock())
	run := mustStart(h, false)

	if err := h.engine.ensurePriorVerifications(run); err == nil || !strings.Contains(err.Error(), "quality_assurance") {
		t.Fatalf("delivery without verified QA must be blocked, got %v", err)
	}
	for _, step := range []string{workflow.OperationQualityAssurance, workflow.OperationSecurityReview} {
		if err := h.store.CreateVerificationRun(storage.VerificationRun{
			ID: core.NewID("ver"), ProjectID: h.proj.ID, RunID: run.ID, Step: step,
			Status: storage.VerificationPassed, Checks: 1, CreatedAt: core.FormatTime(time.Now()),
		}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.engine.ensurePriorVerifications(run); err != nil {
		t.Fatalf("delivery with verified QA and security must pass: %v", err)
	}
}

func TestPrepareDeliveryWritesManifestAndNotes(t *testing.T) {
	h := newHarness(t, successScript, nil)
	h.engine.deps.Verifier = verify.New(h.store, core.SystemClock())
	run := mustStart(h, false)
	for _, step := range []string{workflow.OperationQualityAssurance, workflow.OperationSecurityReview} {
		if err := h.store.CreateVerificationRun(storage.VerificationRun{
			ID: core.NewID("ver"), ProjectID: h.proj.ID, RunID: run.ID, Step: step,
			Status: storage.VerificationPassed, Checks: 1, CreatedAt: core.FormatTime(time.Now()),
		}, nil); err != nil {
			t.Fatal(err)
		}
	}
	step := workflow.Step{State: workflow.StateDelivery}
	task := storage.Task{ID: "tsk_delivery", RunID: run.ID}
	if err := h.engine.prepareDelivery(h.proj, run, task, step); err != nil {
		t.Fatalf("prepareDelivery: %v", err)
	}
	arts, err := h.store.ListRunArtifacts(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	var manifest, notes *storage.Artifact
	for i := range arts {
		switch arts[i].Kind {
		case "release-manifest":
			manifest = &arts[i]
		case "release-notes":
			notes = &arts[i]
		}
	}
	if manifest == nil || notes == nil {
		t.Fatalf("release manifest and notes must be saved, got %v", arts)
	}
	if manifest.Format != "json" || !strings.HasSuffix(manifest.Path, ".json") {
		t.Errorf("manifest must be JSON, got %q (%q)", manifest.Format, manifest.Path)
	}
	data, err := os.ReadFile(filepath.Join(h.projDir, manifest.Path))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("manifest is not valid JSON: %v", err)
	}
	if doc["run_id"] != run.ID {
		t.Errorf("manifest run_id = %v, want %s", doc["run_id"], run.ID)
	}
	if doc["automatic_deploy"] != false {
		t.Errorf("automatic_deploy = %v, want false", doc["automatic_deploy"])
	}
	noteData, err := os.ReadFile(filepath.Join(h.projDir, notes.Path))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(noteData), "Release notes") || !strings.Contains(string(noteData), run.ID) {
		t.Errorf("release notes are incomplete: %s", noteData)
	}
}

func TestBuildRetrospectiveUsesRealRecords(t *testing.T) {
	h := newHarness(t, successScript, nil)
	run := mustStart(h, false)
	content, err := h.engine.buildRetrospective(h.proj, run, storage.Task{ID: "tsk_retro"}, workflow.Step{State: workflow.StateRetrospective})
	if err != nil {
		t.Fatalf("buildRetrospective: %v", err)
	}
	var doc struct {
		RunID    string `json:"run_id"`
		Tasks    []any  `json:"tasks"`
		Attempts int    `json:"attempts"`
	}
	if err := json.Unmarshal([]byte(content), &doc); err != nil {
		t.Fatalf("retrospective is not valid JSON: %v", err)
	}
	if doc.RunID != run.ID || len(doc.Tasks) == 0 {
		t.Errorf("retrospective does not reflect the run: %+v", doc)
	}
	arts, err := h.store.ListRunArtifacts(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range arts {
		if a.Kind == "retrospective-data" && a.Format == "json" {
			found = true
		}
	}
	if !found {
		t.Errorf("the retrospective data artifact must be recorded, got %v", arts)
	}
}
