// Package config defines the ΦBelix configuration model: structures,
// built-in defaults, layered loading (defaults <- global <- project),
// validation and secret redaction.
package config

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/obelix-agency/obelix/internal/core"
)

// Config is the effective ΦBelix configuration.
type Config struct {
	App       App       `yaml:"app"       json:"app"`
	Workspace Workspace `yaml:"workspace" json:"workspace"`
	Agent     Agent     `yaml:"agent"     json:"agent"`
	Gstack    Gstack    `yaml:"gstack"    json:"gstack"`
	Storage   Storage   `yaml:"storage"   json:"storage"`
	Execution Execution `yaml:"execution" json:"execution"`
	// Verification configures the controlled verification runtime: named
	// commands (never arbitrary executables) and the checks run
	// automatically at a lifecycle step.
	Verification Verification `yaml:"verification" json:"verification"`
	UI           UI           `yaml:"ui"         json:"ui"`

	// verificationOrigins records, per verification command name,
	// which configuration layer introduced it (global | project).
	// It is runtime provenance only and is never serialized.
	verificationOrigins map[string]string

	// Agent provenance, established by Load from the global layer only.
	// globalAgentSpecs is a snapshot of the registry as the global
	// configuration (or built-in defaults) defined it, before the
	// project layer was applied. agentProvenanceLoaded reports that the
	// snapshot is authoritative; configurations built in code never set
	// it and keep the historical "trusted composition root" semantics.
	globalAgentSpecs       []AgentSpec
	agentProvenanceLoaded  bool
	trustedAgentIDs        map[string]bool // agent IDs the global layer approved
	blockedProjectAgents   []string        // project-only agent IDs dropped without trust
	blockedProjectCommands []string        // project command names blocked without trust
	// blockedProjectVerificationOverrides records trusted verification
	// fields the project layer attempted to change. It is runtime
	// provenance only, never serialized: the effective value is global.
	blockedProjectVerificationOverrides []string
}

// App holds identity metadata for the application.
type App struct {
	Name    string `yaml:"name"    json:"name"`
	Version string `yaml:"version" json:"version"`
}

// Workspace locates the global ΦBelix workspace directory.
type Workspace struct {
	Path string `yaml:"path" json:"path"`
}

// Agent configures the external programming agent used by ΦBelix.
// v0.1 ships a single provider: "generic", driven by an executable and
// fixed arguments. The instruction is transmitted on stdin unless one of
// the arguments contains the "{instruction}" placeholder.
type Agent struct {
	Provider   string   `yaml:"provider"   json:"provider"`
	Executable string   `yaml:"executable" json:"executable"`
	Arguments  []string `yaml:"arguments"  json:"arguments"`
	Timeout    int      `yaml:"timeout"    json:"timeout"` // seconds

	// Default names the global fallback agent. It replaces the legacy
	// implicit default when agents are declared explicitly.
	Default string `yaml:"default" json:"default"`
	// Routes maps a department ID to an agent ID. A route is a shortcut
	// for listing the department in that agent's departments.
	Routes map[string]string `yaml:"routes" json:"routes"`
	// Agents declares the multi-agent registry. The legacy top-level
	// provider/executable/arguments remain valid and define an implicit
	// agent named "default" when executable is set.
	Agents []AgentSpec `yaml:"agents" json:"agents"`

	// TrustProjectAgents, set only in the *global* user configuration,
	// authorizes agent definitions that originate from a project's own
	// .obelix/config.yaml: a project registry entry, or a project
	// modification of the legacy executable/arguments. Without it a
	// repository file alone never selects code for ΦBelix to execute.
	// It is deliberately distinct from verification.trust_project_commands:
	// trusting a project's checks does not trust its agent binary.
	TrustProjectAgents bool `yaml:"trust_project_agents" json:"trust_project_agents"`
}

// AgentSpec is the configuration of one external agent. No secret value
// is ever stored here: Env lists variable names, resolved at execution
// time from the ΦBelix process.
type AgentSpec struct {
	ID                string   `yaml:"id"                 json:"id"`
	Name              string   `yaml:"name"               json:"name"`
	Provider          string   `yaml:"provider"           json:"provider"`
	Executable        string   `yaml:"executable"         json:"executable"`
	Arguments         []string `yaml:"arguments"          json:"arguments"`
	Timeout           int      `yaml:"timeout"            json:"timeout"` // seconds, 0 = global default
	Departments       []string `yaml:"departments"        json:"departments"`
	Default           bool     `yaml:"default"            json:"default"`
	DepartmentDefault bool     `yaml:"department_default" json:"department_default"`
	Fallback          string   `yaml:"fallback"           json:"fallback"`
	Env               []string `yaml:"env"                json:"env"`
	Disabled          bool     `yaml:"disabled"           json:"disabled"`
}

