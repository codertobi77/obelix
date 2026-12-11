package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/obelix-agency/obelix/internal/app"
	"github.com/obelix-agency/obelix/internal/config"
	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/storage"
	"github.com/obelix-agency/obelix/internal/verify"
	"github.com/obelix-agency/obelix/internal/workspace"
	"github.com/spf13/cobra"
)

// newVerifyCmd groups the controlled verification runtime. A check is
// evidence: a required failure blocks a transition and can never be
// promoted by an approval.
func newVerifyCmd(a *app.App, out, errOut io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "verify",
		Short: "Inspect and run the controlled verification checks",
	}
	cmd.AddCommand(
		newVerifyListCmd(a, out),
		newVerifyCheckersCmd(a, out),
		newVerifyShowCmd(a, out),
		newVerifyRunCmd(a, out),
	)
	return cmd
}

func newVerifyListCmd(a *app.App, out io.Writer) *cobra.Command {
	var runID string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the verification campaigns of the active project or one run",
		RunE: func(cmd *cobra.Command, args []string) error {
			proj, err := currentProject(a)
			if err != nil {
				return err
			}
			db, err := a.DB()
			if err != nil {
				return err
			}
			var runs []storage.VerificationRun
			if runID != "" {
				all, err := db.ListRunVerifications(runID)
				if err != nil {
					return err
				}
				for _, v := range all {
					if v.ProjectID == proj.ID {
						runs = append(runs, v)
					}
				}
			} else if runs, err = db.ListProjectVerifications(proj.ID); err != nil {
				return err
			}
			if asJSON {
				return printJSON(out, map[string]any{"verifications": runs})
			}
			if len(runs) == 0 {
				fmt.Fprintln(out, "no verification recorded")
				return nil
			}
			for _, v := range runs {
				fmt.Fprintf(out, "%s  %-18s %-8s %d checks, %d required failed  %s\n",
					v.ID, v.Step, v.Status, v.Checks, v.RequiredFailed, v.CreatedAt)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&runID, "run", "", "only the verifications of this run")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit JSON")
	return cmd
}

func newVerifyCheckersCmd(a *app.App, out io.Writer) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "checkers",
		Short: "List the available checkers and named commands",
		RunE: func(cmd *cobra.Command, args []string) error {
			registry := verify.Builtins()
			var builtins []map[string]string
			for _, checker := range registry.List() {
				builtins = append(builtins, map[string]string{
					"type": checker.Type(), "description": checker.Description(),
				})
			}
			var commands []map[string]any
			for _, cmd := range a.Cfg().VerificationCommands(a.Cwd) {
				commands = append(commands, map[string]any{
					"name":        cmd.Name,
					"description": cmd.Description,
					"executable":  cmd.Executable,
					"arguments":   cmd.Arguments,
					"directory":   cmd.WorkingDirectory,
				})
			}
			if asJSON {
				return printJSON(out, map[string]any{"checkers": builtins, "commands": commands})
			}
			fmt.Fprintln(out, "checkers:")
			for _, c := range builtins {
				fmt.Fprintf(out, "  %-14s %s\n", c["type"], c["description"])
			}
			fmt.Fprintln(out, "named commands:")
			if len(commands) == 0 {
				fmt.Fprintln(out, "  none declared")
				return nil
			}
			for _, c := range commands {
				fmt.Fprintf(out, "  %-14s %s %s\n", c["name"], c["executable"], strings.Join(toStrings(c["arguments"]), " "))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit JSON")
	return cmd
}

func toStrings(v any) []string {
	switch typed := v.(type) {
	case []string:
		return typed
	case nil:
		return nil
	}
	return nil
}

func newVerifyShowCmd(a *app.App, out io.Writer) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "show <verification>",
		Short: "Show one verification campaign and its checker results",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			proj, err := currentProject(a)
			if err != nil {
				return err
			}
			db, err := a.DB()
			if err != nil {
				return err
			}
			run, err := db.GetVerificationRun(args[0])
			if err != nil || run.ProjectID != proj.ID {
				return fmt.Errorf("verification %q not found in project %q", args[0], proj.Name)
			}
			results, err := db.ListCheckerResults(run.ID)
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(out, map[string]any{"verification": run, "results": results})
			}
			fmt.Fprintf(out, "verification:     %s\n", run.ID)
			fmt.Fprintf(out, "run:              %s\n", run.RunID)
			fmt.Fprintf(out, "step:             %s\n", run.Step)
			fmt.Fprintf(out, "change set:       %s\n", run.ChangeSetID)
			fmt.Fprintf(out, "status:           %s\n", run.Status)
			fmt.Fprintf(out, "checks:           %d\n", run.Checks)
			fmt.Fprintf(out, "required failed:  %d\n", run.RequiredFailed)
			fmt.Fprintf(out, "created:          %s\n", run.CreatedAt)
			if len(results) == 0 {
				fmt.Fprintln(out, "no checker result recorded")
				return nil
			}
			fmt.Fprintln(out, "checks:")
			for _, r := range results {
				required := ""
				if r.Required {
					required = " [required]"
				}
				fmt.Fprintf(out, "  %-10s %-14s %-8s%s %s\n", r.CheckID, r.Type, r.Status, required, r.Summary)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit JSON")
	return cmd
}

func newVerifyRunCmd(a *app.App, out io.Writer) *cobra.Command {
	var changeSetID string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "run <step>",
		Short: "Run the configured verification suite of a step now",
		Long: "Run the configured verification suite of a step now.\n\n" +
			"The command is evidence only: it never advances a run and never\n" +
			"promotes a failure. Pass --change-set to bind the isolated workspace\n" +
			"and changed files captured for that attempt.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			proj, err := currentProject(a)
			if err != nil {
				return err
			}
			db, err := a.DB()
			if err != nil {
				return err
			}
			step := strings.TrimSpace(args[0])
			if step == "" {
				return errors.New("a step name is required")
			}
			engine := verify.New(db, core.SystemClock())
			checks := verify.ChecksForStep(a.Cfg(), engine.Registry, proj.RootPath, step)
			if len(checks) == 0 {
				return fmt.Errorf("no verification is configured for step %q (see verification.auto)", step)
			}
			in := verify.Input{
				Project:     proj,
				Step:        step,
				ProjectRoot: proj.RootPath,
				Cfg:         a.Cfg(),
			}
			if changeSetID != "" {
				cs, err := ownedChangeSet(db, proj, changeSetID)
				if err != nil {
					return err
				}
				snap, err := db.GetWorkspaceSnapshot(cs.WorkspaceID)
				if err != nil {
					return err
				}
				files, err := db.ListChangedFiles(cs.ID)
				if err != nil {
					return err
				}
				in.ChangeSetID = cs.ID
				in.ChangeSet = verify.ChangeSetFromStoredWithBaseline(&cs, files, snap.Mode, snap.InventoryHash)
				in.ChangeSetHash = verify.FingerprintChangeSet(&cs, files)
				in.DevelopmentAttemptID = cs.AttemptID
				in.Phase = storage.VerificationPhaseManual
				in.WorkspacePath = snap.Path
				in.WorkspaceMode = snap.Mode
				in.Files = files
			}
			// Same ordering discipline as the lifecycle suites: execute
			// without persisting, verify that the trees a command could
			// mutate are unchanged, and only then record the campaign.
			// A manual campaign can never satisfy a lifecycle gate, but
			// it must still not certify a tree its own commands changed.
			wsMgr := a.Workspaces()
			var beforeWS, beforeProj *workspace.Snapshot
			if in.WorkspacePath != "" {
				snap, err := wsMgr.SnapshotTree(in.WorkspacePath)
				if err != nil {
					return fmt.Errorf("snapshot workspace: %w", err)
				}
				beforeWS = &snap
			}
			if in.ProjectRoot != "" && in.ProjectRoot != in.WorkspacePath && manualSuiteUsesProjectDir(a.Cfg(), in, checks) {
				snap, err := wsMgr.SnapshotTree(in.ProjectRoot)
				if err != nil {
					return fmt.Errorf("snapshot project: %w", err)
				}
				beforeProj = &snap
			}
			report, err := engine.Execute(cmd.Context(), in, checks)
			if err != nil {
				return err
			}
			if mutated, merr := manualTreesMutated(wsMgr, in, beforeWS, beforeProj); merr != nil {
				return merr
			} else if mutated != "" {
				report.AddResult(verify.Result{
					CheckID: "workspace_immutability", Type: "integrity", Required: true,
					Status: verify.Failed, Summary: "tree changed during verification",
					Error: mutated,
				})
			}
			if err := engine.Persist(in, report); err != nil {
				return err
			}
			if asJSON {
				if err := printJSON(out, report); err != nil {
					return err
				}
			} else {
				fmt.Fprint(out, report.Markdown(step))
			}
			if !report.Passed() {
				return fmt.Errorf("verification failed: %d required check(s) did not pass", report.RequiredFailed)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&changeSetID, "change-set", "", "bind the workspace and files of this change set")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit JSON")
	return cmd
}

// manualSuiteUsesProjectDir reports whether any command in the suite
// effectively runs in the project root: an explicit project working
// directory, or the empty default when no workspace was captured.
func manualSuiteUsesProjectDir(cfg *config.Config, in verify.Input, checks []verify.Check) bool {
	if cfg == nil {
		return false
	}
	for _, c := range checks {
		if c.Type != "command" {
			continue
		}
		name, _ := c.Params["name"].(string)
		cmd, ok := cfg.VerificationCommand(in.ProjectRoot, name)
		if !ok {
			continue
		}
		if cmd.WorkingDirectory == "project" || (cmd.WorkingDirectory == "" && in.WorkspacePath == "") {
			return true
		}
	}
	return false
}

// manualTreesMutated re-inventories the snapshotted trees and reports
// the first mutation, or "" when every tree is unchanged.
func manualTreesMutated(mgr *workspace.Manager, in verify.Input, beforeWS, beforeProj *workspace.Snapshot) (string, error) {
	if beforeWS != nil {
		after, err := mgr.SnapshotTree(in.WorkspacePath)
		if err != nil {
			return "", fmt.Errorf("re-snapshot workspace: %w", err)
		}
		if after.Hash() != beforeWS.Hash() {
			return "workspace tree changed during verification", nil
		}
	}
	if beforeProj != nil {
		after, err := mgr.SnapshotTree(in.ProjectRoot)
		if err != nil {
			return "", fmt.Errorf("re-snapshot project: %w", err)
		}
		if after.Hash() != beforeProj.Hash() {
			return "project tree changed during verification", nil
		}
	}
	return "", nil
}
