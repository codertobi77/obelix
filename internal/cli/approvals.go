package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/obelix-agency/obelix/internal/app"
	"github.com/obelix-agency/obelix/internal/approval"
	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/orchestration"
	"github.com/obelix-agency/obelix/internal/project"
	"github.com/obelix-agency/obelix/internal/storage"
	"github.com/spf13/cobra"
)

// newApprovalsCmd groups the human validation commands.
func newApprovalsCmd(a *app.App, out, errOut io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "approvals",
		Short: "List, inspect and decide human validations",
	}
	cmd.AddCommand(
		newApprovalsListCmd(a, out),
		newApprovalsShowCmd(a, out, errOut),
		newApprovalsDecideCmd(a, out, errOut, true),
		newApprovalsDecideCmd(a, out, errOut, false),
	)
	return cmd
}

func newApprovalsListCmd(a *app.App, out io.Writer) *cobra.Command {
	var pendingOnly bool
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the approvals of the active project",
		RunE: func(cmd *cobra.Command, args []string) error {
			db, err := a.DB()
			if err != nil {
				return err
			}
			// Approvals are project-scoped: without an active project the
			// command fails closed instead of listing every project's
			// approvals (ListApprovals treats an empty project as "all").
			proj, err := project.New(db, core.SystemClock()).Current(a.Cwd)
			if err != nil {
				return err
			}
			approvals, err := db.ListApprovals(proj.ID)
			if err != nil {
				return err
			}
			if pendingOnly {
				var filtered []storage.Approval
				for _, ap := range approvals {
					if ap.Status == approval.StatusPending {
						filtered = append(filtered, ap)
					}
				}
				approvals = filtered
			}
			if asJSON {
				return printJSON(out, map[string]any{"approvals": approvals})
			}
			if len(approvals) == 0 {
				if pendingOnly {
					fmt.Fprintln(out, "no pending approval")
				} else {
					fmt.Fprintln(out, "no approval recorded")
				}
				return nil
			}
			for _, ap := range approvals {
				fmt.Fprintf(out, "%s  %-14s %-8s %s\n", ap.ID, ap.Kind, ap.Status, ap.Subject)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&pendingOnly, "pending", false, "only pending approvals")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func newApprovalsShowCmd(a *app.App, out, errOut io.Writer) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "show <approval-id>",
		Short: "Show an approval with its criteria, checks and evidence",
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
			// An approval from another project is reported exactly like a
			// missing one: inspection must not reveal foreign records.
			ap, err := db.GetApprovalForProject(proj.ID, strings.TrimSpace(args[0]))
			if err != nil {
				return err
			}
			payload := map[string]any{"approval": ap}
			var evidenceRows []evidenceView
			if ap.RunID != "" {
				run, err := db.GetRunForProject(proj.ID, ap.RunID)
				if err != nil {
					return err
				}
				payload["run"] = run
				// Show the evidence of the step this approval validates,
				// even after the workflow moved on. Approvals created
				// before the step column existed fall back to the run's
				// current state.
				step := ap.Step
				if step == "" {
					step = run.CurrentState
				}
				rows, err := db.ListEvidence(ap.RunID, step)
				if err != nil {
					return err
				}
				for _, e := range rows {
					evidenceRows = append(evidenceRows, evidenceView{
						Criterion: e.Criterion, Mechanism: e.Mechanism,
						Status: e.Status, Detail: e.Detail,
					})
				}
				payload["evidence"] = evidenceRows
			}
			if asJSON {
				return printJSON(out, payload)
			}
			fmt.Fprintf(out, "approval %s\n", ap.ID)
			fmt.Fprintf(out, "kind:     %s\nstatus:   %s\nsubject:  %s\n", ap.Kind, ap.Status, ap.Subject)
			if ap.Reason != "" {
				fmt.Fprintf(out, "reason:   %s\n", ap.Reason)
			}
			if ap.DecidedAt != "" {
				fmt.Fprintf(out, "decided:  %s by %s", ap.Status, ap.DecidedBy)
				if ap.Note != "" {
					fmt.Fprintf(out, " — %s", ap.Note)
				}
				fmt.Fprintln(out)
			}
			if len(evidenceRows) > 0 {
				fmt.Fprintln(out, "\ncriteria and evidence:")
				for _, e := range evidenceRows {
					fmt.Fprintf(out, "  %-32s %-16s %-21s %s\n", e.Criterion, e.Mechanism, e.Status, e.Detail)
				}
				if ap.Status == approval.StatusPending {
					fmt.Fprintf(out, "\ndecide with: `obelix approvals approve|reject %s`\n", ap.ID)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func newApprovalsDecideCmd(a *app.App, out, errOut io.Writer, approve bool) *cobra.Command {
	use, short := "approve", "Approve a pending validation"
	if !approve {
		use, short = "reject", "Reject a pending validation and request a revision"
	}
	var by string
	var note string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   use + " <approval-id>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			decisionBy := by
			if decisionBy == "" {
				decisionBy = currentUserName()
			}
			db, err := a.DB()
			if err != nil {
				return err
			}
			proj, err := project.New(db, core.SystemClock()).Current(a.Cwd)
			if err != nil {
				return err
			}
			// A decision is a project-scoped mutation: a foreign approval
			// is reported as missing and nothing is written.
			ap, err := db.GetApprovalForProject(proj.ID, strings.TrimSpace(args[0]))
			if err != nil {
				return err
			}

			var runState *storage.WorkflowRun
			if ap.RunID != "" {
				// Workflow step approval: the decision and its effects on
				// the workflow commit in one transaction inside the engine.
				engine := orchestration.New(orchestration.Deps{
					Store:  db,
					Cfg:    a.Cfg(),
					Agent:  a.ActiveAgent,
					Skills: a.Skills,
					Clock:  core.SystemClock(),
				})
				updated, err := engine.OnApprovalDecided(proj.ID, ap.ID, approve, decisionBy, note)
				if err != nil {
					return err
				}
				runState = updated
			} else {
				// Policy approval outside any run: the decision is traced
				// on its own.
				svc := approval.New(db, a.Cfg().Execution.RequireApprovalFor, core.SystemClock())
				decided, err := svc.Decide(proj.ID, ap.ID, approve, decisionBy, note)
				if err != nil {
					return err
				}
				ap = decided
			}

			if asJSON {
				return printJSON(out, map[string]any{"approval": ap, "run": runState})
			}
			verb := "approved"
			if !approve {
				verb = "rejected"
			}
			fmt.Fprintf(out, "approval %s %s by %s\n", ap.ID, verb, decisionBy)
			if !approve && note != "" {
				fmt.Fprintf(out, "revision feedback recorded: %s\n", note)
			}
			if runState != nil {
				fmt.Fprintf(out, "run %s — %s (%s)\n", runState.ID, runState.CurrentState, runState.Status)
				switch runState.Status {
				case "pending":
					fmt.Fprintln(out, "next step queued: `obelix run resume "+runState.ID+"`")
				case "completed":
					fmt.Fprintln(out, "workflow completed")
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&by, "by", "", fmt.Sprintf("who decides (default: %s)", currentUserName()))
	cmd.Flags().StringVar(&note, "note", "", "decision note; on rejection it becomes the revision feedback")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

// evidenceView is a small display projection of persisted evidence.
type evidenceView struct {
	Criterion string `json:"criterion"`
	Mechanism string `json:"mechanism"`
	Status    string `json:"status"`
	Detail    string `json:"detail"`
}
