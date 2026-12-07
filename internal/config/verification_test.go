package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func validVerificationConfig() *Config {
	cfg := Default()
	cfg.Verification = Verification{
		Enabled: true,
		Timeout: 60,
		Presets: false,
		Auto:    map[string][]string{"development": {"integrity"}},
		Commands: []VerificationCommand{
			{Name: "lint", Executable: "golangci-lint", Arguments: []string{"run"}, WorkingDirectory: "workspace"},
		},
	}
	return cfg
}

func expectInvalid(t *testing.T, cfg *Config, want string) {
	t.Helper()
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("validation = %v, want an error containing %q", err, want)
	}
}

func TestVerificationRejectsShellExecutable(t *testing.T) {
	cfg := validVerificationConfig()
	cfg.Verification.Commands[0].Executable = "/bin/bash"
	expectInvalid(t, cfg, "a shell")
}

func TestVerificationRejectsEmptyExecutable(t *testing.T) {
	cfg := validVerificationConfig()
	cfg.Verification.Commands[0].Executable = " "
	expectInvalid(t, cfg, "must not be empty")
}

func TestVerificationRejectsUnknownAutoCheck(t *testing.T) {
	cfg := validVerificationConfig()
	cfg.Verification.Auto = map[string][]string{"development": {"ghost-check"}}
	expectInvalid(t, cfg, "unknown checker or command")
}

func TestVerificationRejectsBadWorkingDirectory(t *testing.T) {
	cfg := validVerificationConfig()
	cfg.Verification.Commands[0].WorkingDirectory = "/tmp"
	expectInvalid(t, cfg, "working_directory")
}

func TestVerificationRejectsInvalidEnvName(t *testing.T) {
	cfg := validVerificationConfig()
	cfg.Verification.Commands[0].Env = []string{"NOT A NAME"}
	expectInvalid(t, cfg, "not a valid environment variable name")
}

func TestVerificationRejectsNonPositiveTimeout(t *testing.T) {
	cfg := validVerificationConfig()
	cfg.Verification.Timeout = 0
	expectInvalid(t, cfg, "verification.timeout must be > 0")
}

func TestVerificationCommandsIncludePresetsOnlyWithGoModule(t *testing.T) {
	cfg := validVerificationConfig()
	cfg.Verification.Commands = nil
	dir := t.TempDir()
	cfg.Verification.Presets = true
	if cmds := cfg.VerificationCommands(dir); len(cmds) != 0 {
		t.Fatalf("presets without go.mod = %+v", cmds)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmds := cfg.VerificationCommands(dir)
	names := map[string]bool{}
	for _, cmd := range cmds {
		names[cmd.Name] = true
	}
	for _, want := range []string{"go-build", "go-test", "go-vet"} {
		if !names[want] {
			t.Errorf("preset %q missing: %+v", want, cmds)
		}
	}
}

func TestVerificationDeclaredCommandWinsOverPreset(t *testing.T) {
	cfg := validVerificationConfig()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg.Verification.Presets = true
	cfg.Verification.Commands = []VerificationCommand{
		{Name: "go-test", Executable: "gotestsum", Arguments: []string{"--"}},
	}
	cmd, ok := cfg.VerificationCommand(dir, "go-test")
	if !ok || cmd.Executable != "gotestsum" {
		t.Fatalf("declared command was overridden: %+v", cmd)
	}
}
