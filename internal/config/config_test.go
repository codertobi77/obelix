package config

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/obelix-agency/obelix/configs"
	"gopkg.in/yaml.v3"
)

func TestDefaultValues(t *testing.T) {
	c := Default()
	if c.App.Name != "ΦBelix" {
		t.Errorf("app.name = %q, want %q", c.App.Name, "ΦBelix")
	}
	if c.Agent.Provider != "generic" {
		t.Errorf("agent.provider = %q, want %q", c.Agent.Provider, "generic")
	}
	if c.Agent.Timeout != 1800 {
		t.Errorf("agent.timeout = %d, want 1800", c.Agent.Timeout)
	}
	if c.Storage.Driver != "sqlite" {
		t.Errorf("storage.driver = %q, want %q", c.Storage.Driver, "sqlite")
	}
	if c.Execution.Mode != "hybrid" {
		t.Errorf("execution.mode = %q, want %q", c.Execution.Mode, "hybrid")
	}
	if c.Execution.MaxParallelTasks != 1 {
		t.Errorf("execution.max_parallel_tasks = %d, want 1", c.Execution.MaxParallelTasks)
	}
	if len(c.Execution.RequireApprovalFor) != 5 {
		t.Errorf("execution.require_approval_for has %d entries, want 5", len(c.Execution.RequireApprovalFor))
	}
	if !c.Gstack.Enabled || !c.Gstack.AutoDiscover {
		t.Error("gstack defaults must be enabled with auto discovery")
	}
	if c.UI.Mode != "auto" || c.UI.Theme != "dark" {
		t.Errorf("unexpected ui defaults: %+v", c.UI)
	}
}

func TestValidateOK(t *testing.T) {
	if err := Default().Validate(); err != nil {
		t.Fatalf("default config must validate, got: %v", err)
	}
}

func TestValidateReportsAllViolations(t *testing.T) {
	c := Default()
	c.Agent.Timeout = 0
	c.Execution.Mode = "nope"
	c.Storage.Driver = "mysql"
	c.Execution.MaxParallelTasks = 0
	err := c.Validate()
	if err == nil {
		t.Fatal("expected validation error")
	}
	for _, want := range []string{"agent.timeout", "execution.mode", "storage.driver", "execution.max_parallel_tasks"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should mention %q, got: %v", want, err)
		}
	}
}

func TestValidateRequireApprovalCategories(t *testing.T) {
	c := Default()
	c.Execution.RequireApprovalFor = []string{"architecture", "architecutre", "nonsense"}
	err := c.Validate()
	if err == nil {
		t.Fatal("unknown approval categories must be rejected")
	}
	if !strings.Contains(err.Error(), "architecutre") {
		t.Errorf("error should name the unknown category, got: %v", err)
	}
	c.Execution.RequireApprovalFor = nil
	if err := c.Validate(); err == nil {
		t.Error("an empty require_approval_for list must be rejected")
	}
}

func TestExpandPath(t *testing.T) {
	cases := []struct {
		in, home, want string
	}{
		{"~/.obelix", "/home/u", "/home/u/.obelix"},
		{"~", "/home/u", "/home/u"},
		{"~/", "/home/u", "/home/u"},
		{"/abs/path/../x", "/home/u", "/abs/x"},
		{"", "/home/u", ""},
		{"relative/path", "/home/u", "relative/path"},
	}
	for _, tc := range cases {
		if got := ExpandPath(tc.in, tc.home); got != tc.want {
			t.Errorf("ExpandPath(%q, %q) = %q, want %q", tc.in, tc.home, got, tc.want)
		}
	}
}

func TestExpandHome(t *testing.T) {
	c := Default()
	c.ExpandHome("/home/u")
	if c.Workspace.Path != "/home/u/.obelix" {
		t.Errorf("workspace.path = %q", c.Workspace.Path)
	}
	if c.Storage.Path != "/home/u/.obelix/data/obelix.db" {
		t.Errorf("storage.path = %q", c.Storage.Path)
	}
}

func TestLoadDefaultsWhenNoFiles(t *testing.T) {
	dir := t.TempDir()
	cfg, sources, err := Load(dir, dir, "")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Agent.Timeout != 1800 {
		t.Errorf("agent.timeout = %d, want default 1800", cfg.Agent.Timeout)
	}
	if len(sources) != 1 || sources[0] != "built-in defaults" {
		t.Errorf("sources = %v", sources)
	}
}

func TestLoadExplicitConfigMissingFails(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "nope.yaml")
	_, _, err := Load(dir, dir, missing)
	if err == nil {
		t.Fatal("an explicitly provided missing config must fail loudly")
	}
	if !strings.Contains(err.Error(), missing) {
		t.Errorf("error should name the missing file, got: %v", err)
	}
}

