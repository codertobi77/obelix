package agent

import (
	"errors"
	"strings"
	"testing"
)

func testRegistry(t *testing.T, specs ...Spec) *Registry {
	t.Helper()
	reg := NewRegistry()
	for _, spec := range specs {
		if err := reg.Add(spec); err != nil {
			t.Fatalf("Add %q: %v", spec.ID, err)
		}
	}
	return reg
}

func TestRouterUsesGlobalDefault(t *testing.T) {
	fallback := genericSpec("fallback")
	fallback.Default = true
	router := NewRouter(testRegistry(t, fallback))
	route, err := router.Route(RouteRequest{Step: "discovery"})
	if err != nil {
		t.Fatalf("Route: %v", err)
	}
	if route.AgentID != "fallback" || route.Reason != "default" {
		t.Fatalf("route = %+v", route)
	}
}

func TestRouterRoutesByDepartment(t *testing.T) {
	global := genericSpec("global")
	global.Default = true
	engineering := genericSpec("engineer")
	engineering.Departments = []string{"engineering"}
	router := NewRouter(testRegistry(t, global, engineering))
	route, err := router.Route(RouteRequest{Step: "development", Department: "engineering"})
	if err != nil {
		t.Fatalf("Route: %v", err)
	}
	if route.AgentID != "engineer" || route.Reason != "department" {
		t.Fatalf("route = %+v", route)
	}
	// A department without a dedicated agent falls back to the global
	// default, and the reason records that it is a fallback.
	route, err = router.Route(RouteRequest{Step: "design", Department: "design"})
	if err != nil {
		t.Fatalf("Route design: %v", err)
	}
	if route.AgentID != "global" || route.Reason != "default-fallback" {
		t.Fatalf("route = %+v", route)
	}
}

func TestRouterRefusesAmbiguousDepartment(t *testing.T) {
	a := genericSpec("alpha")
	a.Departments = []string{"quality"}
	b := genericSpec("beta")
	b.Departments = []string{"quality"}
	router := NewRouter(testRegistry(t, a, b))
	_, err := router.Route(RouteRequest{Step: "qa", Department: "quality"})
	if !errors.Is(err, ErrAmbiguousRoute) {
		t.Fatalf("error = %v, want ErrAmbiguousRoute", err)
	}
	if !strings.Contains(err.Error(), "alpha, beta") {
		t.Fatalf("error must name candidates: %v", err)
	}
}

func TestRouterUsesDepartmentDefault(t *testing.T) {
	a := genericSpec("alpha")
	a.Departments = []string{"quality"}
	b := genericSpec("beta")
	b.Departments = []string{"quality"}
	b.DepartmentDefault = true
	router := NewRouter(testRegistry(t, a, b))
	route, err := router.Route(RouteRequest{Step: "qa", Department: "quality"})
	if err != nil {
		t.Fatalf("Route: %v", err)
	}
	if route.AgentID != "beta" || route.Reason != "department-default" {
		t.Fatalf("route = %+v", route)
	}
}

func TestRouterExplicitAndDisabled(t *testing.T) {
	a := genericSpec("alpha")
	a.Departments = []string{"engineering"}
	b := genericSpec("beta")
	b.Disabled = true
	router := NewRouter(testRegistry(t, a, b))
	route, err := router.Route(RouteRequest{Step: "development", Department: "engineering", AgentID: "alpha"})
	if err != nil {
		t.Fatalf("explicit: %v", err)
	}
	if route.AgentID != "alpha" || route.Reason != "explicit" {
		t.Fatalf("route = %+v", route)
	}
	if _, err := router.Route(RouteRequest{Step: "development", Department: "quality", AgentID: "alpha"}); err == nil {
		t.Fatal("explicit agent outside the department must be refused")
	}
	if _, err := router.Route(RouteRequest{Step: "development", AgentID: "beta"}); err == nil {
		t.Fatal("disabled agent must be refused")
	}
	if _, err := router.Route(RouteRequest{Step: "development", AgentID: "ghost"}); !errors.Is(err, ErrAgentNotFound) {
		t.Fatalf("unknown agent error = %v", err)
	}
}

