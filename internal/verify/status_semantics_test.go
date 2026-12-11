package verify

import (
	"context"
	"strings"
	"testing"

	"github.com/obelix-agency/obelix/internal/config"
	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/storage"
)

func TestDependenciesCheckerNoManifestIsNotApplicable(t *testing.T) {
	dir := tempDir(t)
	res := runCheck(t, dependenciesChecker{}, Input{ProjectRoot: dir}, nil)
	if res.Status != NotApplicable {
		t.Fatalf("no manifest = %+v, want not_applicable", res)
	}
}

func TestDependenciesCheckerUnsupportedManifestBlocked(t *testing.T) {
	dir := tempDir(t)
	writeFile(t, dir, "requirements.txt", "requests==2.0\n")
	res := runCheck(t, dependenciesChecker{}, Input{ProjectRoot: dir}, nil)
	if res.Status != Blocked {
		t.Fatalf("unsupported manifest = %+v, want blocked", res)
	}
}

func TestDependenciesCheckerNestedManifests(t *testing.T) {
	dir := tempDir(t)
	writeFile(t, dir, "sub/package.json", "{}")
	res := runCheck(t, dependenciesChecker{}, Input{ProjectRoot: dir}, nil)
	if res.Status != Failed {
		t.Fatalf("nested manifest without lockfile = %+v, want failed", res)
	}
	writeFile(t, dir, "sub/package-lock.json", "{}")
	if res := runCheck(t, dependenciesChecker{}, Input{ProjectRoot: dir}, nil); res.Status != Passed {
		t.Fatalf("nested manifest with lockfile = %+v, want passed", res)
	}
}

func TestDependenciesCheckerEmptyLockfileFails(t *testing.T) {
	dir := tempDir(t)
	writeFile(t, dir, "package.json", "{}")
	writeFile(t, dir, "package-lock.json", "")
	res := runCheck(t, dependenciesChecker{}, Input{ProjectRoot: dir}, nil)
	if res.Status != Failed {
		t.Fatalf("empty lockfile = %+v, want failed", res)
	}
}

func TestDependenciesCheckerEmptyGoSumWithRequiresFails(t *testing.T) {
	dir := tempDir(t)
	writeFile(t, dir, "go.mod", "module example.com/x\n\nrequire example.com/y v1.0.0\n")
	writeFile(t, dir, "go.sum", "")
	res := runCheck(t, dependenciesChecker{}, Input{ProjectRoot: dir}, nil)
	if res.Status != Failed {
		t.Fatalf("empty go.sum with requires = %+v, want failed", res)
	}
}

func TestSecretsCheckerScansLargeFiles(t *testing.T) {
	dir := tempDir(t)
	body := strings.Repeat("a", (1<<20)+16) + "\nAKIA1234567890ABCDEF\n"
	writeFile(t, dir, "big.txt", body)
	res := runCheck(t, secretsChecker{}, Input{
		ProjectRoot: dir,
		Files:       []storage.ChangedFile{{Path: "big.txt", Status: storage.ChangeCreated, Size: int64(len(body))}},
	}, nil)
	if res.Status != Failed {
		t.Fatalf("large file secret = %+v, want failed", res)
	}
}

func TestSecretsCheckerBinaryIsBlocked(t *testing.T) {
	dir := tempDir(t)
	writeFile(t, dir, "blob.bin", string([]byte{0, 1, 2, 3}))
	res := runCheck(t, secretsChecker{}, Input{
		ProjectRoot: dir,
		Files:       []storage.ChangedFile{{Path: "blob.bin", Status: storage.ChangeCreated}},
	}, nil)
	if res.Status != Blocked {
		t.Fatalf("binary file = %+v, want blocked (unscannable)", res)
	}
}

func TestSecretsCheckerNoFilesBlocked(t *testing.T) {
	dir := tempDir(t)
	res := runCheck(t, secretsChecker{}, Input{ProjectRoot: dir}, nil)
	if res.Status != Blocked {
		t.Fatalf("no files = %+v, want blocked", res)
	}
}

func TestFilesCheckerWithoutParamsBlocked(t *testing.T) {
	dir := tempDir(t)
	res := runCheck(t, filesChecker{}, Input{ProjectRoot: dir}, nil)
	if res.Status != Blocked {
		t.Fatalf("no expectations = %+v, want blocked", res)
	}
}

func TestGitCheckerNotAGitTreeNotApplicable(t *testing.T) {
	dir := tempDir(t)
	res := runCheck(t, gitChecker{}, Input{ProjectRoot: dir}, nil)
	if res.Status != NotApplicable {
		t.Fatalf("non-git tree = %+v, want not_applicable", res)
	}
}

func TestGoPresetVisibilityWithoutGoModule(t *testing.T) {
	cfg := config.Default()
	dir := tempDir(t)
	checks := Checks(cfg, Builtins(), dir, []string{"go-build"})
	if len(checks) != 1 {
		t.Fatalf("preset must stay visible, got %+v", checks)
	}
	if checks[0].Required {
		t.Fatal("go preset without a Go project must be optional")
	}
	res := runCheck(t, commandChecker{}, Input{ProjectRoot: dir, Cfg: cfg}, map[string]any{"name": "go-build"})
	if res.Status != NotApplicable {
		t.Fatalf("go-build without go.mod = %+v, want not_applicable", res)
	}
	writeFile(t, dir, "go.mod", "module example.com/x\n")
	checks = Checks(cfg, Builtins(), dir, []string{"go-build"})
	if len(checks) != 1 || !checks[0].Required {
		t.Fatalf("go preset in a Go project must be required, got %+v", checks)
	}
}

func TestRequiredNotApplicableBlocksCampaign(t *testing.T) {
	dir := tempDir(t)
	engine := New(nil, core.SystemClock())
	// Execute, not Run: checker semantics only; see
	// TestEngineRunRequiresPersistence for the Run contract.
	report, err := engine.Execute(context.Background(), Input{ProjectRoot: dir}, []Check{{
		ID: "dependencies", Type: "dependencies", Required: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if report.Passed() || report.Status != Blocked {
		t.Fatalf("required not_applicable must block the campaign, got %+v", report)
	}
	report, err = engine.Execute(context.Background(), Input{ProjectRoot: dir}, []Check{{
		ID: "dependencies", Type: "dependencies", Required: false,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !report.Passed() {
		t.Fatalf("optional not_applicable must not block, got %+v", report)
	}
}
