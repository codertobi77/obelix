package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/obelix-agency/obelix/internal/agent"
	"github.com/obelix-agency/obelix/internal/app"
	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/department"
	"github.com/obelix-agency/obelix/internal/doctor"
	"github.com/obelix-agency/obelix/internal/project"
	"github.com/obelix-agency/obelix/internal/workflow"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

func printJSON(out io.Writer, v any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return fmt.Errorf("encode json: %w", err)
	}
	return nil
}

func newVersionCmd(a *app.App, out io.Writer) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Show the ΦBelix version",
		RunE: func(cmd *cobra.Command, args []string) error {
			info := versionInfo{
				Version:   app.Version,
				Commit:    app.Commit,
				BuildDate: app.BuildDate,
				Go:        runtimeVersion(),
			}
			if asJSON {
				return printJSON(out, info)
			}
			fmt.Fprintf(out, "obelix %s (commit %s, built %s, %s)\n",
				info.Version, info.Commit, info.BuildDate, info.Go)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

type versionInfo struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildDate string `json:"build_date"`
	Go        string `json:"go"`
}

func newInitCmd(a *app.App, out, errOut io.Writer) *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Initialize ΦBelix in this workspace and register the project",
		RunE: func(cmd *cobra.Command, args []string) error {
			items, err := a.InitWorkspace()
			if err != nil {
				return err
			}
			for _, it := range items {
				fmt.Fprintf(out, "%s %s at %s\n", verb(it.Created), it.Kind, it.Path)
			}
			db, err := a.DB()
			if err != nil {
				return err
			}
			version, err := db.CurrentVersion()
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "database ready at %s (schema v%d)\n", a.Cfg().Storage.Path, version)

			if filepath.Clean(a.Cwd) == filepath.Clean(a.Home) {
				return fmt.Errorf("refusing to register the global workspace directory (%s) as a project; run `obelix init` inside a project directory", a.Home)
			}
			svc := project.New(db, core.SystemClock())
			p, err := svc.Init(a.Cwd)
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "project %q registered at %s (id %s)\n", p.Name, p.RootPath, p.ID)

			if ag, ok := a.ActiveAgent(); ok {
				det, err := ag.Detect(cmd.Context())
				if err != nil {
					fmt.Fprintf(errOut, "warning: agent detection failed: %v\n", err)
				} else if err := a.RegisterAgent(db, det); err != nil {
					fmt.Fprintf(errOut, "warning: agent registration failed: %v\n", err)
				} else if det.Found {
					fmt.Fprintf(out, "agent %q detected: %s\n", ag.Name(), detDetail(det))
				} else {
					fmt.Fprintf(errOut, "warning: agent not available: %s\n", det.Detail)
				}
			} else {
				fmt.Fprintln(errOut, "no agent configured: set agent.executable in the configuration to enable execution")
			}
			return nil
		},
	}
}

func verb(created bool) string {
	if created {
		return "created"
	}
	return "using"
}

func detDetail(det agent.Detection) string {
	if det.Path == "" {
		return "not found"
	}
	s := "found at " + det.Path
	if det.Version != "" {
		s += " (" + det.Version + ")"
	}
	return s
}

