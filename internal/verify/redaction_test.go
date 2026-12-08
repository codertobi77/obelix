package verify

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obelix-agency/obelix/internal/config"
)

func TestCommandCheckerRedactsDeclaredSecrets(t *testing.T) {
	dir := tempDir(t)
	script := filepath.Join(dir, "show.sh")
	body := "#!/bin/sh\necho out-$MY_SECRET\necho err-$MY_SECRET >&2\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MY_SECRET", "s3cr3t-value-1234")
	cfg := config.Default()
	cfg.Verification.Commands = []config.VerificationCommand{{
		Name: "show", Executable: script, WorkingDirectory: "project", Env: []string{"MY_SECRET"},
	}}
	res := runCheck(t, commandChecker{}, Input{ProjectRoot: dir, Cfg: cfg}, map[string]any{"name": "show"})
	if res.Status != Passed {
		t.Fatalf("command = %+v, want passed", res)
	}
	if strings.Contains(res.Output, "s3cr3t-value-1234") {
		t.Fatalf("secret leaked into persisted output: %q", res.Output)
	}
	if !strings.Contains(res.Output, "***") {
		t.Fatalf("expected redaction marker in output: %q", res.Output)
	}
}