// Gstack configures the gstack dependency. Path, when set, takes priority
// over automatic discovery.
type Gstack struct {
	Enabled      bool   `yaml:"enabled"        json:"enabled"`
	Path         string `yaml:"path"          json:"path"`
	AutoDiscover bool   `yaml:"auto_discover" json:"auto_discover"`
}

// Storage configures persistence.
type Storage struct {
	Driver string `yaml:"driver" json:"driver"`
	Path   string `yaml:"path"   json:"path"`
}

// Execution configures autonomy and concurrency policy.
type Execution struct {
	Mode               string   `yaml:"mode"                 json:"mode"`
	MaxParallelTasks   int      `yaml:"max_parallel_tasks"   json:"max_parallel_tasks"`
	RequireApprovalFor []string `yaml:"require_approval_for"  json:"require_approval_for"`
}

// UI configures the interface behavior.
type UI struct {
	Mode  string `yaml:"mode"  json:"mode"`
	Theme string `yaml:"theme" json:"theme"`
}

// Verification configures the verification runtime. A workflow or an
// automatic step suite references checkers; only named commands declared
// here may spawn a process, with a separate argv and no shell.
type Verification struct {
	Enabled bool `yaml:"enabled" json:"enabled"`
	Timeout int  `yaml:"timeout" json:"timeout"` // seconds, default per command
	// Presets enables the built-in Go commands (build/test/vet) when a
	// go.mod is present. They are listed as available commands, never run
	// unless a check selects them.
	Presets bool `yaml:"presets" json:"presets"`
	// Auto maps a workflow step to the checker/command names run after a
	// successful attempt and before the step may advance.
	Auto map[string][]string `yaml:"auto" json:"auto"`
	// PreAgent maps a step to the checks run before the agent is asked for
	// a report (for example build and tests before Quality Assurance).
	PreAgent map[string][]string   `yaml:"pre_agent" json:"pre_agent"`
	Commands []VerificationCommand `yaml:"commands" json:"commands"`
	// TrustProjectCommands, set in the *global* user configuration,
	// authorizes verification commands that originate from a
	// project's own .obelix/config.yaml. Without it those commands
	// are not executed: a repository file alone never authorizes code
	// execution.
	TrustProjectCommands bool `yaml:"trust_project_commands" json:"trust_project_commands"`
}

// VerificationCommand is one named, controlled command. The executable is
// never supplied by a workflow file, only by configuration.
type VerificationCommand struct {
	Name             string   `yaml:"name"              json:"name"`
	Description      string   `yaml:"description"       json:"description"`
	Executable       string   `yaml:"executable"        json:"executable"`
	Arguments        []string `yaml:"arguments"         json:"arguments"`
	Timeout          int      `yaml:"timeout"           json:"timeout"`           // seconds
	WorkingDirectory string   `yaml:"working_directory" json:"working_directory"` // project | workspace
	Env              []string `yaml:"env"               json:"env"`               // variable names only
}

// Default returns the built-in default configuration. It mirrors
// configs/default.yaml, which is the file written by `obelix init`.
func Default() *Config {
	return &Config{
		App:       App{Name: "ΦBelix", Version: "0.6.5"},
		Workspace: Workspace{Path: "~/.obelix"},
		Agent:     Agent{Provider: "generic", Timeout: 1800},
		Gstack:    Gstack{Enabled: true, AutoDiscover: true},
		Storage:   Storage{Driver: "sqlite", Path: "~/.obelix/data/obelix.db"},
		Execution: Execution{
			Mode:               "hybrid",
			MaxParallelTasks:   1,
			RequireApprovalFor: []string{"architecture", "scope_changes", "deployment", "publishing", "destructive_operations"},
		},
		Verification: Verification{
			Enabled:  true,
			Timeout:  300,
			Presets:  true,
			Auto:     defaultAutoChecks(),
			PreAgent: defaultPreAgentChecks(),
		},
		UI: UI{Mode: "auto", Theme: "dark"},
	}
}

