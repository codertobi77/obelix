package agent

import (
	"errors"
	"fmt"
	"sort"
	"sync"
)

// Registry errors.
var (
	// ErrAgentNotFound is returned when no agent matches an identifier.
	ErrAgentNotFound = errors.New("agent not found")
	// ErrNoAgentConfigured is returned when no agent is available at all.
	ErrNoAgentConfigured = errors.New("no agent configured")
	// ErrUnknownProvider is returned when a spec names an unregistered
	// adapter factory.
	ErrUnknownProvider = errors.New("unknown agent provider")
)

// Factory builds one adapter from its specification.
type Factory func(Spec) (Agent, error)

// Registry holds agent specifications and the adapter factories that build
// them. The Generic factory is registered by NewRegistry; registering a
// provider is optional and never required for the generic adapter.
type Registry struct {
	mu        sync.RWMutex
	factories map[string]Factory
	specs     map[string]Spec
	order     []string
	defaultID string
}

// NewRegistry builds a registry with the Generic adapter registered. The
// "command" alias is accepted for the same adapter so a configuration can
// state its intent without introducing a second implementation.
func NewRegistry() *Registry {
	r := &Registry{
		factories: map[string]Factory{},
		specs:     map[string]Spec{},
	}
	generic := func(s Spec) (Agent, error) {
		g := NewGeneric(s.ID, s.Executable, s.Arguments, s.EffectiveTimeout())
		return g, nil
	}
	r.Register("generic", generic)
	r.Register("command", generic)
	return r
}

// Register adds or replaces an adapter factory.
func (r *Registry) Register(provider string, f Factory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.factories[provider] = f
}

// Add registers one specification. Duplicate IDs are refused so a
// configuration cannot silently shadow an agent.
func (r *Registry) Add(spec Spec) error {
	if err := spec.Validate(); err != nil {
		return err
	}
	if spec.Name == "" {
		spec.Name = spec.ID
	}
	if spec.Provider == "" {
		spec.Provider = "generic"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.specs[spec.ID]; exists {
		return fmt.Errorf("agent %q is configured twice", spec.ID)
	}
	if _, ok := r.factories[spec.Provider]; !ok {
		return fmt.Errorf("%w: %q (agent %q)", ErrUnknownProvider, spec.Provider, spec.ID)
	}
	r.specs[spec.ID] = spec
	r.order = append(r.order, spec.ID)
	sort.Strings(r.order)
	if spec.Default {
		if r.defaultID != "" && r.defaultID != spec.ID {
			return fmt.Errorf("agent %q: default agent already set to %q", spec.ID, r.defaultID)
		}
		r.defaultID = spec.ID
	}
	return nil
}

// SetDefault designates the fallback agent used when no department route
// matches.
func (r *Registry) SetDefault(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if id == "" {
		r.defaultID = ""
		return nil
	}
	if _, ok := r.specs[id]; !ok {
		return fmt.Errorf("%w: %q", ErrAgentNotFound, id)
	}
	r.defaultID = id
	return nil
}

// DefaultID returns the configured default agent identifier.
func (r *Registry) DefaultID() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.defaultID
}

// Spec returns one specification.
func (r *Registry) Spec(id string) (Spec, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	spec, ok := r.specs[id]
	if !ok {
		return Spec{}, fmt.Errorf("%w: %q", ErrAgentNotFound, id)
	}
	return spec, nil
}

// Resolve builds (or rebuilds) the adapter for an agent. An empty id
// selects the registry default. Build failures are returned, never hidden.
func (r *Registry) Resolve(id string) (Agent, Spec, error) {
	r.mu.RLock()
	if id == "" {
		id = r.defaultID
	}
	spec, ok := r.specs[id]
	factory := r.factories[spec.Provider]
	r.mu.RUnlock()
	if !ok {
		if id == "" {
			return nil, Spec{}, ErrNoAgentConfigured
		}
		return nil, Spec{}, fmt.Errorf("%w: %q", ErrAgentNotFound, id)
	}
	if factory == nil {
		return nil, Spec{}, fmt.Errorf("%w: %q (agent %q)", ErrUnknownProvider, spec.Provider, id)
	}
	built, err := factory(spec)
	if err != nil {
		return nil, spec, fmt.Errorf("build agent %q: %w", id, err)
	}
	return built, spec, nil
}

