package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os/user"
	"path/filepath"
	"strings"

	"context"

	"github.com/obelix-agency/obelix/internal/app"
	"github.com/obelix-agency/obelix/internal/artifact"
	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/orchestration"
	"github.com/obelix-agency/obelix/internal/project"
	"github.com/obelix-agency/obelix/internal/storage"
	"github.com/obelix-agency/obelix/internal/verify"
	"github.com/spf13/cobra"
)

// newRunCmd groups the workflow run commands.
func newRunCmd(a *app.App, out, errOut io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Start, inspect, resume and cancel workflow runs",
	}
	cmd.AddCommand(
		newRunStartCmd(a, out, errOut),
		newRunListCmd(a, out),
		newRunShowCmd(a, out, errOut),
		newRunResumeCmd(a, out, errOut),
		newRunCancelCmd(a, out, errOut),
	)
	return cmd
}

// orchestrationEnv gathers what run commands need: the active project and
// the engine wired to the configured agent and discovered skills.
type orchestrationEnv struct {
	engine *orchestration.Engine
	proj   *storage.Project
}

func buildOrchestration(ctx context.Context, a *app.App) (*orchestrationEnv, error) {
	db, err := a.DB()
	if err != nil {
		return nil, err
	}
	svc := project.New(db, core.SystemClock())
	proj, err := svc.Current(a.Cwd)
	if err != nil {
		return nil, err
	}
	engine := orchestration.New(orchestration.Deps{
		Store:     db,
		Cfg:       a.Cfg(),
		Agent:     a.ActiveAgent,
		Skills:    a.Skills,
		Projects:  svc,
		Artifacts: artifact.New(db, core.SystemClock()),
		Clock:     core.SystemClock(),
		Registry:  workflowRegistry(a),
		Runtime:   a.AgentRuntime,
		// Captured agent output stays outside the project, in the global
		// workspace, so a worktree snapshot never swallows it.
		AttemptsDir: filepath.Join(a.Home, "attempts"),
		Workspaces:  a.Workspaces(),
		Verifier:    verify.New(db, core.SystemClock()),
	})
	if ctx != nil {
		engine.SetContext(ctx)
	}
	return &orchestrationEnv{engine: engine, proj: proj}, nil
}

// runOptionsView mirrors the persisted run options for display.
type runOptionsView struct {
	NoSkill bool   `json:"no_skill"`
	Goal    string `json:"goal"`
}

func parseRunOptionsForDisplay(raw string) runOptionsView {
	var v runOptionsView
	_ = json.Unmarshal([]byte(raw), &v)
	return v
}

