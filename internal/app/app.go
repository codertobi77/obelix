// Package app wires the ΦBelix runtime: configuration, logging and lazy
// access to the database, gstack installation and configured agent. The
// CLI layer consumes this composition root; nothing else builds services.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/obelix-agency/obelix/configs"
	"github.com/obelix-agency/obelix/internal/agent"
	"github.com/obelix-agency/obelix/internal/config"
	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/gstack"
	"github.com/obelix-agency/obelix/internal/skill"
	"github.com/obelix-agency/obelix/internal/storage"
	"github.com/obelix-agency/obelix/internal/workspace"
)

// Build metadata, overridable at link time with -ldflags.
var (
	Version   = "0.6.4"
	Commit    = "none"
	BuildDate = "unknown"
)

// App is the composition root of an ΦBelix process.
type App struct {
	Home string
	Cwd  string
	Log  *slog.Logger

	mu           sync.Mutex
	cfg          *config.Config
	sources      []string
	loaded       bool
	db           *storage.Store
	gstack       *gstack.Installation
	gstackErr    error
	gstackLoaded bool

	agents       *agent.Registry
	agentsErr    error
	agentsLoaded bool

	workspaces *workspace.Manager
}

// New creates the composition root without loading any configuration.
func New(home, cwd string) *App {
	return &App{
		Home: home,
		Cwd:  cwd,
		Log:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

// Load builds the effective configuration: built-in defaults, the global
// file (default ~/.obelix/config.yaml, overridable with --config) and the
// project file. Loading is idempotent: the first call wins.
func (a *App) Load(globalPath string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.loaded {
		return nil
	}
	cfg, sources, err := config.Load(a.Home, a.Cwd, globalPath)
	if err != nil {
		return err
	}
	a.cfg = cfg
	a.sources = sources
	a.loaded = true
	return nil
}

// Cfg returns the effective configuration; it must be loaded first.
func (a *App) Cfg() *config.Config {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

// Sources returns the configuration sources applied so far.
func (a *App) Sources() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.sources...)
}

// DB lazily opens and migrates the SQLite database.
func (a *App) DB() (*storage.Store, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.db != nil {
		return a.db, nil
	}
	s, err := storage.Open(a.cfg.Storage.Path)
	if err != nil {
		return nil, err
	}
	if err := s.Migrate(); err != nil {
		s.Close()
		return nil, err
	}
	a.db = s
	return s, nil
}

// Gstack resolves the gstack installation once per process: disabled by
// configuration, not found, or found. The result is memoized so repeated
// callers (doctor, status, skills) share one resolution.
func (a *App) Gstack() (*gstack.Installation, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.gstackLoaded {
		return a.gstack, a.gstackErr
	}
	a.gstackLoaded = true
	if !a.cfg.Gstack.Enabled {
		a.gstackErr = fmt.Errorf("gstack integration is disabled in the configuration")
		return nil, a.gstackErr
	}
	a.gstack, a.gstackErr = gstack.Find(a.cfg.Gstack.Path, a.cfg.Gstack.AutoDiscover, a.Home, a.Cwd)
	return a.gstack, a.gstackErr
}

// Skills discovers the skills of the active gstack installation.
func (a *App) Skills() ([]skill.Skill, []skill.Issue, error) {
	inst, err := a.Gstack()
	if err != nil {
		return nil, nil, err
	}
	return gstack.NewProvider(inst).Discover(context.Background())
}

// ActiveAgent returns the configured default agent adapter, or
// ok=false when no agent is configured. Detecting the agent is left to the
// caller.
func (a *App) ActiveAgent() (agent.Agent, bool) {
	ag, _, err := a.DefaultAgent()
	if err != nil {
		return nil, false
	}
	return ag, true
}

// Workspaces returns the manager for isolated development workspaces.
// Worktrees and copies live under the global workspace, outside the user's
// project, so a change set never captures them.
func (a *App) Workspaces() *workspace.Manager {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.workspaces == nil {
		a.workspaces = workspace.New(filepath.Join(a.Home, "worktrees"), core.SystemClock())
	}
	return a.workspaces
}

// InitItem describes one workspace element touched by initialization.
type InitItem struct {
	Kind    string `json:"kind"`
	Path    string `json:"path"`
	Created bool   `json:"created"`
}

// InitWorkspace creates the global workspace directory, its data
// directory and, when missing, the default global configuration file.
// It never overwrites an existing file and reports what it created.
func (a *App) InitWorkspace() ([]InitItem, error) {
	items := []InitItem{}
	add := func(kind, path string, created bool) {
		items = append(items, InitItem{Kind: kind, Path: path, Created: created})
	}
	ws, wsCreated, err := ensureDir(a.cfg.Workspace.Path)
	if err != nil {
		return nil, fmt.Errorf("create workspace: %w", err)
	}
	dataDir := filepath.Dir(a.cfg.Storage.Path)
	_, dataCreated, err := ensureDir(dataDir)
	if err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	add("workspace", ws, wsCreated)
	add("data", dataDir, dataCreated)

	globalPath := config.DefaultGlobalPath(a.Home)
	if _, err := os.Stat(globalPath); os.IsNotExist(err) {
		if err := os.WriteFile(globalPath, configs.Default, 0o644); err != nil {
			return nil, fmt.Errorf("write default configuration: %w", err)
		}
		add("config", globalPath, true)
	}
	return items, nil
}

// RegisterAgent records the configured agent in the database after a
// successful detection, for traceability.
func (a *App) RegisterAgent(db *storage.Store, det agent.Detection) error {
	ag, spec, err := a.DefaultAgent()
	if errors.Is(err, agent.ErrNoAgentConfigured) {
		return nil
	}
	if err != nil {
		return err
	}
	now := core.FormatTime(time.Now())
	status := "missing"
	if det.Found {
		status = "detected"
	}
	enabled := !spec.Disabled
	return db.UpsertAgent(storage.AgentRecord{
		ID:              core.NewID("agt"),
		Name:            spec.ID,
		Provider:        spec.Provider,
		Executable:      spec.Executable,
		Arguments:       marshalArgs(spec.Arguments),
		DetectedVersion: det.Version,
		Status:          status,
		Config:          marshalJSON(spec),
		Departments:     marshalJSON(spec.Departments),
		Capabilities:    marshalJSON(ag.Capabilities()),
		Enabled:         enabled,
		LastDetectedAt:  now,
		CreatedAt:       now,
		UpdatedAt:       now,
	})
}

// ensureDir creates path (and parents) when missing and reports whether
// it had to create anything.
func ensureDir(path string) (string, bool, error) {
	if st, err := os.Stat(path); err == nil {
		if !st.IsDir() {
			return "", false, fmt.Errorf("%s exists and is not a directory", path)
		}
		return path, false, nil
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return "", false, err
	}
	return path, true, nil
}

func marshalArgs(args []string) string {
	data, err := json.Marshal(args)
	if err != nil {
		return "[]"
	}
	return string(data)
}

func marshalJSON(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return "null"
	}
	return string(data)
}
