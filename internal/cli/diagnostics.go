package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"github.com/obelix-agency/obelix/internal/agent"
	"github.com/obelix-agency/obelix/internal/app"
	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/doctor"
	"github.com/obelix-agency/obelix/internal/gstack"
	"github.com/obelix-agency/obelix/internal/project"
	"github.com/obelix-agency/obelix/internal/storage"
)

func runtimeVersion() string {
	return strings.TrimPrefix(runtime.Version(), "go")
}

// envInfo gathers the shared facts used by doctor and status.
type envInfo struct {
	workspacePath   string
	workspaceExists bool
	store           *storage.Store
	storeErr        error
	proj            *storage.Project
	projErr         error
	inst            *gstack.Installation
	gstackErr       error
	skills          int
	issues          int
	skillsErr       error
	agentConfigured bool
	agentDet        *agent.Detection
	agentErr        error
}

func gather(a *app.App) envInfo {
	info := envInfo{workspacePath: a.Cfg().Workspace.Path}
	if st, err := os.Stat(info.workspacePath); err == nil && st.IsDir() {
		info.workspaceExists = true
	}
	store, err := a.DB()
	if err != nil {
		info.storeErr = err
	} else {
		info.store = store
		svc := project.New(store, core.SystemClock())
		p, err := svc.Current(a.Cwd)
		switch {
		case err == nil:
			info.proj = p
		default:
			info.projErr = err
		}
	}
	if inst, err := a.Gstack(); err != nil {
		info.gstackErr = err
	} else {
		info.inst = inst
		if skills, issues, err := a.Skills(); err != nil {
			info.skillsErr = err
		} else {
			info.skills, info.issues = len(skills), len(issues)
		}
	}
	if ag, ok := a.ActiveAgent(); ok {
		info.agentConfigured = true
		det, err := ag.Detect(context.Background())
		info.agentDet, info.agentErr = &det, err
	}
	return info
}

func collectChecks(a *app.App) ([]doctor.Check, error) {
	g := gather(a)
	return doctor.Run(doctor.Input{
		GoVersion:       runtimeVersion(),
		WorkspacePath:   g.workspacePath,
		WorkspaceExists: g.workspaceExists,
		Store:           g.store,
		StoreErr:        g.storeErr,
		Project:         g.proj,
		ProjectErr:      g.projErr,
		Gstack:          g.inst,
		GstackErr:       g.gstackErr,
		GstackSkills:    g.skills,
		GstackIssues:    g.issues,
		SkillsErr:       g.skillsErr,
		Agent:           g.agentDet,
		AgentConfigured: g.agentConfigured,
		AgentErr:        g.agentErr,
	}), nil
}

// statusInfo is the machine-readable status payload.
type statusInfo struct {
	Version         string     `json:"version"`
	Commit          string     `json:"commit"`
	BuildDate       string     `json:"build_date"`
	Workspace       string     `json:"workspace"`
	WorkspaceExists bool       `json:"workspace_exists"`
	Project         *projectRe `json:"project,omitempty"`
	Database        dbInfo     `json:"database"`
	Agent           agentInfo  `json:"agent"`
	Gstack          gstackInfo `json:"gstack"`
	Departments     int        `json:"departments"`
}

type projectRe struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	RootPath string `json:"root_path"`
}

type dbInfo struct {
	Path          string `json:"path"`
	SchemaVersion int    `json:"schema_version"`
	Projects      int    `json:"projects"`
	Events        int    `json:"events"`
	Runs          int    `json:"runs"`
	Error         string `json:"error,omitempty"`
}

type agentInfo struct {
	Configured bool   `json:"configured"`
	ID         string `json:"id,omitempty"`
	Provider   string `json:"provider,omitempty"`
	Executable string `json:"executable,omitempty"`
	Agents     int    `json:"agents,omitempty"`
	Found      bool   `json:"found"`
	Version    string `json:"version,omitempty"`
}

type gstackInfo struct {
	Found    bool   `json:"found"`
	Disabled bool   `json:"disabled,omitempty"`
	Root     string `json:"root,omitempty"`
	Version  string `json:"version,omitempty"`
	Skills   int    `json:"skills"`
	Issues   int    `json:"issues"`
	Note     string `json:"note,omitempty"`
}