func newDoctorCmd(a *app.App, out, errOut io.Writer) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Diagnose the ΦBelix environment",
		RunE: func(cmd *cobra.Command, args []string) error {
			checks, err := collectChecks(a)
			if err != nil {
				return err
			}
			if asJSON {
				if err := printJSON(out, checks); err != nil {
					return err
				}
			} else {
				for _, c := range checks {
					fmt.Fprintf(out, "[%s] %-12s %s\n", statusMark(c.Status), c.Name, c.Detail)
				}
			}
			if doctor.HasFailure(checks) {
				return fmt.Errorf("environment has failing checks")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func statusMark(s doctor.Status) string {
	switch s {
	case doctor.StatusOK:
		return " ok "
	case doctor.StatusWarn:
		return "WARN"
	default:
		return "FAIL"
	}
}

func newStatusCmd(a *app.App, out io.Writer) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show the state of the system and the active project",
		RunE: func(cmd *cobra.Command, args []string) error {
			info, err := collectStatus(a)
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(out, info)
			}
			writeStatusText(out, info)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func newConfigCmd(a *app.App, out io.Writer) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Show and validate the effective configuration",
		Long: "Show and validate the effective configuration.\n\n" +
			"verification.trust_project_commands and agent.trust_project_agents\n" +
			"are global-only and default off: they are read exclusively from the\n" +
			"user configuration, never from a file under the project tree,\n" +
			"whatever path selected it. The evidence store (storage.*), the\n" +
			"workspace location, the gstack skill library and the minimum\n" +
			"approval categories (execution.require_approval_for) are likewise\n" +
			"selected by the user configuration only. The verification baseline\n" +
			"(verification.enabled, timeout, presets, auto and pre_agent) is\n" +
			"global-only as well: a project cannot remove or replace the checks\n" +
			"that justify a delivery, though it may add checks. Commands and\n" +
			"agents blocked for lack of global trust, and project attempts to\n" +
			"change the verification baseline, are listed explicitly.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if a.Cfg() == nil {
				return fmt.Errorf("configuration not loaded")
			}
			redacted := a.Cfg().Redacted()
			blockedCommands := a.Cfg().BlockedProjectCommands()
			if blockedCommands == nil {
				blockedCommands = []string{}
			}
			blockedAgents := a.Cfg().BlockedProjectAgents()
			if blockedAgents == nil {
				blockedAgents = []string{}
			}
			blockedVerification := a.Cfg().BlockedProjectVerificationOverrides()
			if blockedVerification == nil {
				blockedVerification = []string{}
			}
			if asJSON {
				return printJSON(out, map[string]any{
					"config":                         redacted,
					"sources":                        a.Sources(),
					"blocked_project_commands":       blockedCommands,
					"blocked_project_agents":         blockedAgents,
					"project_verification_overrides": blockedVerification,
				})
			}
			data, err := yaml.Marshal(redacted)
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "# effective configuration (secrets masked)\n%s\n", data)
			fmt.Fprintln(out, "sources:")
			for _, s := range a.Sources() {
				fmt.Fprintf(out, "  - %s\n", s)
			}
			if len(blockedCommands) > 0 || len(blockedAgents) > 0 || len(blockedVerification) > 0 {
				fmt.Fprintln(out, "blocked without global trust (project layer cannot authorize itself):")
				for _, name := range blockedCommands {
					fmt.Fprintf(out, "  - verification command %q: set verification.trust_project_commands: true in the global user configuration\n", name)
				}
				for _, name := range blockedAgents {
					fmt.Fprintf(out, "  - agent %q: set agent.trust_project_agents: true in the global user configuration\n", name)
				}
				for _, field := range blockedVerification {
					fmt.Fprintf(out, "  - verification field %q: trusted baseline kept; additive checks (if any) still run\n", field)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func newSkillsCmd(a *app.App, out, errOut io.Writer) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "skills",
		Short: "Discover the skills available from gstack",
		RunE: func(cmd *cobra.Command, args []string) error {
			inst, err := a.Gstack()
			if err != nil {
				fmt.Fprintln(errOut, "hint: install gstack or set gstack.path in the configuration")
				return err
			}
			skills, issues, err := a.Skills()
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(out, map[string]any{
					"provider":     "gstack",
					"installation": inst,
					"skills":       skills,
					"issues":       issues,
				})
			}
			fmt.Fprintf(out, "gstack v%s at %s — %d skills\n\n", orDashStr(inst.Version), inst.Root, len(skills))
			for _, s := range skills {
				fmt.Fprintf(out, "  %-24s %-8s %s\n", s.Name, s.Version, s.Path)
			}
			for _, is := range issues {
				fmt.Fprintf(errOut, "warning: %s: %s\n", is.Path, is.Reason)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func orDashStr(s string) string {
	if s == "" {
		return "?"
	}
	return s
}

// findStepCheck returns the deterministic check attached to a criterion.
func findStepCheck(step workflow.Step, criterion string) *workflow.Check {
	for i := range step.Checks {
		if step.Checks[i].Criterion == criterion {
			return &step.Checks[i]
		}
	}
	return nil
}

type teamSkill struct {
	Name      string `json:"name"`
	Available bool   `json:"available"`
}

type teamDepartment struct {
	ID      string      `json:"id"`
	Name    string      `json:"name"`
	Summary string      `json:"summary"`
	Skills  []teamSkill `json:"skills,omitempty"`
}

func newTeamCmd(a *app.App, out io.Writer) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "team",
		Short: "Show the organization of the agency",
		RunE: func(cmd *cobra.Command, args []string) error {
			available := map[string]bool{}
			if skills, _, err := a.Skills(); err == nil {
				for _, s := range skills {
					available[s.Name] = true
				}
			}
			var team []teamDepartment
			for _, d := range department.All() {
				td := teamDepartment{ID: d.ID, Name: d.Name, Summary: d.Summary}
				for _, sk := range d.Skills {
					td.Skills = append(td.Skills, teamSkill{Name: sk, Available: available[sk]})
				}
				team = append(team, td)
			}
			if asJSON {
				return printJSON(out, map[string]any{"departments": team})
			}
			for _, td := range team {
				fmt.Fprintf(out, "%s (%s)\n", td.Name, td.ID)
				fmt.Fprintf(out, "  %s\n", td.Summary)
				if len(td.Skills) > 0 {
					parts := make([]string, 0, len(td.Skills))
					for _, sk := range td.Skills {
						mark := "·"
						if sk.Available {
							mark = "✓"
						}
						parts = append(parts, fmt.Sprintf("%s %s", mark, sk.Name))
					}
					fmt.Fprintf(out, "  skills: %s\n", strings.Join(parts, "  "))
				}
			}
			fmt.Fprintln(out, "\n· suggested skill not found in the current gstack installation")
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func newWorkflowsCmd(a *app.App, out io.Writer) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "workflows",
		Short: "Show the available workflows",
		RunE: func(cmd *cobra.Command, args []string) error {
			def := workflow.Standard()
			note := "these are the canonical lifecycle steps; `obelix workflow list` shows the runnable declarative definitions"
			if asJSON {
				return printJSON(out, map[string]any{"workflows": []workflow.Definition{def}, "note": note})
			}
			fmt.Fprintf(out, "workflow %q — %d steps\n\n", def.Name, len(def.Steps))
			for i, s := range def.Steps {
				fmt.Fprintf(out, "  %d. %s — department: %s, skill: %s, deliverable: %s", i+1, s.State, s.Department, orDashStr(s.Skill), orDashStr(s.Deliverable))
				if s.RequireApproval {
					fmt.Fprint(out, " [approval required]")
				}
				if len(s.Upstream) > 0 {
					fmt.Fprintf(out, " [upstream: %s]", strings.Join(s.Upstream, ", "))
				}
				fmt.Fprintln(out)
				if len(s.ExitCriteria) > 0 {
					fmt.Fprintf(out, "     exit criteria:\n")
					for _, c := range s.ExitCriteria {
						fmt.Fprintf(out, "       - %s", c)
						if chk := findStepCheck(s, c); chk != nil {
							fmt.Fprintf(out, " [checked: %s artifact %q", chk.Kind, chk.Artifact)
							if len(chk.Contains) > 0 {
								fmt.Fprintf(out, ", must contain: %s", strings.Join(chk.Contains, ", "))
							}
							fmt.Fprint(out, "]")
						} else {
							fmt.Fprint(out, " [human approval]")
						}
						fmt.Fprintln(out)
					}
				}
			}
			fmt.Fprintf(out, "\n%s\n", note)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}
