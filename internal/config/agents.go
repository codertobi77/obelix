package config

import (
	"fmt"
	"strings"

	"github.com/obelix-agency/obelix/internal/department"
)

// EffectiveAgents returns the configured agents in declaration order,
// including the implicit legacy agent named "default". Routes are applied
// to the target agent's departments, and a zero per-agent timeout inherits
// the global agent timeout.
//
// Provenance: when Load established a global snapshot and the global
// layer did not trust project agents, only the globally approved
// definitions survive — project modifications of an approved agent are
// reverted to the global definition and project-only agents are dropped
// (see BlockedProjectAgents). The legacy scalar fields were already
// restored to their global values by Load.
func (c *Config) EffectiveAgents() []AgentSpec {
	specs := c.Agent.Agents
	if c.agentProvenanceLoaded && !c.Agent.TrustProjectAgents {
		// The approved registry is exactly the global snapshot: YAML
		// layer decoding may replace or append entries, so filtering
		// the merged list could lose approved agents or keep project
		// modifications. The snapshot cannot be widened by the project.
		specs = cloneAgentSpecs(c.globalAgentSpecs)
	}
	out := make([]AgentSpec, 0, len(specs)+1)
	hasDefaultID := false
	for _, spec := range specs {
		if spec.ID == "default" {
			hasDefaultID = true
		}
		out = append(out, spec)
	}
	if c.Agent.Executable != "" && !hasDefaultID {
		legacy := AgentSpec{
			ID:         "default",
			Name:       c.Agent.Provider,
			Provider:   c.Agent.Provider,
			Executable: c.Agent.Executable,
			Arguments:  append([]string(nil), c.Agent.Arguments...),
			Timeout:    c.Agent.Timeout,
		}
		out = append([]AgentSpec{legacy}, out...)
	}
	for i := range out {
		if out[i].Provider == "" {
			out[i].Provider = "generic"
		}
		if out[i].Name == "" {
			out[i].Name = out[i].ID
		}
		if out[i].Timeout == 0 {
			out[i].Timeout = c.Agent.Timeout
		}
	}
	if len(c.Agent.Routes) > 0 {
		for dept, agentID := range c.Agent.Routes {
			for i := range out {
				if out[i].ID != agentID || containsString(out[i].Departments, dept) {
					continue
				}
				out[i].Departments = append(out[i].Departments, dept)
			}
		}
	}
	return out
}

// cloneAgentSpecs deep-copies a registry snapshot for provenance.
func cloneAgentSpecs(in []AgentSpec) []AgentSpec {
	if in == nil {
		return nil
	}
	out := make([]AgentSpec, len(in))
	for i, spec := range in {
		out[i] = spec
		out[i].Arguments = append([]string(nil), spec.Arguments...)
		out[i].Departments = append([]string(nil), spec.Departments...)
		out[i].Env = append([]string(nil), spec.Env...)
	}
	return out
}

// approvedAgentIDs returns the agent IDs the global layer approved: its
// registry entries plus the implicit legacy agent when a legacy
// executable is configured.
func approvedAgentIDs(specs []AgentSpec, legacyExecutable string) map[string]bool {
	approved := map[string]bool{}
	hasDefault := false
	for _, spec := range specs {
		approved[spec.ID] = true
		if spec.ID == "default" {
			hasDefault = true
		}
	}
	if legacyExecutable != "" && !hasDefault {
		approved["default"] = true
	}
	return approved
}

// projectBlockedAgentIDs lists registry IDs introduced by the project
// layer that the global layer did not approve.
func (c *Config) projectBlockedAgentIDs() []string {
	seen := map[string]bool{}
	var out []string
	for _, spec := range c.Agent.Agents {
		if c.trustedAgentIDs[spec.ID] || seen[spec.ID] {
			continue
		}
		seen[spec.ID] = true
		out = append(out, spec.ID)
	}
	return out
}

// BlockedProjectAgents returns the project-defined agent IDs dropped
// because the global configuration does not trust project agents.
func (c *Config) BlockedProjectAgents() []string {
	if c == nil {
		return nil
	}
	return append([]string(nil), c.blockedProjectAgents...)
}

// BlockedProjectCommands returns the project-defined verification
// command names blocked because the global configuration does not
// trust project commands.
func (c *Config) BlockedProjectCommands() []string {
	if c == nil {
		return nil
	}
	return append([]string(nil), c.blockedProjectCommands...)
}

// BlockedProjectVerificationOverrides lists trusted verification fields
// the project layer tried to change (for example verification.auto or
// verification.enabled). Their effective values always come from the
// global user layer; this list makes the refusal observable instead of
// silently discarding the project's attempt.
func (c *Config) BlockedProjectVerificationOverrides() []string {
	if c == nil {
		return nil
	}
	return append([]string(nil), c.blockedProjectVerificationOverrides...)
}

// projectBlockedCommandNames lists declared commands whose origin is
// the project layer.
func (c *Config) projectBlockedCommandNames() []string {
	var out []string
	for _, cmd := range c.Verification.Commands {
		if c.VerificationCommandOrigin(cmd.Name) == "project" {
			out = append(out, cmd.Name)
		}
	}
	return out
}

// ProjectCommandBlocked reports whether a named command exists in the
// merged configuration but comes from the project layer while the
// global trust is off, so it must be refused before execution.
func (c *Config) ProjectCommandBlocked(name string) bool {
	if c == nil || c.Verification.TrustProjectCommands {
		return false
	}
	if c.VerificationCommandOrigin(name) != "project" {
		return false
	}
	for _, cmd := range c.Verification.Commands {
		if cmd.Name == name {
			return true
		}
	}
	return false
}

