package cli

import (
	"fmt"
	"io"

	"github.com/obelix-agency/obelix/internal/app"
	"github.com/obelix-agency/obelix/internal/tui"
	"github.com/spf13/cobra"
)

func newUICmd(a *app.App, out, errOut io.Writer) *cobra.Command {
	return &cobra.Command{
		Use:   "ui",
		Short: "Open the TUI dashboard (optional; everything is available from the CLI)",
		RunE: func(cmd *cobra.Command, args []string) error {
			info, err := collectStatus(a)
			if err != nil {
				return err
			}
			if err := tui.Run(toTUIInfo(info)); err != nil {
				fmt.Fprintln(errOut, "the TUI requires an interactive terminal; use the CLI commands instead")
				return err
			}
			return nil
		},
	}
}

func toTUIInfo(info *statusInfo) tui.Info {
	return tui.Info{
		Version:         info.Version,
		Workspace:       info.Workspace,
		WorkspaceExists: info.WorkspaceExists,
		ProjectName:     projectName(info),
		ProjectPath:     projectPath(info),
		AgentStatus:     agentLine(info),
		GstackStatus:    gstackLine(info),
		SkillsCount:     info.Gstack.Skills,
		Departments:     info.Departments,
	}
}

func projectName(info *statusInfo) string {
	if info.Project == nil {
		return ""
	}
	return info.Project.Name
}

func projectPath(info *statusInfo) string {
	if info.Project == nil {
		return ""
	}
	return info.Project.RootPath
}

func agentLine(info *statusInfo) string {
	if !info.Agent.Configured {
		return "not configured"
	}
	if info.Agent.Found {
		if info.Agent.Version != "" {
			return fmt.Sprintf("%s — %s", info.Agent.Executable, info.Agent.Version)
		}
		return fmt.Sprintf("%s — detected", info.Agent.Executable)
	}
	return fmt.Sprintf("%s — not found in PATH", info.Agent.Executable)
}

func gstackLine(info *statusInfo) string {
	if info.Gstack.Found {
		return fmt.Sprintf("v%s — %d skills", orDashStr(info.Gstack.Version), info.Gstack.Skills)
	}
	return "not available"
}
