package app

import (
	"errors"
	"fmt"
	"time"

	"github.com/obelix-agency/obelix/internal/agent"
	"github.com/obelix-agency/obelix/internal/agentruntime"
)

// AgentRegistry builds (once) the multi-agent registry from configuration.
// The legacy top-level agent block remains valid and becomes an implicit
// agent named "default".
func (a *App) AgentRegistry() (*agent.Registry, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.agentsLoaded {
		return a.agents, a.agentsErr
	}
	a.agentsLoaded = true
	a.agents, a.agentsErr = a.buildAgentRegistry()
	return a.agents, a.agentsErr
}

func (a *App) buildAgentRegistry() (*agent.Registry, error) {
	if a.cfg == nil {
		return nil, errors.New("configuration is not loaded")
	}
	registry := agent.NewRegistry()
	factory := func(spec agent.Spec) (agent.Agent, error) {
		name := spec.Name
		if name == "" {
			name = spec.ID
		}
		generic := agent.NewGeneric(name, spec.Executable, spec.Arguments, spec.EffectiveTimeout())
		generic.SetLogger(a.Log)
		return generic, nil
	}
	registry.Register("generic", factory)
	registry.Register("command", factory)
	for _, configured := range a.cfg.EffectiveAgents() {
		spec := agent.Spec{
			ID:                configured.ID,
			Name:              configured.Name,
			Provider:          configured.Provider,
			Executable:        configured.Executable,
			Arguments:         append([]string(nil), configured.Arguments...),
			Timeout:           time.Duration(configured.Timeout) * time.Second,
			Departments:       append([]string(nil), configured.Departments...),
			Default:           configured.Default,
			DepartmentDefault: configured.DepartmentDefault,
			FallbackID:        configured.Fallback,
			Env:               append([]string(nil), configured.Env...),
			Disabled:          configured.Disabled,
		}
		if err := registry.Add(spec); err != nil {
			return nil, fmt.Errorf("agent configuration: %w", err)
		}
	}
	if len(registry.Specs()) == 0 {
		return registry, nil
	}
	if err := registry.Validate(); err != nil {
		return nil, fmt.Errorf("agent configuration: %w", err)
	}
	if id := a.cfg.DefaultAgentID(); id != "" {
		if err := registry.SetDefault(id); err != nil {
			return nil, fmt.Errorf("agent configuration: %w", err)
		}
	}
	return registry, nil
}

// AgentRouter returns the deterministic route resolver over the registry.
func (a *App) AgentRouter() (*agent.Router, error) {
	registry, err := a.AgentRegistry()
	if err != nil {
		return nil, err
	}
	return agent.NewRouter(registry), nil
}

// AgentRuntime returns the workflow-independent execution runtime.
func (a *App) AgentRuntime() (*agentruntime.Runner, error) {
	registry, err := a.AgentRegistry()
	if err != nil {
		return nil, err
	}
	router, err := a.AgentRouter()
	if err != nil {
		return nil, err
	}
	return agentruntime.New(registry, router), nil
}

// DefaultAgent resolves the global fallback agent. It reports
// ErrNoAgentConfigured when the configuration declares no agent at all.
func (a *App) DefaultAgent() (agent.Agent, agent.Spec, error) {
	registry, err := a.AgentRegistry()
	if err != nil {
		return nil, agent.Spec{}, err
	}
	ag, spec, err := registry.Resolve("")
	if err != nil {
		return nil, spec, err
	}
	return ag, spec, nil
}

// AgentPlan freezes the agent routing decision for a workflow definition.
// Only routing metadata is stored: no secret and no executable output.
func (a *App) AgentPlan(requests []agent.RouteRequest) (agent.Plan, error) {
	router, err := a.AgentRouter()
	if err != nil {
		return agent.Plan{}, err
	}
	return router.Plan(requests)
}
