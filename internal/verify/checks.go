package verify

import (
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
	if cfg == nil || reg == nil || !cfg.Verification.Enabled {
		return nil
	}
	names := cfg.Verification.Auto[step]
	if len(names) == 0 {
		return nil
	}
	checks := make([]Check, 0, len(names))
	for _, name := range names {
		if _, ok := reg.Get(name); ok {
			checks = append(checks, Check{ID: name, Type: name, Required: true})
			continue
		}
		// A preset command only exists when its toolchain does: a
		// JavaScript project must not be blocked by the Go presets. A
		// declared command is always in the effective set, so a typo is
		// caught by configuration validation instead.
		if _, ok := cfg.VerificationCommand(projectRoot, name); !ok {
			continue
		}
		checks = append(checks, Check{
			ID: name, Type: "command", Required: true,
			Params: map[string]any{"name": name},
		})
	}
	return checks
}