func newRunStartCmd(a *app.App, out, errOut io.Writer) *cobra.Command {
	var goal string
	var noSkill bool
	var asJSON bool
	var workflowRef string
	var trustWorkflow bool
	cmd := &cobra.Command{
		Use:   "start [step]",
		Short: "Start a workflow run and execute its first step",
		Long: "Start a workflow run and execute its first step.\n\n" +
			"The historical form `obelix run start discovery` keeps running the default\n" +
			"workflow. `--workflow <id[@version]>` selects any declared workflow, e.g.\n" +
			"`obelix run start --workflow product-discovery --goal \"...\"`.\n\n" +
			"A workflow from the user or project library is untrusted data: it can\n" +
			"influence the agent mission. Review the file first, then pass\n" +
			"`--trust-workflow` to run it.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			legacyStep := ""
			if len(args) == 1 {
				legacyStep = strings.TrimSpace(args[0])
			}
			if legacyStep != "" && legacyStep != "discovery" {
				return fmt.Errorf("unknown step %q: the legacy form only accepts \"discovery\"; use `obelix run start --workflow %s` to run a declared workflow", legacyStep, legacyStep)
			}
			if legacyStep != "" && workflowRef != "" {
				return fmt.Errorf("give either the legacy `run start discovery` form or --workflow, not both")
			}
			env, err := buildOrchestration(cmd.Context(), a)
			if err != nil {
				return err
			}
			run, err := env.engine.StartWorkflow(env.proj, orchestration.StartOptions{
				Ref:             strings.TrimSpace(workflowRef),
				Goal:            goal,
				NoSkill:         noSkill,
				TrustNonBuiltin: trustWorkflow,
			})
			if err != nil {
				return hintWorkflow(err, errOut)
			}
			return printRun(out, run, asJSON)
		},
	}
	cmd.Flags().StringVar(&goal, "goal", "", "objective of the mission, handed to the agent in the context")
	cmd.Flags().StringVar(&workflowRef, "workflow", "", "declared workflow to run (id or id@version); default: the built-in lifecycle slice")
	cmd.Flags().BoolVar(&trustWorkflow, "trust-workflow", false, "reviewed and trust a user/project workflow definition, which may influence the agent")
	cmd.Flags().BoolVar(&noSkill, "no-skill", false, "run on the department role alone when the suggested skill is unavailable")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func newRunResumeCmd(a *app.App, out, errOut io.Writer) *cobra.Command {
	var noSkill bool
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "resume <run-id>",
		Short: "Execute the next step of a run, or recover an interrupted one",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			env, err := buildOrchestration(cmd.Context(), a)
			if err != nil {
				return err
			}
			run, err := env.engine.Resume(env.proj, strings.TrimSpace(args[0]), noSkill)
			if err != nil {
				return hintSkill(err, errOut)
			}
			return printRun(out, run, asJSON)
		},
	}
	cmd.Flags().BoolVar(&noSkill, "no-skill", false, "run on the department role alone when the suggested skill is unavailable")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func newRunCancelCmd(a *app.App, out, errOut io.Writer) *cobra.Command {
	return &cobra.Command{
		Use:   "cancel <run-id>",
		Short: "Cancel a run that is not executing",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			env, err := buildOrchestration(cmd.Context(), a)
			if err != nil {
				return err
			}
			if err := env.engine.Cancel(env.proj.ID, strings.TrimSpace(args[0]), currentUserName()); err != nil {
				return err
			}
			fmt.Fprintf(out, "run %s cancelled\n", strings.TrimSpace(args[0]))
			return nil
		},
	}
}