// Validate checks all invariants and reports every violation at once.
func (c *Config) Validate() error {
	var errs []string
	if c.App.Name == "" {
		errs = append(errs, "app.name must not be empty")
	}
	if c.Workspace.Path == "" {
		errs = append(errs, "workspace.path must not be empty")
	}
	if c.Agent.Provider == "" {
		errs = append(errs, "agent.provider must not be empty")
	}
	if c.Agent.Timeout <= 0 {
		errs = append(errs, fmt.Sprintf("agent.timeout must be > 0 (got %d)", c.Agent.Timeout))
	}
	c.validateAgentConfig(&errs)
	c.validateVerification(&errs)
	if c.Storage.Driver != "sqlite" {
		errs = append(errs, fmt.Sprintf("storage.driver must be %q (got %q)", "sqlite", c.Storage.Driver))
	}
	if c.Storage.Path == "" {
		errs = append(errs, "storage.path must not be empty")
	}
	switch c.Execution.Mode {
	case "autonomous", "hybrid", "manual":
	default:
		errs = append(errs, fmt.Sprintf("execution.mode must be one of autonomous, hybrid, manual (got %q)", c.Execution.Mode))
	}
	if c.Execution.MaxParallelTasks < 1 {
		errs = append(errs, fmt.Sprintf("execution.max_parallel_tasks must be >= 1 (got %d)", c.Execution.MaxParallelTasks))
	}
	if len(c.Execution.RequireApprovalFor) == 0 {
		errs = append(errs, "execution.require_approval_for must list at least one protected category")
	}
	for _, cat := range c.Execution.RequireApprovalFor {
		if !core.IsApprovalCategory(cat) {
			errs = append(errs, fmt.Sprintf("execution.require_approval_for: unknown category %q (known categories: %s)",
				cat, strings.Join(core.ApprovalCategories, ", ")))
		}
	}
	switch c.UI.Mode {
	case "auto", "cli", "tui":
	default:
		errs = append(errs, fmt.Sprintf("ui.mode must be one of auto, cli, tui (got %q)", c.UI.Mode))
	}
	switch c.UI.Theme {
	case "dark", "light":
	default:
		errs = append(errs, fmt.Sprintf("ui.theme must be one of dark, light (got %q)", c.UI.Theme))
	}
	if len(errs) > 0 {
		return fmt.Errorf("invalid configuration:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return nil
}

// ExpandPath resolves a leading "~" relative to home and cleans the result.
func ExpandPath(p, home string) string {
	switch {
	case p == "":
		return p
	case p == "~":
		return home
	case strings.HasPrefix(p, "~/"):
		return filepath.Join(home, strings.TrimPrefix(p, "~/"))
	default:
		return filepath.Clean(p)
	}
}

// ExpandHome resolves "~" in every path field relative to home.
func (c *Config) ExpandHome(home string) {
	c.Workspace.Path = ExpandPath(c.Workspace.Path, home)
	c.Storage.Path = ExpandPath(c.Storage.Path, home)
	c.Gstack.Path = ExpandPath(c.Gstack.Path, home)
}

// secretFragments lists substrings that mark a configuration key as
// sensitive. v0.1 has no secret-bearing fields; the fragments are enforced
// by contract so future fields are redacted automatically.
var secretFragments = []string{"key", "secret", "token", "password", "credential"}

// Redacted returns a copy of the configuration safe for display and
// logging: string fields whose YAML key matches a secret fragment are
// replaced with "***".
func (c *Config) Redacted() *Config {
	cp := *c
	redactStruct(reflect.ValueOf(&cp).Elem())
	return &cp
}

func redactStruct(v reflect.Value) {
	if v.Kind() != reflect.Struct {
		return
	}
	for i := 0; i < v.NumField(); i++ {
		field := v.Type().Field(i)
		fv := v.Field(i)
		switch fv.Kind() {
		case reflect.Struct:
			redactStruct(fv)
		case reflect.String:
			if isSecretKey(field.Tag.Get("yaml")) {
				fv.SetString("***")
			}
		}
	}
}

func isSecretKey(tag string) bool {
	name := tag
	if i := strings.Index(name, ","); i >= 0 {
		name = name[:i]
	}
	name = strings.ToLower(name)
	for _, frag := range secretFragments {
		if strings.Contains(name, frag) {
			return true
		}
	}
	return false
}
