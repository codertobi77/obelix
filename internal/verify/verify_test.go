package verify

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obelix-agency/obelix/internal/config"
	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/storage"
	"github.com/obelix-agency/obelix/internal/workspace"
)

func tempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	// macOS resolves /var to /private/var; the workspace hashes are
	// resolved to a canonical path, so compare against it too.
	resolved, err := filepath.EvalSymlinks(dir)
	if err == nil {
		dir = resolved
	}
	return dir
}

func sha(data string) string {
	sum := sha256.Sum256([]byte(data))
	return hex.EncodeToString(sum[:])
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func runCheck(t *testing.T, checker Checker, in Input, params map[string]any) Result {
	t.Helper()
	registry := Builtins()
	if _, ok := registry.Get(checker.Type()); !ok {
		t.Fatalf("checker %q is not registered", checker.Type())
	}
	return checker.Check(context.Background(), in, params)
}

func TestIntegrityCheckerDetectsWorkspaceDrift(t *testing.T) {
	dir := tempDir(t)
	writeFile(t, dir, "main.go", "package main\n")
	files := []storage.ChangedFile{{
		Path: "main.go", Status: storage.ChangeCreated, SHA256: sha("package main\n"),
	}}
	in := Input{
		ProjectRoot: dir, WorkspacePath: dir, Files: files,
		ChangeSet: &workspace.ChangeSet{}, Clock: core.SystemClock(),
	}
	res := runCheck(t, integrityChecker{}, in, nil)
	if res.Status != Passed {
		t.Fatalf("integrity = %+v", res)
	}

	writeFile(t, dir, "main.go", "package main // drift\n")
	if res := runCheck(t, integrityChecker{}, in, nil); res.Status != Failed {
		t.Fatalf("drift was not detected: %+v", res)
	}
}

func TestIntegrityCheckerDetectsPatchHashMismatch(t *testing.T) {
	dir := tempDir(t)
	in := Input{
		ProjectRoot: dir, WorkspacePath: dir,
		ChangeSet: &workspace.ChangeSet{Patch: "diff", PatchSHA256: "not-the-hash"},
	}
	if res := runCheck(t, integrityChecker{}, in, nil); res.Status != Failed {
		t.Fatalf("integrity = %+v", res)
	}
}

func TestSecretsCheckerNeverEchoesTheValue(t *testing.T) {
	dir := tempDir(t)
	const secret = "sk-abcdefghijklmnopqrstuvwxyz012345"
	writeFile(t, dir, "config.go", "const apiKey = \""+secret+"\"\n")
	files := []storage.ChangedFile{{Path: "config.go", Status: storage.ChangeCreated, SHA256: sha(secret)}}
	res := runCheck(t, secretsChecker{}, Input{ProjectRoot: dir, Files: files}, nil)
	if res.Status != Failed {
		t.Fatalf("secret not detected: %+v", res)
	}
	if strings.Contains(res.Summary, secret) || strings.Contains(strings.Join(res.Details, " "), secret) {
		t.Fatalf("secret value leaked into the result: %+v", res)
	}
}

func TestSecretsCheckerSkipsWithNoChangedFiles(t *testing.T) {
	if res := runCheck(t, secretsChecker{}, Input{ProjectRoot: t.TempDir()}, nil); res.Status != Blocked {
		t.Fatalf("secrets = %+v", res)
	}
}

func TestFilesCheckerHonorsExistAndAbsent(t *testing.T) {
	dir := tempDir(t)
	writeFile(t, dir, "present.txt", "x")
	ok := runCheck(t, filesChecker{}, Input{ProjectRoot: dir}, map[string]any{
		"exist": []string{"present.txt"}, "absent": []string{"missing.txt"},
	})
	if ok.Status != Passed {
		t.Fatalf("files = %+v", ok)
	}
	bad := runCheck(t, filesChecker{}, Input{ProjectRoot: dir}, map[string]any{
		"exist": []string{"missing.txt"}, "absent": []string{"present.txt"},
	})
	if bad.Status != Failed {
		t.Fatalf("files = %+v", bad)
	}
	escape := runCheck(t, filesChecker{}, Input{ProjectRoot: dir}, map[string]any{"exist": []string{"../etc/passwd"}})
	if escape.Status != Failed || len(escape.Details) == 0 {
		t.Fatalf("escaping path was accepted: %+v", escape)
	}
}

func TestDependenciesCheckerRequiresLockfile(t *testing.T) {
	dir := tempDir(t)
	writeFile(t, dir, "go.mod", "module example.com/x\n")
	res := runCheck(t, dependenciesChecker{}, Input{ProjectRoot: dir}, nil)
	if res.Status != Failed {
		t.Fatalf("missing go.sum was accepted: %+v", res)
	}
	writeFile(t, dir, "go.sum", "")
	if res := runCheck(t, dependenciesChecker{}, Input{ProjectRoot: dir}, nil); res.Status != Passed {
		t.Fatalf("dependencies = %+v", res)
	}
}

func TestCommandCheckerRefusesUndeclaredAndShell(t *testing.T) {
	dir := tempDir(t)
	cfg := config.Default()
	cfg.Verification = config.Verification{
		Enabled: true,
		Timeout: 30,
		Commands: []config.VerificationCommand{
			{Name: "echo-hello", Executable: "echo", Arguments: []string{"hello"}, WorkingDirectory: "project"},
			{Name: "false-command", Executable: "false", WorkingDirectory: "project"},
		},
	}
	in := Input{ProjectRoot: dir, Cfg: cfg}
	if res := runCheck(t, commandChecker{}, in, map[string]any{"name": "missing"}); res.Status != Blocked {
		t.Fatalf("undeclared command = %+v", res)
	}
	ok := runCheck(t, commandChecker{}, in, map[string]any{"name": "echo-hello"})
	if ok.Status != Passed || !strings.Contains(ok.Output, "hello") {
		t.Fatalf("echo-hello = %+v", ok)
	}
	if bad := runCheck(t, commandChecker{}, in, map[string]any{"name": "false-command"}); bad.Status != Failed {
		t.Fatalf("false-command = %+v", bad)
	}
}

func TestChecksForStepMapsNamesAndRequiresDeclaredCommands(t *testing.T) {
	cfg := config.Default()
	cfg.Verification.Auto = map[string][]string{"development": {"integrity", "echo-hello"}}
	cfg.Verification.Commands = []config.VerificationCommand{
		{Name: "echo-hello", Executable: "echo", Arguments: []string{"hello"}},
	}
	checks := ChecksForStep(cfg, Builtins(), "", "development")
	if len(checks) != 2 {
		t.Fatalf("checks = %+v", checks)
	}
	if checks[0].Type != "integrity" || !checks[0].Required {
		t.Errorf("first check = %+v", checks[0])
	}
	if checks[1].Type != "command" || checks[1].Params["name"] != "echo-hello" {
		t.Errorf("second check = %+v", checks[1])
	}
	cfg.Verification.Enabled = false
	if checks := ChecksForStep(cfg, Builtins(), "", "development"); checks != nil {
		t.Errorf("disabled verification still produced checks: %+v", checks)
	}
}

func TestEngineReportsBlockedUnknownChecker(t *testing.T) {
	engine := New(nil, core.SystemClock())
	// Execute, not Run: this test exercises checker semantics without a
	// store, and Run now requires persistence (ErrPersistenceNotConfigured).
	report, err := engine.Execute(context.Background(), Input{ProjectRoot: t.TempDir()}, []Check{
		{ID: "ghost", Type: "ghost", Required: true},
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if report.Passed() || report.RequiredFailed != 1 || report.Status != Blocked {
		t.Fatalf("report = %+v", report)
	}
	if !strings.Contains(report.Markdown("development"), "Blocking failures") {
		t.Errorf("markdown does not report the failure:\n%s", report.Markdown("development"))
	}
}

func TestEnginePersistsCampaignAndResults(t *testing.T) {
	dir := tempDir(t)
	store, err := storage.Open(filepath.Join(dir, "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "present.txt", "x")
	engine := New(store, core.SystemClock())
	proj := &storage.Project{ID: "prj_1", RootPath: dir}
	report, err := engine.Run(context.Background(), Input{
		Project: proj, RunID: "run_1", Step: "development", ChangeSetID: "chs_1",
	}, []Check{
		{ID: "present", Type: "files", Required: true, Params: map[string]any{"exist": []string{"present.txt"}}},
		{ID: "absent", Type: "files", Required: false, Params: map[string]any{"exist": []string{"nope.txt"}}},
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !report.Passed() {
		t.Fatalf("report = %+v", report)
	}
	stored, err := store.GetVerificationRun(report.ID)
	if err != nil {
		t.Fatalf("stored campaign: %v", err)
	}
	if stored.Status != storage.VerificationPassed || stored.Step != "development" || stored.ChangeSetID != "chs_1" || stored.Checks != 2 {
		t.Errorf("stored = %+v", stored)
	}
	results, err := store.ListCheckerResults(report.ID)
	if err != nil || len(results) != 2 {
		t.Fatalf("results = %+v, %v", results, err)
	}
	list, err := store.ListRunVerifications("run_1")
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}
}

// TestChangeSetFromStoredFlagsCorruptedFindings is SUBQ-04: rebuilding a
// change set from persistence must never silently drop unreadable findings.
func TestChangeSetFromStoredFlagsCorruptedFindings(t *testing.T) {
	cs := &storage.ChangeSet{ID: "chs_1", Findings: `[{"kind":"blocking"`}
	rebuilt := ChangeSetFromStored(cs, nil, "copy")
	blocking := rebuilt.Blocking()
	if len(blocking) != 1 || blocking[0].Kind != "corrupted-findings" {
		t.Fatalf("corrupted findings must become a blocking finding, got %+v", rebuilt.Findings)
	}
}

// TestChangeSetFromStoredUnknownSeverityBlocks is NEW-05: severities this
// build does not understand (empty, mis-cased, unknown, null element) fail
// closed as blocking, while the known benign severities stay non-blocking.
func TestChangeSetFromStoredUnknownSeverityBlocks(t *testing.T) {
	cs := &storage.ChangeSet{ID: "chs_1", Findings: `[
		{"kind":"empty-sev","severity":"","message":"m"},
		{"kind":"upper","severity":"BLOCKING","message":"m"},
		{"kind":"unknown","severity":"fatal","message":"m"},
		null,
		{"kind":"ok-info","severity":"info","message":"m"},
		{"kind":"ok-warning","severity":"warning","message":"m"}
	]`}
	rebuilt := ChangeSetFromStored(cs, nil, "copy")
	var blockedKinds []string
	for _, f := range rebuilt.Blocking() {
		blockedKinds = append(blockedKinds, f.Kind)
	}
	for i, f := range rebuilt.Findings {
		if f.IsBlocking() != (i < 4) {
			t.Errorf("finding %d (%q severity %q) blocking = %v, want %v", i, f.Kind, f.Severity, f.IsBlocking(), i < 4)
		}
	}
	for _, want := range []string{"empty-sev", "upper", "unknown"} {
		found := false
		for _, k := range blockedKinds {
			if k == want {
				found = true
			}
		}
		if !found {
			t.Errorf("kind %q must be blocking, blocked = %v", want, blockedKinds)
		}
	}
	// The rebuilt severity is canonicalized to blocking so downstream
	// consumers never see the unrecognized value.
	for _, f := range rebuilt.Findings[:4] {
		if f.Severity != workspace.SeverityBlocking {
			t.Errorf("finding %q severity = %q, want canonical blocking", f.Kind, f.Severity)
		}
	}
}

// TestChangeSetFromStoredHydratesBaselineHash is SUBQ-05: the baseline
// inventory hash lives on the workspace snapshot row and must be
// re-attached when a change set is rebuilt from storage.
func TestChangeSetFromStoredHydratesBaselineHash(t *testing.T) {
	cs := &storage.ChangeSet{ID: "chs_1", AfterHash: "after123"}
	rebuilt := ChangeSetFromStoredWithBaseline(cs, nil, "copy", "baseline456")
	if rebuilt.BaselineHash != "baseline456" {
		t.Fatalf("BaselineHash = %q, want snapshot inventory hash", rebuilt.BaselineHash)
	}
	if rebuilt.AfterHash != "after123" {
		t.Fatalf("AfterHash = %q, want stored after hash", rebuilt.AfterHash)
	}
	if plain := ChangeSetFromStored(cs, nil, "copy"); plain.BaselineHash != "" {
		t.Fatalf("plain rebuild without snapshot must leave BaselineHash empty, got %q", plain.BaselineHash)
	}
}

// TestEngineRunRequiresPersistence is N-08: Run and Persist must fail
// explicitly when the persistence contract is not satisfied, instead of
// silently returning success for evidence that was never recorded.
func TestEngineRunRequiresPersistence(t *testing.T) {
	check := []Check{{ID: "present", Type: "files", Required: true, Params: map[string]any{"exist": []string{}}}}
	dir := t.TempDir()

	noStore := New(nil, core.SystemClock())
	report, err := noStore.Run(context.Background(), Input{ProjectRoot: dir, Project: &storage.Project{ID: "prj_1"}}, check)
	if !errors.Is(err, ErrPersistenceNotConfigured) {
		t.Fatalf("Run without store = %v, want ErrPersistenceNotConfigured", err)
	}
	if report == nil {
		t.Fatal("Run without store must still return the executed report")
	}
	if err := noStore.Persist(Input{Project: &storage.Project{ID: "prj_1"}}, report); !errors.Is(err, ErrPersistenceNotConfigured) {
		t.Fatalf("Persist without store = %v, want ErrPersistenceNotConfigured", err)
	}
	if err := noStore.Persist(Input{}, nil); !errors.Is(err, ErrPersistenceNotConfigured) {
		t.Fatalf("Persist without project/report = %v, want ErrPersistenceNotConfigured", err)
	}
}
