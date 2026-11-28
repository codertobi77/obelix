// Package doctor assembles environment diagnostics: configuration,
// workspace, database, project, gstack and agent. Each check reports ok,
// warn or fail with a human-readable detail.
package doctor

import (
	"fmt"

	"github.com/obelix-agency/obelix/internal/agent"
	"github.com/obelix-agency/obelix/internal/gstack"
	"github.com/obelix-agency/obelix/internal/storage"
)

// Status is the severity of one check.
type Status string

const (
	StatusOK   Status = "ok"
	StatusWarn Status = "warn"
	StatusFail Status = "fail"
)

// Check is one diagnostic result.
type Check struct {
	Name   string `json:"name"`
	Status Status `json:"status"`
	Detail string `json:"detail"`
}

// Input carries everything doctor inspects. Nil fields and errors are
// regular outcomes: doctor reports state, it does not crash on it.
type Input struct {
	GoVersion       string
	WorkspacePath   string
	WorkspaceExists bool
	Store           *storage.Store // nil when the database is unavailable
	StoreErr        error          // set when opening the database failed
	Project         *storage.Project
	ProjectErr      error
	Gstack          *gstack.Installation
	GstackErr       error
	GstackSkills    int
	GstackIssues    int
	SkillsErr       error
	Agent           *agent.Detection
	AgentConfigured bool
	AgentErr        error
}

// Run executes all checks and returns them in a stable order.
func Run(in Input) []Check {
	return []Check{
		environmentCheck(in),
		workspaceCheck(in),
		databaseCheck(in),
		projectCheck(in),
		gstackCheck(in),
		agentCheck(in),
	}
}

func environmentCheck(in Input) Check {
	return Check{Name: "environment", Status: StatusOK, Detail: "go " + in.GoVersion}
}

func workspaceCheck(in Input) Check {
	if !in.WorkspaceExists {
		return Check{Name: "workspace", Status: StatusWarn,
			Detail: "workspace " + in.WorkspacePath + " does not exist yet (run `obelix init`)"}
	}
	return Check{Name: "workspace", Status: StatusOK, Detail: in.WorkspacePath}
}

func databaseCheck(in Input) Check {
	if in.Store == nil {
		if !in.WorkspaceExists {
			return Check{Name: "database", Status: StatusWarn,
				Detail: "not initialized (run `obelix init`)"}
		}
		if in.StoreErr != nil {
			return Check{Name: "database", Status: StatusFail, Detail: in.StoreErr.Error()}
		}
		return Check{Name: "database", Status: StatusWarn,
			Detail: "not initialized (run `obelix init`)"}
	}
	version, err := in.Store.CurrentVersion()
	if err != nil {
		return Check{Name: "database", Status: StatusFail, Detail: err.Error()}
	}
	return Check{Name: "database", Status: StatusOK,
		Detail: fmt.Sprintf("sqlite at %s (schema v%d)", in.Store.Path(), version)}
}

func projectCheck(in Input) Check {
	if in.ProjectErr != nil {
		return Check{Name: "project", Status: StatusWarn, Detail: in.ProjectErr.Error()}
	}
	if in.Project == nil {
		return Check{Name: "project", Status: StatusWarn,
			Detail: "no active project (run `obelix init` inside a project directory)"}
	}
	return Check{Name: "project", Status: StatusOK,
		Detail: in.Project.Name + " at " + in.Project.RootPath}
}

func gstackCheck(in Input) Check {
	if in.Gstack != nil {
		detail := fmt.Sprintf("v%s at %s", orDash(in.Gstack.Version), in.Gstack.Root)
		if in.SkillsErr != nil {
			return Check{Name: "gstack", Status: StatusWarn,
				Detail: detail + " — skill discovery failed: " + in.SkillsErr.Error()}
		}
		if in.GstackSkills > 0 || in.GstackIssues > 0 {
			detail += fmt.Sprintf(" — %d skills", in.GstackSkills)
			if in.GstackIssues > 0 {
				detail += fmt.Sprintf(", %d unreadable", in.GstackIssues)
			}
		}
		return Check{Name: "gstack", Status: StatusOK, Detail: detail}
	}
	if in.GstackErr != nil {
		return Check{Name: "gstack", Status: StatusWarn, Detail: in.GstackErr.Error()}
	}
	return Check{Name: "gstack", Status: StatusWarn,
		Detail: "not found; skills are unavailable"}
}

func agentCheck(in Input) Check {
	if !in.AgentConfigured {
		return Check{Name: "agent", Status: StatusWarn,
			Detail: "no agent configured (set agent.executable in the configuration)"}
	}
	if in.AgentErr != nil {
		return Check{Name: "agent", Status: StatusWarn, Detail: in.AgentErr.Error()}
	}
	if in.Agent == nil {
		return Check{Name: "agent", Status: StatusWarn, Detail: "not detected"}
	}
	if !in.Agent.Found {
		detail := in.Agent.Detail
		if detail == "" {
			detail = "not found in PATH"
		}
		return Check{Name: "agent", Status: StatusWarn, Detail: detail}
	}
	detail := "found at " + orDash(in.Agent.Path)
	if in.Agent.Version != "" {
		detail += " (" + in.Agent.Version + ")"
	}
	return Check{Name: "agent", Status: StatusOK, Detail: detail}
}

func orDash(s string) string {
	if s == "" {
		return "?"
	}
	return s
}

// HasFailure reports whether any check failed.
func HasFailure(checks []Check) bool {
	for _, c := range checks {
		if c.Status == StatusFail {
			return true
		}
	}
	return false
}