func TestRouterRequiresCapabilities(t *testing.T) {
	reg := NewRegistry()
	reg.Register("stub", func(spec Spec) (Agent, error) {
		return &stubAgent{name: spec.ID, caps: Capabilities{Communication: "oneshot-stdio"}}, nil
	})
	spec := genericSpec("alpha")
	spec.Provider = "stub"
	spec.Default = true
	if err := reg.Add(spec); err != nil {
		t.Fatal(err)
	}
	router := NewRouter(reg)
	if _, err := router.Route(RouteRequest{Step: "qa", Required: []string{CapabilityStreaming}}); err == nil {
		t.Fatal("missing capability must be refused")
	}
}

func TestRouterPlanIsFrozenAndUnambiguous(t *testing.T) {
	global := genericSpec("global")
	global.Default = true
	engineering := genericSpec("engineer")
	engineering.Departments = []string{"engineering"}
	engineering.FallbackID = "global"
	router := NewRouter(testRegistry(t, global, engineering))
	plan, err := router.Plan([]RouteRequest{
		{Step: "discovery", Department: "executive"},
		{Step: "development", Department: "engineering"},
	})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if got := plan.Steps(); len(got) != 2 || got[0] != "discovery" || got[1] != "development" {
		t.Fatalf("steps = %v", got)
	}
	route, ok := plan.For("development")
	if !ok || route.AgentID != "engineer" || route.FallbackID != "global" {
		t.Fatalf("route = %+v ok=%v", route, ok)
	}
	if err := router.ValidatePlan(plan); err != nil {
		t.Fatalf("ValidatePlan: %v", err)
	}
	if _, err := router.Plan([]RouteRequest{{Step: "qa"}, {Step: "qa"}}); err == nil {
		t.Fatal("duplicate step must be refused")
	}
}

func TestRouterPlanRejectsDisabledAgentAfterChange(t *testing.T) {
	spec := genericSpec("alpha")
	spec.Default = true
	reg := testRegistry(t, spec)
	router := NewRouter(reg)
	plan, err := router.Plan([]RouteRequest{{Step: "discovery"}})
	if err != nil {
		t.Fatal(err)
	}
	updated := spec
	updated.Disabled = true
	reg2 := NewRegistry()
	if err := reg2.Add(updated); err != nil {
		t.Fatal(err)
	}
	if err := NewRouter(reg2).ValidatePlan(plan); err == nil {
		t.Fatal("a plan targeting a disabled agent must be refused on resume")
	}
}

func TestRouterPlanDetectsFallbackChange(t *testing.T) {
	primary := genericSpec("alpha")
	primary.Default = true
	primary.FallbackID = "beta"
	beta := genericSpec("beta")
	gamma := genericSpec("gamma")
	reg := testRegistry(t, primary, beta, gamma)
	router := NewRouter(reg)
	plan, err := router.Plan([]RouteRequest{{Step: "discovery"}})
	if err != nil {
		t.Fatal(err)
	}
	changed := primary
	changed.FallbackID = "gamma"
	reg2 := testRegistry(t, changed, beta, gamma)
	if err := NewRouter(reg2).ValidatePlan(plan); err == nil || !strings.Contains(err.Error(), "fallback changed") {
		t.Fatalf("a changed fallback must be refused, got %v", err)
	}
}

func TestRouterPlanDetectsExecutableChange(t *testing.T) {
	spec := genericSpec("alpha")
	spec.Default = true
	reg := testRegistry(t, spec)
	router := NewRouter(reg)
	plan, err := router.Plan([]RouteRequest{{Step: "discovery"}})
	if err != nil {
		t.Fatal(err)
	}
	changed := spec
	changed.Executable = "some-other-binary"
	reg2 := testRegistry(t, changed)
	if err := NewRouter(reg2).ValidatePlan(plan); err == nil || !strings.Contains(err.Error(), "executable changed") {
		t.Fatalf("a changed executable must be refused, got %v", err)
	}
}
