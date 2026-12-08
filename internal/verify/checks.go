package verify

import (
	"os"
	"path/filepath"

	"github.com/obelix-agency/obelix/internal/config"
)

// ChecksForStep resolves the automatic verification suite of a lifecycle
// step from the configuration. A name is either a built-in checker type or
// a named command declared in `verification.commands`: neither a workflow
// nor an ambient name can select an arbitrary executable.
//
// Every automatic check is required. A check that cannot run is recorded as
// skipped or blocked and therefore never counts as a pass.
func ChecksForStep(cfg *config.Config, reg *Registry, projectRoot, step string) []Check {
	if cfg == nil || !cfg.Verification.Enabled {
		return nil
	}
	return Checks(cfg, reg, projectRoot, cfg.Verification.Auto[step])
}

// Checks resolves a list of names into checks: a built-in type or a
// named command. Nothing is dropped silently: an unknown name is kept
// as a command check so it is blocked and reported, and a Go preset
// without a Go project stays visible as an optional not-applicable
// result.
func Checks(cfg *config.Config, reg *Registry, projectRoot string, names []string) []Check {
	if cfg == nil || reg == nil || len(names) == 0 {
		return nil
	}
	isGoProject := false
	if projectRoot != "" {
		if _, err := os.Stat(filepath.Join(projectRoot, "go.mod")); err == nil {
			isGoProject = true
		}
	}
	checks := make([]Check, 0, len(names))
	for _, name := range names {
		if _, ok := reg.Get(name); ok {
			checks = append(checks, Check{ID: name, Type: name, Required: true})
			continue
		}
		// A Go preset is required only when the project is a Go
		// project. In a non-Go project it stays visible in the report
		// as an optional not_applicable result instead of being
		// silently dropped. A preset disguised by an explicit
		// configuration declaration is always required.
		required := true
		if isPreset(name) && !declaredCommand(cfg, name) && !isGoProject {
			required = false
		}
		checks = append(checks, Check{
			ID: name, Type: "command", Required: required,
			Params: map[string]any{"name": name},
		})
	}
	return checks
}

// declaredCommand reports whether a command was explicitly declared in
// verification.commands (as opposed to generated as a Go preset).
func declaredCommand(cfg *config.Config, name string) bool {
	if cfg == nil {
		return false
	}
	for _, cmd := range cfg.Verification.Commands {
		if cmd.Name == name {
			return true
		}
	}
	return false
}

// isPreset reports whether a command name is one of the built-in Go
// presets, which only exist when the project has a go.mod.
func isPreset(name string) bool {
	switch name {
	case "go-build", "go-test", "go-vet":
		return true
	}
	return false
}
