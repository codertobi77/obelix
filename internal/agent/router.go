package agent

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Routing errors. An ambiguous or absent route is always an explicit
// error: ΦBelix never silently substitutes one agent for another.
var (
	// ErrNoRoute reports that no enabled agent serves a request.
	ErrNoRoute = errors.New("no agent route")
	// ErrAmbiguousRoute reports that several agents serve a department
	// and the configuration does not designate one as the department
	// default.
	ErrAmbiguousRoute = errors.New("ambiguous agent route")
)

// RouteRequest describes one execution to place. Step is the workflow
// state (or an arbitrary label for standalone runs), Department is the
// logical department and AgentID is an explicit override.
type RouteRequest struct {
	Step       string   `json:"step"`
	Department string   `json:"department,omitempty"`
	AgentID    string   `json:"agent_id,omitempty"`
	Required   []string `json:"required,omitempty"`
}

// Route is the deterministic decision for one request, including the
// declared fallback. It is persisted in the run's frozen agent plan.
type Route struct {
	Step               string   `json:"step"`
	Department         string   `json:"department,omitempty"`
	AgentID            string   `json:"agent_id"`
	Provider           string   `json:"provider,omitempty"`
	Executable         string   `json:"executable,omitempty"`
	FallbackID         string   `json:"fallback_id,omitempty"`
	FallbackProvider   string   `json:"fallback_provider,omitempty"`
	FallbackExecutable string   `json:"fallback_executable,omitempty"`
	Required           []string `json:"required,omitempty"`
	Reason             string   `json:"reason"`
	Capabilities       []string `json:"capabilities,omitempty"`
}

// Plan is the frozen routing decision of a run. It is computed once at run
// start and reused by every attempt, including after a resume.
type Plan struct {
	CreatedAt time.Time `json:"created_at"`
	Routes    []Route   `json:"routes"`
}

// For returns the route of a step.
func (p Plan) For(step string) (Route, bool) {
	for _, r := range p.Routes {
		if r.Step == step {
			return r, true
		}
	}
	return Route{}, false
}

// Steps returns the routed step names in plan order.
func (p Plan) Steps() []string {
	out := make([]string, 0, len(p.Routes))
	for _, r := range p.Routes {
		out = append(out, r.Step)
	}
	return out
}

// Router resolves route requests against one registry.
type Router struct {
	registry *Registry
}

// NewRouter builds a router over a registry.
func NewRouter(registry *Registry) *Router {
	return &Router{registry: registry}
}

// Route resolves one request. The decision is deterministic: an explicit
// agent wins, then the unique enabled agent serving the department, then
// the department default, then the global default. Several candidates
// without a designated default are an error.
func (r *Router) Route(req RouteRequest) (Route, error) {
	if r == nil || r.registry == nil {
		return Route{}, ErrNoAgentConfigured
	}
	if strings.TrimSpace(req.Step) == "" {
		return Route{}, errors.New("route: step must not be empty")
	}
	if req.AgentID != "" {
		return r.explicit(req)
	}
	if req.Department != "" {
		candidates := make([]Spec, 0, 2)
		for _, spec := range r.registry.Specs() {
			if spec.Disabled {
				continue
			}
			if containsString(spec.Departments, req.Department) {
				candidates = append(candidates, spec)
			}
		}
		switch len(candidates) {
		case 1:
			return r.build(req, candidates[0], "department")
		case 0:
			// fall through to the global default
		default:
			var defaulted []Spec
			for _, spec := range candidates {
				if spec.DepartmentDefault {
					defaulted = append(defaulted, spec)
				}
			}
			if len(defaulted) == 1 {
				return r.build(req, defaulted[0], "department-default")
			}
			ids := make([]string, 0, len(candidates))
			for _, spec := range candidates {
				ids = append(ids, spec.ID)
			}
			sort.Strings(ids)
			return Route{}, fmt.Errorf("%w: department %q is served by %s; designate a default agent",
				ErrAmbiguousRoute, req.Department, strings.Join(ids, ", "))
		}
	}
	defaultID := r.registry.DefaultID()
	if defaultID == "" {
		return Route{}, fmt.Errorf("%w: step %q (department %q) has no configured agent",
			ErrNoRoute, req.Step, req.Department)
	}
	spec, err := r.registry.Spec(defaultID)
	if err != nil {
		return Route{}, err
	}
	if spec.Disabled {
		return Route{}, fmt.Errorf("%w: default agent %q is disabled", ErrNoRoute, defaultID)
	}
	reason := "default"
	if req.Department != "" {
		reason = "default-fallback"
	}
	return r.build(req, spec, reason)
}

// Plan resolves a sequence of requests into a frozen plan. A step cannot
// be routed twice, so the plan is unambiguous when read back.
func (r *Router) Plan(requests []RouteRequest) (Plan, error) {
	plan := Plan{CreatedAt: time.Now().UTC()}
	seen := map[string]bool{}
	for _, req := range requests {
		if seen[req.Step] {
			return Plan{}, fmt.Errorf("route plan: step %q appears twice", req.Step)
		}
		seen[req.Step] = true
		route, err := r.Route(req)
		if err != nil {
			return Plan{}, err
		}
		plan.Routes = append(plan.Routes, route)
	}
	if err := r.ValidatePlan(plan); err != nil {
		return Plan{}, err
	}
	return plan, nil
}