func collectStatus(a *app.App) (*statusInfo, error) {
	g := gather(a)
	info := &statusInfo{
		Version:         app.Version,
		Commit:          app.Commit,
		BuildDate:       app.BuildDate,
		Workspace:       g.workspacePath,
		WorkspaceExists: g.workspaceExists,
		Departments:     6,
		Database:        dbInfo{Path: a.Cfg().Storage.Path},
		Agent: agentInfo{
			Configured: g.agentConfigured,
			Provider:   a.Cfg().Agent.Provider,
			Executable: a.Cfg().Agent.Executable,
		},
		Gstack: gstackInfo{
			Note:     "skills are discovered dynamically from gstack",
			Disabled: !a.Cfg().Gstack.Enabled,
		},
	}
	// The effective default agent may come from the multi-agent registry
	// rather than the legacy top-level block.
	if _, spec, err := a.DefaultAgent(); err == nil {
		info.Agent.ID = spec.ID
		info.Agent.Provider = spec.Provider
		info.Agent.Executable = spec.Executable
	}
	if registry, err := a.AgentRegistry(); err == nil {
		info.Agent.Agents = len(registry.Specs())
	}
	if g.store != nil {
		v, err := g.store.CurrentVersion()
		if err == nil {
			info.Database.SchemaVersion = v
		}
		info.Database.Projects, _ = g.store.CountProjects()
		info.Database.Events, _ = g.store.CountEvents()
		info.Database.Runs, _ = g.store.CountRuns()
	} else if g.storeErr != nil {
		info.Database.Error = g.storeErr.Error()
	}
	if g.proj != nil {
		info.Project = &projectRe{ID: g.proj.ID, Name: g.proj.Name, RootPath: g.proj.RootPath}
	}
	if g.agentDet != nil {
		info.Agent.Found = g.agentDet.Found
		info.Agent.Version = g.agentDet.Version
	}
	if g.inst != nil {
		info.Gstack.Found = true
		info.Gstack.Root = g.inst.Root
		info.Gstack.Version = g.inst.Version
		info.Gstack.Skills = g.skills
		info.Gstack.Issues = g.issues
	} else if g.gstackErr != nil {
		info.Gstack.Note = g.gstackErr.Error()
	}
	return info, nil
}

func writeStatusText(out io.Writer, info *statusInfo) {
	fmt.Fprintf(out, "obelix %s (commit %s, built %s)\n", info.Version, info.Commit, info.BuildDate)
	fmt.Fprintf(out, "workspace:    %s", info.Workspace)
	if !info.WorkspaceExists {
		fmt.Fprint(out, "  (not initialized)")
	}
	fmt.Fprintln(out)
	if info.Project != nil {
		fmt.Fprintf(out, "project:      %s (%s)\n", info.Project.Name, info.Project.RootPath)
	} else {
		fmt.Fprintln(out, "project:      none (run `obelix init` inside a project directory)")
	}
	if info.Database.Error != "" {
		fmt.Fprintf(out, "database:     unavailable: %s\n", info.Database.Error)
	} else {
		fmt.Fprintf(out, "database:     %s (schema v%d, %d projects, %d events, %d runs)\n",
			info.Database.Path, info.Database.SchemaVersion, info.Database.Projects, info.Database.Events, info.Database.Runs)
	}
	if info.Agent.Configured {
		fmt.Fprintf(out, "agent:        %s (%s) — %s\n",
			info.Agent.Provider, info.Agent.Executable, agentAvailability(info.Agent))
	} else {
		fmt.Fprintln(out, "agent:        not configured")
	}
	if info.Gstack.Found {
		fmt.Fprintf(out, "gstack:       v%s at %s — %d skills\n",
			orDashStr(info.Gstack.Version), info.Gstack.Root, info.Gstack.Skills)
	} else if info.Gstack.Disabled {
		fmt.Fprintln(out, "gstack:       disabled by configuration")
	} else {
		fmt.Fprintf(out, "gstack:       not available (%s)\n", info.Gstack.Note)
	}
}

func agentAvailability(i agentInfo) string {
	if i.Found {
		if i.Version != "" {
			return "detected, " + i.Version
		}
		return "detected"
	}
	return "not found in PATH"
}
