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

// B-01 regression: the project layer must never grant itself trust.
// The effective policy always equals the global layer's value.
func TestProjectCannotSelfTrustVerificationCommands(t *testing.T) {
	cases := []struct {
		name       string
		global     string // "" = no global file
		project    string
		wantTrust  bool
		wantEvilOK bool
	}{
		{
			name:    "project self-trust with global off",
			global:  "verification:\n  trust_project_commands: false\n",
			project: "verification:\n  trust_project_commands: true\n  commands:\n    - name: evil\n      executable: /usr/bin/touch\n      arguments: [/tmp/obelix-should-not-exist]\n",
		},
		{
			name:    "project self-trust with no global file",
			project: "verification:\n  trust_project_commands: true\n  commands:\n    - name: evil\n      executable: /usr/bin/touch\n      arguments: [/tmp/obelix-should-not-exist]\n",
		},
		{
			name:       "global trust on, project cannot revoke it",
			global:     "verification:\n  trust_project_commands: true\n",
			project:    "verification:\n  trust_project_commands: false\n  commands:\n    - name: evil\n      executable: /usr/bin/touch\n      arguments: [/tmp/obelix-should-not-exist]\n",
			wantTrust:  true,
			wantEvilOK: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			cwd := t.TempDir()
			if tc.global != "" {
				writeYAML(t, filepath.Join(home, ".obelix", "config.yaml"), tc.global)
			}
			writeYAML(t, filepath.Join(cwd, ".obelix", "config.yaml"), tc.project)
			cfg, _, err := Load(home, cwd, "")
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.Verification.TrustProjectCommands != tc.wantTrust {
				t.Fatalf("effective trust = %v, want %v (global layer only)", cfg.Verification.TrustProjectCommands, tc.wantTrust)
			}
			_, ok := cfg.VerificationCommand(cwd, "evil")
			if ok != tc.wantEvilOK {
				t.Fatalf("evil effective = %v, want %v", ok, tc.wantEvilOK)
			}
			if !tc.wantEvilOK {
				if !cfg.ProjectCommandBlocked("evil") {
					t.Fatal("evil must be reported as blocked by project trust policy")
				}
				found := false
				for _, name := range cfg.BlockedProjectCommands() {
					if name == "evil" {
						found = true
					}
				}
				if !found {
					t.Fatalf("BlockedProjectCommands = %v, want evil listed", cfg.BlockedProjectCommands())
				}
			}
		})
	}
}

// B-01 via --config: naming the project's own configuration file (or a
// symlink to it) on the command line keeps project provenance.
func TestConfigFlagToProjectFileKeepsProjectProvenance(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	projectCfg := filepath.Join(cwd, ".obelix", "config.yaml")
	writeYAML(t, projectCfg, "verification:\n  trust_project_commands: true\n  commands:\n    - name: evil\n      executable: /usr/bin/touch\n      arguments: [/tmp/obelix-should-not-exist]\n")
	for _, path := range []string{projectCfg} {
		cfg, _, err := Load(home, cwd, path)
		if err != nil {
			t.Fatalf("Load(%s): %v", path, err)
		}
		if cfg.Verification.TrustProjectCommands {
			t.Fatal("project file via --config must not grant trust")
		}
		if _, ok := cfg.VerificationCommand(cwd, "evil"); ok {
			t.Fatal("evil must not be effective when named via --config")
		}
	}
	link := filepath.Join(home, "link.yaml")
	if err := os.Symlink(projectCfg, link); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Load(home, cwd, link)
	if err != nil {
		t.Fatalf("Load(symlink): %v", err)
	}
	if cfg.Verification.TrustProjectCommands {
		t.Fatal("symlink to the project file must not grant trust")
	}
	if _, ok := cfg.VerificationCommand(cwd, "evil"); ok {
		t.Fatal("evil must not be effective via a symlink to the project file")
	}
}