// ResolveWithCapabilities builds an agent and refuses a request that needs
// capabilities the adapter does not declare. A requirement is a set of
// capability names from CapabilityNames.
func (r *Registry) ResolveWithCapabilities(id string, required []string) (Agent, Spec, error) {
	ag, spec, err := r.Resolve(id)
	if err != nil {
		return nil, spec, err
	}
	caps := EffectiveCapabilities(ag.Capabilities(), spec.Capabilities)
	for _, want := range required {
		if !caps.Supports(want) {
			return nil, spec, fmt.Errorf("agent %q does not support required capability %q", spec.ID, want)
		}
	}
	return ag, spec, nil
}

// List returns every registered specification in deterministic ID order.
func (r *Registry) List() []Entry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Entry, 0, len(r.order))
	for _, id := range r.order {
		spec := r.specs[id]
		caps := Capabilities{}
		if ag, _, err := r.resolveLocked(id); err == nil {
			caps = EffectiveCapabilities(ag.Capabilities(), spec.Capabilities)
		} else {
			caps = declaredCapabilities(spec.Capabilities)
		}
		out = append(out, Entry{
			ID:                spec.ID,
			Name:              spec.Name,
			Provider:          spec.Provider,
			Executable:        spec.Executable,
			Arguments:         append([]string(nil), spec.Arguments...),
			Timeout:           spec.EffectiveTimeout().String(),
			Departments:       append([]string(nil), spec.Departments...),
			Default:           spec.Default || r.defaultID == spec.ID,
			DepartmentDefault: spec.DepartmentDefault,
			FallbackID:        spec.FallbackID,
			Env:               append([]string(nil), spec.Env...),
			Adapter:           cloneMap(spec.Adapter),
			Capabilities:      caps,
		})
	}
	return out
}

func (r *Registry) resolveLocked(id string) (Agent, Spec, error) {
	spec, ok := r.specs[id]
	if !ok {
		return nil, Spec{}, fmt.Errorf("%w: %q", ErrAgentNotFound, id)
	}
	factory := r.factories[spec.Provider]
	if factory == nil {
		return nil, spec, fmt.Errorf("%w: %q", ErrUnknownProvider, spec.Provider)
	}
	ag, err := factory(spec)
	return ag, spec, err
}

// Specs returns a copy of every registered specification in ID order.
func (r *Registry) Specs() []Spec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Spec, 0, len(r.order))
	for _, id := range r.order {
		out = append(out, r.specs[id])
	}
	return out
}

// Validate checks the cross-specification invariants that cannot be
// verified while adding one agent: fallback targets, fallback cycles and a
// usable default. It is meant to run once after loading the configuration.
func (r *Registry) Validate() error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.specs) == 0 {
		return ErrNoAgentConfigured
	}
	if r.defaultID != "" {
		if _, ok := r.specs[r.defaultID]; !ok {
			return fmt.Errorf("%w: default agent %q", ErrAgentNotFound, r.defaultID)
		}
	}
	enabled := 0
	departmentDefaults := map[string]string{}
	for _, id := range r.order {
		spec := r.specs[id]
		if !spec.Disabled {
			enabled++
		}
		if spec.DepartmentDefault {
			for _, dept := range spec.Departments {
				if other, exists := departmentDefaults[dept]; exists {
					return fmt.Errorf("department %q has several default agents: %q and %q", dept, other, spec.ID)
				}
				departmentDefaults[dept] = spec.ID
			}
		}
		if spec.FallbackID == "" {
			continue
		}
		fallback, ok := r.specs[spec.FallbackID]
		if !ok {
			return fmt.Errorf("agent %q: fallback %q is not configured", id, spec.FallbackID)
		}
		if fallback.Disabled {
			return fmt.Errorf("agent %q: fallback %q is disabled", id, spec.FallbackID)
		}
		if err := r.checkFallbackCycleLocked(id); err != nil {
			return err
		}
	}
	if enabled == 0 {
		return fmt.Errorf("%w: every agent is disabled", ErrNoAgentConfigured)
	}
	return nil
}

func (r *Registry) checkFallbackCycleLocked(id string) error {
	seen := map[string]bool{}
	for cur := id; cur != ""; {
		if seen[cur] {
			return fmt.Errorf("agent fallback cycle involving %q", cur)
		}
		seen[cur] = true
		spec, ok := r.specs[cur]
		if !ok {
			return nil
		}
		cur = spec.FallbackID
	}
	return nil
}

// declaredCapabilities projects an optional declaration for listings when
// the adapter cannot be built. It never claims more than the declaration.
func declaredCapabilities(declared *Capabilities) Capabilities {
	if declared == nil {
		return Capabilities{}
	}
	return *declared
}

func cloneMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
