package app

import (
	"errors"
	"testing"

	"github.com/obelix-agency/obelix/internal/agent"
	"github.com/obelix-agency/obelix/internal/config"
)

func testApp(cfg *config.Config) *App {
	a := New("/tmp/home", "/tmp/cwd")
	a.cfg = cfg
	a.loaded = true
	return a
}

func TestAgentRegistryLegacyConfig(t *testing.T) {
	cfg := config.Default()
	cfg.Agent.Executable = "/bin/true"
	a := testApp(cfg)

	registry, err := a.AgentRegistry()
	if err != nil {
		t.Fatalf("AgentRegistry: %v", err)
	}
	if got := registry.DefaultID(); got != "default" {
		t.Errorf("default agent = %q, want default", got)
	}
	ag, spec, err := a.DefaultAgent()
	if err != nil {
		t.Fatalf("DefaultAgent: %v", err)
	}
	if ag == nil || spec.ID != "default" || spec.Provider != "generic" {
		t.Errorf("unexpected default agent: spec=%+v", spec)
	}

	router, err := a.AgentRouter()
	if err != nil {
		t.Fatalf("AgentRouter: %v", err)
	}
	route, err := router.Route(agent.RouteRequest{Step: "discovery", Department: "executive"})
	if err != nil {
		t.Fatalf("Route: %v", err)
	}
	if route.AgentID != "default" || route.Reason != "default-fallback" {
		t.Errorf("legacy route = %+v", route)
	}
}

func TestAgentRegistryRoutesToDepartmentDefault(t *testing.T) {
	cfg := config.Default()
	cfg.Agent.Default = "generalist"
	cfg.Agent.Agents = []config.AgentSpec{
		{ID: "generalist", Provider: "generic", Executable: "/bin/true", Default: true},
		{ID: "discovery-primary", Provider: "generic", Executable: "/bin/true",
			Departments: []string{"executive"}, DepartmentDefault: true},
		{ID: "discovery-alt", Provider: "generic", Executable: "/bin/false",
			Departments: []string{"executive"}},
	}
	a := testApp(cfg)

	router, err := a.AgentRouter()
	if err != nil {
		t.Fatalf("AgentRouter: %v", err)
	}
	route, err := router.Route(agent.RouteRequest{Step: "discovery", Department: "executive"})
	if err != nil {
		t.Fatalf("Route: %v", err)
	}
	if route.AgentID != "discovery-primary" || route.Reason != "department-default" {
		t.Errorf("department route = %+v", route)
	}

	plan, err := a.AgentPlan([]agent.RouteRequest{
		{Step: "discovery", Department: "executive"},
		{Step: "specification", Department: "product"},
	})
	if err != nil {
		t.Fatalf("AgentPlan: %v", err)
	}
	if len(plan.Routes) != 2 {
		t.Fatalf("plan routes = %+v", plan.Routes)
	}
	if got, ok := plan.For("discovery"); !ok || got.AgentID != "discovery-primary" {
		t.Errorf("planned discovery route = %+v (ok=%v)", got, ok)
	}
	if got, ok := plan.For("specification"); !ok || got.AgentID != "generalist" {
		t.Errorf("planned specification route = %+v (ok=%v)", got, ok)
	}
}

func TestAgentRouterRefusesAmbiguousDepartment(t *testing.T) {
	cfg := config.Default()
	cfg.Agent.Executable = ""
	cfg.Agent.Default = "aa"
	cfg.Agent.Agents = []config.AgentSpec{
		{ID: "aa", Provider: "generic", Executable: "/bin/true", Default: true, Departments: []string{"executive"}},
		{ID: "bb", Provider: "generic", Executable: "/bin/true", Departments: []string{"executive"}},
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("config validation must refuse an ambiguous department")
	}
	a := testApp(cfg)
	router, err := a.AgentRouter()
	if err != nil {
		t.Fatalf("AgentRouter: %v", err)
	}
	if _, err := router.Route(agent.RouteRequest{Step: "discovery", Department: "executive"}); !errors.Is(err, agent.ErrAmbiguousRoute) {
		t.Fatalf("expected ErrAmbiguousRoute, got %v", err)
	}
}