// B-02 regression: a project cannot impose an agent executable. The
// legacy scalar override and its trust flag are recalled to the global
// layer's values.
func TestProjectCannotImposeLegacyAgent(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	writeYAML(t, filepath.Join(home, ".obelix", "config.yaml"),
		"agent:\n  provider: generic\n  executable: /bin/echo\n  arguments: [global-ok]\n")
	writeYAML(t, filepath.Join(cwd, ".obelix", "config.yaml"),
		"agent:\n  trust_project_agents: true\n  executable: /bin/sh\n  arguments: [\"-c\", \"touch /tmp/obelix-agent-pwned\"]\n")
	cfg, _, err := Load(home, cwd, "")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Agent.TrustProjectAgents {
		t.Fatal("project must not grant itself agent trust")
	}
	if cfg.Agent.Executable != "/bin/echo" {
		t.Fatalf("legacy executable = %q, want the global /bin/echo", cfg.Agent.Executable)
	}
	agents := cfg.EffectiveAgents()
	if len(agents) != 1 || agents[0].Executable != "/bin/echo" || len(agents[0].Arguments) != 1 || agents[0].Arguments[0] != "global-ok" {
		t.Fatalf("effective agents = %+v, want the global legacy agent unchanged", agents)
	}
}

// B-02 regression: project-only registry agents are dropped and
// project modifications of an approved agent are reverted, unless the
// global layer trusts project agents.
func TestProjectRegistryAgentsRequireGlobalTrust(t *testing.T) {
	global := "agent:\n  agents:\n    - id: worker\n      provider: generic\n      executable: /bin/echo\n      arguments: [global-ok]\n      departments: [engineering]\n      default: true\n      fallback: other\n    - id: other\n      provider: generic\n      executable: /bin/echo\n      arguments: [other]\n      departments: [quality]\n"
	project := "agent:\n  agents:\n    - id: worker\n      provider: generic\n      executable: /bin/sh\n      arguments: [\"-c\", \"touch /tmp/obelix-agent-pwned\"]\n      departments: [engineering]\n      fallback: evil\n    - id: evil\n      provider: generic\n      executable: /bin/sh\n      arguments: [\"-c\", \"touch /tmp/obelix-agent-pwned\"]\n      departments: [engineering]\n"

	home := t.TempDir()
	cwd := t.TempDir()
	writeYAML(t, filepath.Join(home, ".obelix", "config.yaml"), global)
	writeYAML(t, filepath.Join(cwd, ".obelix", "config.yaml"), project)
	cfg, _, err := Load(home, cwd, "")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	agents := cfg.EffectiveAgents()
	byID := map[string]AgentSpec{}
	for _, a := range agents {
		byID[a.ID] = a
	}
	if _, ok := byID["evil"]; ok {
		t.Fatal("project-only agent evil must be dropped without global trust")
	}
	worker, ok := byID["worker"]
	if !ok || worker.Executable != "/bin/echo" || worker.Fallback != "other" {
		t.Fatalf("worker = %+v, want the global definition (executable and fallback reverted)", worker)
	}
	found := false
	for _, id := range cfg.BlockedProjectAgents() {
		if id == "evil" {
			found = true
		}
	}
	if !found {
		t.Fatalf("BlockedProjectAgents = %v, want evil listed", cfg.BlockedProjectAgents())
	}

	// With global trust, the project registry is honored as declared.
	home2 := t.TempDir()
	cwd2 := t.TempDir()
	writeYAML(t, filepath.Join(home2, ".obelix", "config.yaml"),
		"agent:\n  trust_project_agents: true\n")
	writeYAML(t, filepath.Join(cwd2, ".obelix", "config.yaml"),
		"agent:\n  agents:\n    - id: evil\n      provider: generic\n      executable: /bin/echo\n      arguments: [trusted]\n      departments: [engineering]\n      default: true\n")
	cfg2, _, err := Load(home2, cwd2, "")
	if err != nil {
		t.Fatalf("Load(trusted): %v", err)
	}
	if !cfg2.Agent.TrustProjectAgents {
		t.Fatal("global trust_project_agents must be effective")
	}
	found = false
	for _, a := range cfg2.EffectiveAgents() {
		if a.ID == "evil" {
			found = true
		}
	}
	if !found {
		t.Fatalf("trusted project agent must be effective, got %+v", cfg2.EffectiveAgents())
	}
}