// ValidatePlan checks that every route still targets a configured,
// enabled agent and that declared fallbacks exist. It is used when a plan
// is reloaded from storage on resume.
func (r *Router) ValidatePlan(plan Plan) error {
	if len(plan.Routes) == 0 {
		return errors.New("route plan is empty")
	}
	seen := map[string]bool{}
	for _, route := range plan.Routes {
		if route.Step == "" {
			return errors.New("route plan contains a route without a step")
		}
		if seen[route.Step] {
			return fmt.Errorf("route plan: step %q appears twice", route.Step)
		}
		seen[route.Step] = true
		spec, err := r.registry.Spec(route.AgentID)
		if err != nil {
			return fmt.Errorf("route plan: %w", err)
		}
		if spec.Disabled {
			return fmt.Errorf("route plan: agent %q is disabled", route.AgentID)
		}
		if route.FallbackID != "" {
			fallback, err := r.registry.Spec(route.FallbackID)
			if err != nil {
				return fmt.Errorf("route plan: fallback: %w", err)
			}
			if fallback.Disabled {
				return fmt.Errorf("route plan: fallback agent %q is disabled", route.FallbackID)
			}
			if route.FallbackProvider != "" && fallback.Provider != route.FallbackProvider {
				return fmt.Errorf("route plan: fallback agent %q provider changed (%q -> %q)", route.FallbackID, route.FallbackProvider, fallback.Provider)
			}
			if route.FallbackExecutable != "" && fallback.Executable != route.FallbackExecutable {
				return fmt.Errorf("route plan: fallback agent %q executable changed (%q -> %q)", route.FallbackID, route.FallbackExecutable, fallback.Executable)
			}
		}
		// Plans written before provider/executable pinning have empty
		// fields; only pinned plans get the strict identity check.
		if route.Provider != "" {
			if spec.Provider != route.Provider {
				return fmt.Errorf("route plan: agent %q provider changed (%q -> %q)", route.AgentID, route.Provider, spec.Provider)
			}
			if route.Executable != "" && spec.Executable != route.Executable {
				return fmt.Errorf("route plan: agent %q executable changed (%q -> %q)", route.AgentID, route.Executable, spec.Executable)
			}
			if spec.FallbackID != route.FallbackID {
				return fmt.Errorf("route plan: agent %q fallback changed (%q -> %q)", route.AgentID, route.FallbackID, spec.FallbackID)
			}
			adapter, _, err := r.registry.ResolveWithCapabilities(route.AgentID, route.Required)
			if err != nil {
				return fmt.Errorf("route plan: %w", err)
			}
			caps := EffectiveCapabilities(adapter.Capabilities(), spec.Capabilities).Names()
			if !equalStrings(caps, route.Capabilities) {
				return fmt.Errorf("route plan: agent %q capabilities changed (%v -> %v)", route.AgentID, route.Capabilities, caps)
			}
		}
	}
	return nil
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	as := append([]string(nil), a...)
	bs := append([]string(nil), b...)
	sort.Strings(as)
	sort.Strings(bs)
	for i := range as {
		if as[i] != bs[i] {
			return false
		}
	}
	return true
}

func (r *Router) explicit(req RouteRequest) (Route, error) {
	spec, err := r.registry.Spec(req.AgentID)
	if err != nil {
		return Route{}, err
	}
	if spec.Disabled {
		return Route{}, fmt.Errorf("%w: explicitly requested agent %q is disabled", ErrNoRoute, req.AgentID)
	}
	if req.Department != "" && len(spec.Departments) > 0 && !containsString(spec.Departments, req.Department) {
		return Route{}, fmt.Errorf("%w: agent %q does not serve department %q",
			ErrNoRoute, req.AgentID, req.Department)
	}
	return r.build(req, spec, "explicit")
}

func (r *Router) build(req RouteRequest, spec Spec, reason string) (Route, error) {
	adapter, _, err := r.registry.ResolveWithCapabilities(spec.ID, req.Required)
	if err != nil {
		return Route{}, err
	}
	caps := EffectiveCapabilities(adapter.Capabilities(), spec.Capabilities)
	route := Route{
		Step:         req.Step,
		Department:   req.Department,
		AgentID:      spec.ID,
		Provider:     spec.Provider,
		Executable:   spec.Executable,
		FallbackID:   spec.FallbackID,
		Required:     append([]string(nil), req.Required...),
		Reason:       reason,
		Capabilities: caps.Names(),
	}
	if spec.FallbackID != "" {
		if fb, err := r.registry.Spec(spec.FallbackID); err == nil {
			route.FallbackProvider = fb.Provider
			route.FallbackExecutable = fb.Executable
		}
	}
	return route, nil
}

func containsString(list []string, want string) bool {
	for _, got := range list {
		if got == want {
			return true
		}
	}
	return false
}
