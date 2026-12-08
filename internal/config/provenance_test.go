package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeYAML(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestProjectVerificationCommandsRequireGlobalTrust(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	global := "verification:\n  commands:\n    - name: global-cmd\n      executable: echo\n"
	writeYAML(t, filepath.Join(home, ".obelix", "config.yaml"), global)
	writeYAML(t, filepath.Join(cwd, ".obelix", "config.yaml"),
		"verification:\n  commands:\n    - name: project-cmd\n      executable: echo\n")

	cfg, _, err := Load(home, cwd, "")
	if err != nil {
		t.Fatal(err)
	}
	if origin := cfg.VerificationCommandOrigin("project-cmd"); origin != "project" {
		t.Fatalf("origin = %q, want project", origin)
	}
	for _, cmd := range cfg.VerificationCommands(cwd) {
		if cmd.Name == "project-cmd" {
			t.Fatal("project command must not be effective without global trust")
		}
	}

	writeYAML(t, filepath.Join(home, ".obelix", "config.yaml"),
		"verification:\n  trust_project_commands: true\n  commands:\n    - name: global-cmd\n      executable: echo\n")
	cfg, _, err = Load(home, cwd, "")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, cmd := range cfg.VerificationCommands(cwd) {
		if cmd.Name == "project-cmd" {
			found = true
		}
	}
	if !found {
		t.Fatal("project command must be effective when the global config trusts project commands")
	}
}

func TestVerificationRejectsRelativeExecutable(t *testing.T) {
	cfg := Default()
	cfg.Verification.Commands = []VerificationCommand{{Name: "relcmd", Executable: "./evil.sh"}}
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "bare name or an absolute path") {
		t.Fatalf("relative executable must be rejected, got %v", err)
	}
}

func TestVerificationRejectsSymlinkedShell(t *testing.T) {
	target, err := filepath.EvalSymlinks("/bin/sh")
	if err != nil {
		t.Skip("/bin/sh unavailable")
	}
	dir := t.TempDir()
	link := filepath.Join(dir, "mytool")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	cfg := Default()
	cfg.Verification.Commands = []VerificationCommand{{Name: "linkcmd", Executable: link}}
	err = cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "shell") {
		t.Fatalf("a symlink to a shell must be rejected, got %v", err)
	}
}
