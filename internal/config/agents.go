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
func (c *Config) EffectiveAgents() []AgentSpec {
	out := make([]AgentSpec, 0, len(c.Agent.Agents)+1)
	hasDefaultID := false
	for _, spec := range c.Agent.Agents {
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
