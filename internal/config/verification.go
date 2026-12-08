package config

import (
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// Shell executables are refused outright: a verification command is a
// separate argv, never a shell string that a workflow could influence.
var forbiddenShells = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "fish": true, "csh": true,
	"tcsh": true, "ksh": true, "dash": true, "cmd": true, "cmd.exe": true,
	"powershell": true, "powershell.exe": true, "pwsh": true, "pwsh.exe": true,
}

// defaultAutoChecks returns the verification suite run at each lifecycle
// step. Preset commands are only available when the project actually uses
// the corresponding toolchain, so a non-Go project records a skipped
// limitation instead of a false success.
func defaultAutoChecks() map[string][]string {
	return map[string][]string{
		"development":       {"integrity", "secrets", "go-build"},
		"quality_assurance": {"integrity", "secrets", "go-test"},
		"security_review":   {"secrets", "dependencies"},
		"delivery":          {"delivery"},
	}
}

// defaultPreAgentChecks runs before the agent at the steps where a report
// would otherwise be requested before the code was proven to build.
func defaultPreAgentChecks() map[string][]string {
	return map[string][]string{
		"quality_assurance": {"go-build", "go-test"},
	}
}

// VerificationCommands returns the effective named commands: the configured
// ones, plus the built-in Go presets when enabled and a go.mod exists in
// the project root. Presets never override an explicitly configured name.
// VerificationCommandOrigin returns the configuration layer that
// introduced a named verification command: "global" (including
// commands constructed in code) or "project".
func (c *Config) VerificationCommandOrigin(name string) string {
	if c == nil {
		return ""
	}
	if origin, ok := c.verificationOrigins[name]; ok {
		return origin
	}
	return "global"
}

func (c *Config) markVerificationOrigins(origin string) {
	if c.verificationOrigins == nil {
		c.verificationOrigins = map[string]string{}
	}
	for _, cmd := range c.Verification.Commands {
		c.verificationOrigins[cmd.Name] = origin
	}
}

func (c *Config) VerificationCommands(projectRoot string) []VerificationCommand {
	var commands []VerificationCommand
	for _, cmd := range c.Verification.Commands {
		if c.VerificationCommandOrigin(cmd.Name) == "project" && !c.Verification.TrustProjectCommands {
			continue
		}
		commands = append(commands, cmd)
	}
	if c.Verification.Presets && hasGoModule(projectRoot) {
		names := map[string]bool{}
		for _, cmd := range commands {
			names[cmd.Name] = true
		}
		for _, preset := range goPresets() {
			if !names[preset.Name] {
				commands = append(commands, preset)
			}
		}
	}
	sort.SliceStable(commands, func(i, j int) bool { return commands[i].Name < commands[j].Name })
	return commands
}

// VerificationCommand looks up a named command in the effective set.
func (c *Config) VerificationCommand(projectRoot, name string) (VerificationCommand, bool) {
	for _, cmd := range c.VerificationCommands(projectRoot) {
		if cmd.Name == name {
			return cmd, true
		}
	}
	return VerificationCommand{}, false
}

func goPresets() []VerificationCommand {
	return []VerificationCommand{
		{Name: "go-build", Description: "compile every package", Executable: "go", Arguments: []string{"build", "./..."}, WorkingDirectory: "workspace"},
		{Name: "go-test", Description: "run the Go test suite", Executable: "go", Arguments: []string{"test", "./..."}, WorkingDirectory: "workspace"},
		{Name: "go-vet", Description: "run the Go vet checks", Executable: "go", Arguments: []string{"vet", "./..."}, WorkingDirectory: "workspace"},
	}
}

func hasGoModule(projectRoot string) bool {
	if strings.TrimSpace(projectRoot) == "" {
		return false
	}
	info, err := os.Stat(path.Join(projectRoot, "go.mod"))
	return err == nil && !info.IsDir()
}

// resolvesToShell reports whether an executable name or path resolves
// (through PATH and symlinks) to a known shell binary. A renamed or
// linked shell is still a shell.
func resolvesToShell(executable string) bool {
	resolved := executable
	if !strings.Contains(executable, "/") {
		p, err := exec.LookPath(executable)
		if err != nil {
			return false
		}
		resolved = p
	}
	if target, err := filepath.EvalSymlinks(resolved); err == nil {
		resolved = target
	}
	return forbiddenShells[strings.ToLower(path.Base(resolved))]
}

// validateVerification checks the controlled command policy. A command
// names an executable and a separate argv; a shell or an empty executable
// is a configuration error, not a runtime surprise.
func (c *Config) validateVerification(errs *[]string) {
	if c.Verification.Timeout <= 0 {
		*errs = append(*errs, fmt.Sprintf("verification.timeout must be > 0 (got %d)", c.Verification.Timeout))
	}
	seen := map[string]bool{}
	for i, cmd := range c.Verification.Commands {
		label := fmt.Sprintf("verification.commands[%d]", i)
		if !validAgentID(cmd.Name) {
			*errs = append(*errs, fmt.Sprintf("%s.name: %q is not a valid command name", label, cmd.Name))
			continue
		}
		label = fmt.Sprintf("verification.commands[%s]", cmd.Name)
		if seen[cmd.Name] {
			*errs = append(*errs, fmt.Sprintf("%s: duplicate command name", label))
		}
		seen[cmd.Name] = true
		if strings.TrimSpace(cmd.Executable) == "" {
			*errs = append(*errs, fmt.Sprintf("%s.executable must not be empty", label))
		} else if strings.Contains(cmd.Executable, "/") && !path.IsAbs(cmd.Executable) {
			*errs = append(*errs, fmt.Sprintf("%s.executable: %q must be a bare name or an absolute path", label, cmd.Executable))
		} else if forbiddenShells[strings.ToLower(path.Base(cmd.Executable))] || resolvesToShell(cmd.Executable) {
			*errs = append(*errs, fmt.Sprintf("%s.executable: a shell (%q) is not allowed; declare a real argv", label, cmd.Executable))
		}
		if cmd.Timeout < 0 {
			*errs = append(*errs, fmt.Sprintf("%s.timeout must be >= 0 (got %d)", label, cmd.Timeout))
		}
		switch cmd.WorkingDirectory {
		case "", "project", "workspace":
		default:
			*errs = append(*errs, fmt.Sprintf("%s.working_directory must be project or workspace (got %q)", label, cmd.WorkingDirectory))
		}
		for _, name := range cmd.Env {
			if !validConfigEnvName(name) {
				*errs = append(*errs, fmt.Sprintf("%s.env: %q is not a valid environment variable name", label, name))
			}
		}
	}
	known := map[string]bool{
		"integrity": true, "secrets": true, "artifacts": true, "files": true,
		"git": true, "delivery": true, "dependencies": true, "prior_checks": true,
		"go-build": true, "go-test": true, "go-vet": true,
	}
	for _, cmd := range c.Verification.Commands {
		known[cmd.Name] = true
	}
	for _, suite := range []struct {
		label string
		m     map[string][]string
	}{{"verification.auto", c.Verification.Auto}, {"verification.pre_agent", c.Verification.PreAgent}} {
		for step, checks := range suite.m {
			if strings.TrimSpace(step) == "" {
				*errs = append(*errs, suite.label+": an empty step name is not allowed")
				continue
			}
			for _, name := range checks {
				if !known[name] {
					*errs = append(*errs, fmt.Sprintf("%s[%s]: unknown checker or command %q", suite.label, step, name))
				}
			}
		}
	}
}