// DefaultAgentID returns the configured global fallback agent. It is
// empty when the configuration is ambiguous; Validate reports that case.
func (c *Config) DefaultAgentID() string {
	if c.Agent.Default != "" {
		return c.Agent.Default
	}
	agents := c.EffectiveAgents()
	var found string
	for _, spec := range agents {
		if spec.Default {
			if found != "" {
				return ""
			}
			found = spec.ID
		}
	}
	if found != "" {
		return found
	}
	if len(agents) == 1 {
		return agents[0].ID
	}
	return ""
}

// validateAgentConfig checks the multi-agent registry invariants. The
// adapter-level validation (reserved environment names, known
// capabilities) runs when the registry is built.
func (c *Config) validateAgentConfig(errs *[]string) {
	if len(c.Agent.Agents) == 0 {
		return
	}
	agents := c.EffectiveAgents()
	ids := map[string]AgentSpec{}
	for _, spec := range agents {
		if !validAgentID(spec.ID) {
			*errs = append(*errs, fmt.Sprintf("agent.agents: id %q must match [a-z][a-z0-9-]{1,62}", spec.ID))
		}
		if _, exists := ids[spec.ID]; exists {
			*errs = append(*errs, fmt.Sprintf("agent.agents: id %q is configured twice", spec.ID))
		}
		ids[spec.ID] = spec
		if strings.TrimSpace(spec.Provider) == "" {
			*errs = append(*errs, fmt.Sprintf("agent.agents[%s].provider must not be empty", spec.ID))
		}
		if strings.TrimSpace(spec.Executable) == "" {
			*errs = append(*errs, fmt.Sprintf("agent.agents[%s].executable must not be empty", spec.ID))
		}
		if spec.Timeout < 0 {
			*errs = append(*errs, fmt.Sprintf("agent.agents[%s].timeout must not be negative", spec.ID))
		}
		for _, name := range spec.Env {
			if !validConfigEnvName(name) {
				*errs = append(*errs, fmt.Sprintf("agent.agents[%s].env: %q is not a valid environment variable name", spec.ID, name))
			}
		}
		for _, dept := range spec.Departments {
			if _, ok := department.Get(dept); !ok {
				*errs = append(*errs, fmt.Sprintf("agent.agents[%s].departments: unknown department %q", spec.ID, dept))
			}
		}
		if spec.Fallback != "" {
			if spec.Fallback == spec.ID {
				*errs = append(*errs, fmt.Sprintf("agent.agents[%s].fallback must reference another agent", spec.ID))
			} else if !containsAgentID(agents, spec.Fallback) {
				*errs = append(*errs, fmt.Sprintf("agent.agents[%s].fallback references unknown agent %q", spec.ID, spec.Fallback))
			}
		}
	}
	defaults := 0
	for _, spec := range agents {
		if spec.Default {
			defaults++
		}
	}
	if defaults > 1 {
		*errs = append(*errs, "agent.agents: only one agent may set default: true")
	}
	if c.Agent.Default != "" {
		if !containsAgentID(agents, c.Agent.Default) {
			*errs = append(*errs, fmt.Sprintf("agent.default references unknown agent %q", c.Agent.Default))
		}
	}
	if len(agents) > 1 && c.DefaultAgentID() == "" {
		*errs = append(*errs, "agent.default must designate the global fallback agent when several agents are configured")
	}
	for dept, agentID := range c.Agent.Routes {
		if _, ok := department.Get(dept); !ok {
			*errs = append(*errs, fmt.Sprintf("agent.routes: unknown department %q", dept))
		}
		if !containsAgentID(agents, agentID) {
			*errs = append(*errs, fmt.Sprintf("agent.routes[%s] references unknown agent %q", dept, agentID))
		}
	}
	departmentDefaults := map[string]string{}
	for _, spec := range agents {
		if spec.Disabled || !spec.DepartmentDefault {
			continue
		}
		for _, dept := range spec.Departments {
			if other, exists := departmentDefaults[dept]; exists {
				*errs = append(*errs, fmt.Sprintf("agent department %q has several default agents: %q and %q", dept, other, spec.ID))
				continue
			}
			departmentDefaults[dept] = spec.ID
		}
	}
	served := map[string][]string{}
	for _, spec := range agents {
		if spec.Disabled {
			continue
		}
		for _, dept := range spec.Departments {
			served[dept] = append(served[dept], spec.ID)
		}
	}
	for dept, serving := range served {
		if len(serving) > 1 && departmentDefaults[dept] == "" {
			*errs = append(*errs, fmt.Sprintf("agent department %q is served by %s; designate one with department_default: true",
				dept, strings.Join(serving, ", ")))
		}
	}
}

func containsAgentID(agents []AgentSpec, id string) bool {
	for _, spec := range agents {
		if spec.ID == id {
			return true
		}
	}
	return false
}

func validAgentID(id string) bool {
	if len(id) < 2 || len(id) > 63 {
		return false
	}
	for i, c := range id {
		switch {
		case c >= 'a' && c <= 'z':
		case c >= '0' && c <= '9' && i > 0:
		case c == '-' && i > 0:
		default:
			return false
		}
	}
	return true
}

func validConfigEnvName(name string) bool {
	if name == "" || strings.ContainsAny(name, "=\n\r") {
		return false
	}
	for _, c := range name {
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '_':
		default:
			return false
		}
	}
	return true
}

func containsString(list []string, want string) bool {
	for _, got := range list {
		if got == want {
			return true
		}
	}
	return false
}