func newRunListCmd(a *app.App, out io.Writer) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the workflow runs of the active project",
		RunE: func(cmd *cobra.Command, args []string) error {
			db, err := a.DB()
			if err != nil {
				return err
			}
			proj, err := project.New(db, core.SystemClock()).Current(a.Cwd)
			if err != nil {
				return err
			}
			runs, err := db.ListRuns(proj.ID)
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(out, map[string]any{"runs": runs})
			}
			if len(runs) == 0 {
				fmt.Fprintln(out, "no workflow run yet: `obelix run start discovery`")
				return nil
			}
			for _, r := range runs {
				fmt.Fprintf(out, "%s  %-18s %-18s %s\n", r.ID, r.CurrentState, r.Status, r.StartedAt)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func newRunShowCmd(a *app.App, out, errOut io.Writer) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "show <run-id>",
		Short: "Show a run: state, tasks, artifacts, approvals and evidence",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			db, err := a.DB()
			if err != nil {
				return err
			}
			proj, err := project.New(db, core.SystemClock()).Current(a.Cwd)
			if err != nil {
				return err
			}
			// A run from another project is reported exactly like a
			// missing one: inspection must not reveal foreign records.
			run, err := db.GetRunForProject(proj.ID, strings.TrimSpace(args[0]))
			if err != nil {
				return err
			}
			tasks, err := db.ListTasks(run.ID)
			if err != nil {
				return err
			}
			evidences, err := db.ListEvidence(run.ID, "")
			if err != nil {
				return err
			}
			allApprovals, err := db.ListApprovals(run.ProjectID)
			if err != nil {
				return err
			}
			var runApprovals []storage.Approval
			for _, ap := range allApprovals {
				if ap.RunID == run.ID {
					runApprovals = append(runApprovals, ap)
				}
			}
			allArtifacts, err := db.ListArtifacts(run.ProjectID)
			if err != nil {
				return err
			}
			var runArtifacts []storage.Artifact
			for _, art := range allArtifacts {
				if art.RunID == run.ID {
					runArtifacts = append(runArtifacts, art)
				}
			}
			payload := map[string]any{
				"run": run, "tasks": tasks, "evidence": evidences,
				"approvals": runApprovals, "artifacts": runArtifacts,
			}
			if asJSON {
				return printJSON(out, payload)
			}
			fmt.Fprintf(out, "run %s — %s at %s (%s)\n", run.ID, run.CurrentState, run.Status, run.UpdatedAt)
			opts := parseRunOptionsForDisplay(run.Options)
			if opts.Goal != "" {
				fmt.Fprintf(out, "goal:     %s\n", opts.Goal)
			}
			if run.Error != "" {
				fmt.Fprintf(out, "error:    %s\n", run.Error)
			}
			if run.Feedback != "" {
				fmt.Fprintf(out, "feedback: %s\n", run.Feedback)
			}
			if opts.NoSkill {
				fmt.Fprintln(out, "skill:    none (--no-skill)")
			}
			fmt.Fprintln(out, "\ntasks:")
			for _, t := range tasks {
				fmt.Fprintf(out, "  %-16s %-12s %s\n", t.Step, t.Status, t.Title)
			}
			if len(evidences) > 0 {
				fmt.Fprintln(out, "\nevidence:")
				for _, e := range evidences {
					fmt.Fprintf(out, "  %-32s %-21s %s\n", e.Criterion, e.Status, e.Detail)
				}
			}
			if len(runArtifacts) > 0 {
				fmt.Fprintln(out, "\nartifacts:")
				for _, art := range runArtifacts {
					fmt.Fprintf(out, "  %-14s %s\n", art.Kind, art.Path)
				}
			}
			if len(runApprovals) > 0 {
				fmt.Fprintln(out, "\napprovals:")
				for _, ap := range runApprovals {
					fmt.Fprintf(out, "  %s  %-8s %s\n", ap.ID, ap.Status, ap.Subject)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func printRun(out io.Writer, run *storage.WorkflowRun, asJSON bool) error {
	if asJSON {
		return printJSON(out, run)
	}
	fmt.Fprintf(out, "run %s — %s at %s (%s)\n", run.ID, run.CurrentState, run.Status, run.UpdatedAt)
	switch run.Status {
	case storage.RunAwaitingApproval:
		fmt.Fprintln(out, "a human validation is pending: `obelix approvals list`")
	case storage.RunFailed:
		fmt.Fprintf(out, "error: %s\n", run.Error)
		if run.Feedback != "" {
			fmt.Fprintf(out, "feedback: %s\n", run.Feedback)
		}
	case storage.RunCompleted:
		fmt.Fprintln(out, "workflow completed")
	}
	return nil
}

func hintSkill(err error, errOut io.Writer) error {
	if strings.Contains(err.Error(), "unavailable") {
		fmt.Fprintln(errOut, "hint: install gstack, fix gstack.path, or pass --no-skill to run on the department role alone")
	}
	return err
}

// hintWorkflow adds actionable context to definition resolution errors
// (unknown workflow, ambiguity, invalid file) without hiding the cause.
func hintWorkflow(err error, errOut io.Writer) error {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "workflow not found"):
		fmt.Fprintln(errOut, "hint: run `obelix workflow list` to see the available workflows")
	case strings.Contains(msg, "defined in multiple sources"):
		fmt.Fprintln(errOut, "hint: disambiguate with --workflow <id>@<version> and a unique id, or rename one definition")
	case strings.Contains(msg, "invalid"):
		fmt.Fprintln(errOut, "hint: run `obelix workflow validate <path>` to see every violation")
	case strings.Contains(msg, "--trust-workflow"):
		fmt.Fprintln(errOut, "hint: review the file with `obelix workflow show <id> --raw`, then pass --trust-workflow")
	}
	return hintSkill(err, errOut)
}

func currentUserName() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return "unknown"
}
