package config

import (
	"strings"
	"testing"
)

func TestEffectiveAgentsLegacyImplicitDefault(t *testing.T) {
	c := Default()
	c.Agent.Executable = "/usr/bin/agent"
	c.Agent.Arguments = []string{"--flag"}
	c.Agent.Timeout = 120

	agents := c.EffectiveAgents()
	if len(agents) != 1 {
		t.Fatalf("expected one implicit agent, got %+v", agents)
	}
	got := agents[0]
	if got.ID != "default" || got.Provider != "generic" || got.Executable != "/usr/bin/agent" {
		t.Errorf("unexpected implicit agent: %+v", got)
	}
	if got.Name != "generic" {
		t.Errorf("legacy display name must stay the provider, got %q", got.Name)
	}
	if got.Timeout != 120 || len(got.Arguments) != 1 {
		t.Errorf("legacy settings not inherited: %+v", got)
	}
	if id := c.DefaultAgentID(); id != "default" {
		t.Errorf("single agent must be the default, got %q", id)
	}
}

func TestEffectiveAgentsAppliesRoutesAndTimeout(t *testing.T) {
	c := Default()
	c.Agent.Timeout = 90
	c.Agent.Default = "primary"
	c.Agent.Routes = map[string]string{"executive": "primary"}
	c.Agent.Agents = []AgentSpec{
		{ID: "primary", Provider: "generic", Executable: "/bin/true", Default: true},
		{ID: "secondary", Provider: "generic", Executable: "/bin/false", Timeout: 5},
	}
	agents := c.EffectiveAgents()
	if len(agents) != 2 {
		t.Fatalf("expected two agents, got %+v", agents)
	}
	if agents[0].Timeout != 90 || agents[1].Timeout != 5 {
		t.Errorf("timeout inheritance wrong: %+v", agents)
	}
	if len(agents[0].Departments) != 1 || agents[0].Departments[0] != "executive" {
		t.Errorf("route must append the department, got %+v", agents[0].Departments)
	}
	if id := c.DefaultAgentID(); id != "primary" {
		t.Errorf("default = %q, want primary", id)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("valid multi-agent config rejected: %v", err)
	}
}

func TestValidateAgentConfigFailures(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{
			name: "duplicate id",
			mutate: func(c *Config) {
				c.Agent.Default = "a"
				c.Agent.Agents = []AgentSpec{
					{ID: "aa", Executable: "/bin/true"},
					{ID: "aa", Executable: "/bin/false"},
				}
			},
			want: "configured twice",
		},
		{
			name: "several defaults",
			mutate: func(c *Config) {
				c.Agent.Agents = []AgentSpec{
					{ID: "aa", Executable: "/bin/true", Default: true},
					{ID: "bb", Executable: "/bin/false", Default: true},
				}
			},
			want: "only one agent may set default",
		},
		{
			name: "several agents without default",
			mutate: func(c *Config) {
				c.Agent.Agents = []AgentSpec{
					{ID: "aa", Executable: "/bin/true"},
					{ID: "bb", Executable: "/bin/false"},
				}
			},
			want: "must designate the global fallback",
		},
		{
			name: "ambiguous department",
			mutate: func(c *Config) {
				c.Agent.Default = "aa"
				c.Agent.Agents = []AgentSpec{
					{ID: "aa", Executable: "/bin/true", Default: true, Departments: []string{"executive"}},
					{ID: "bb", Executable: "/bin/false", Departments: []string{"executive"}},
				}
			},
			want: "designate one with department_default",
		},
		{
			name: "unknown route department",
			mutate: func(c *Config) {
				c.Agent.Default = "aa"
				c.Agent.Routes = map[string]string{"not-a-department": "aa"}
				c.Agent.Agents = []AgentSpec{{ID: "aa", Executable: "/bin/true", Default: true}}
			},
			want: "unknown department",
		},
		{
			name: "unknown fallback",
			mutate: func(c *Config) {
				c.Agent.Default = "aa"
				c.Agent.Agents = []AgentSpec{{ID: "aa", Executable: "/bin/true", Default: true, Fallback: "ghost"}}
			},
			want: "fallback references unknown agent",
		},
		{
			name: "invalid env name",
			mutate: func(c *Config) {
				c.Agent.Default = "aa"
				c.Agent.Agents = []AgentSpec{{ID: "aa", Executable: "/bin/true", Default: true, Env: []string{"BAD-NAME"}}}
			},
			want: "not a valid environment variable name",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			tc.mutate(c)
			err := c.Validate()
			if err == nil {
				t.Fatal("expected a validation error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error should mention %q, got: %v", tc.want, err)
			}
		})
	}
}