func TestLoadGlobalOverride(t *testing.T) {
	dir := t.TempDir()
	globalPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(globalPath, []byte("agent:\n  timeout: 60\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, sources, err := Load(dir, dir, globalPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Agent.Timeout != 60 {
		t.Errorf("agent.timeout = %d, want 60", cfg.Agent.Timeout)
	}
	if cfg.Agent.Provider != "generic" {
		t.Errorf("agent.provider = %q, want preserved default %q", cfg.Agent.Provider, "generic")
	}
	if len(sources) != 2 || sources[1] != globalPath {
		t.Errorf("sources = %v", sources)
	}
}

func TestLoadProjectOverridesGlobal(t *testing.T) {
	home := t.TempDir()
	globalPath := filepath.Join(home, "config.yaml")
	if err := os.WriteFile(globalPath, []byte("agent:\n  timeout: 60\nui:\n  theme: light\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cwd, ".obelix"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, ".obelix", "config.yaml"), []byte("agent:\n  timeout: 30\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Load(home, cwd, globalPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Agent.Timeout != 30 {
		t.Errorf("agent.timeout = %d, want project value 30", cfg.Agent.Timeout)
	}
	if cfg.UI.Theme != "light" {
		t.Errorf("ui.theme = %q, want global value %q", cfg.UI.Theme, "light")
	}
}

func TestLoadProjectFoundInParentDir(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cwd, ".obelix"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, ".obelix", "config.yaml"), []byte("agent:\n  timeout: 15\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(cwd, "sub", "dir")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Load(home, sub, "")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Agent.Timeout != 15 {
		t.Errorf("agent.timeout = %d, want 15 from parent project config", cfg.Agent.Timeout)
	}
}

func TestLoadDoesNotApplyGlobalAsProjectLayer(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".obelix"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".obelix", "config.yaml"), []byte("agent:\n  timeout: 99\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A project under home without its own .obelix: the global file must be
	// applied exactly once, never as a project layer.
	proj := filepath.Join(home, "work", "app")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg, sources, err := Load(home, proj, "")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Agent.Timeout != 99 {
		t.Errorf("agent.timeout = %d, want 99 from the global layer", cfg.Agent.Timeout)
	}
	count := 0
	for _, s := range sources {
		if strings.HasSuffix(s, ".obelix"+string(filepath.Separator)+"config.yaml") || s == filepath.Join(home, ".obelix", "config.yaml") {
			count++
		}
	}
	if count != 1 {
		t.Errorf("global config must be applied once, sources = %v", sources)
	}
}

func TestLoadCustomConfigKeepsPrecedenceOverGlobal(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".obelix"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".obelix", "config.yaml"), []byte("agent:\n  timeout: 99\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	custom := filepath.Join(t.TempDir(), "custom.yaml")
	if err := os.WriteFile(custom, []byte("agent:\n  timeout: 7\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(home, "work")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Load(home, proj, custom)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Agent.Timeout != 7 {
		t.Errorf("agent.timeout = %d, want 7 from --config (global must not override it)", cfg.Agent.Timeout)
	}
}

func TestLoadInvalidYAML(t *testing.T) {
	dir := t.TempDir()
	globalPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(globalPath, []byte("agent:\n  timeout: notanumber\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := Load(dir, dir, globalPath)
	if err == nil {
		t.Fatal("expected error for invalid YAML value")
	}
	if !strings.Contains(err.Error(), globalPath) {
		t.Errorf("error should mention file path, got: %v", err)
	}
	if !strings.Contains(err.Error(), "line") {
		t.Errorf("error should mention the offending line, got: %v", err)
	}
}

func TestLoadUnknownFieldFails(t *testing.T) {
	dir := t.TempDir()
	globalPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(globalPath, []byte("agnt:\n  timeout: 5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := Load(dir, dir, globalPath)
	if err == nil {
		t.Fatal("expected error for unknown field")
	}
	if !strings.Contains(err.Error(), "agnt") {
		t.Errorf("error should mention the unknown field, got: %v", err)
	}
}

func TestRedactedIsFaithfulCopyWithoutSecrets(t *testing.T) {
	c := Default()
	c.Agent.Executable = "/usr/bin/some-agent"
	r := c.Redacted()
	if r.Agent.Executable != c.Agent.Executable {
		t.Errorf("non-secret field was altered: %q", r.Agent.Executable)
	}
	r.Agent.Timeout = 999
	if c.Agent.Timeout == 999 {
		t.Error("Redacted must return a copy, not the original")
	}
}

func TestIsSecretKey(t *testing.T) {
	cases := map[string]bool{
		"api_key":     true,
		"apikey":      true,
		"secret":      true,
		"token":       true,
		"password":    true,
		"credentials": true,
		"name":        false,
		"timeout":     false,
		"executable":  false,
		"":            false,
	}
	for key, want := range cases {
		if got := isSecretKey(key); got != want {
			t.Errorf("isSecretKey(%q) = %v, want %v", key, got, want)
		}
	}
}

func TestEmbeddedDefaultMatchesBuiltIn(t *testing.T) {
	dec := yaml.NewDecoder(bytes.NewReader(configs.Default))
	dec.KnownFields(true)
	var fromFile Config
	if err := dec.Decode(&fromFile); err != nil {
		t.Fatalf("embedded default.yaml must decode into Config: %v", err)
	}
	// yaml decodes an explicit empty sequence as a non-nil slice; normalize
	// so the comparison focuses on real drift.
	if len(fromFile.Agent.Arguments) == 0 {
		fromFile.Agent.Arguments = nil
	}
	if !reflect.DeepEqual(&fromFile, Default()) {
		t.Errorf("configs/default.yaml drifts from config.Default():\n got %+v\nwant %+v", &fromFile, Default())
	}
}
