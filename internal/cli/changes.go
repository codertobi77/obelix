package cli

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/obelix-agency/obelix/internal/app"
	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/project"
	"github.com/obelix-agency/obelix/internal/storage"
	"github.com/obelix-agency/obelix/internal/workspace"
	"github.com/spf13/cobra"
)

// newChangesCmd groups the change-set commands. A change set is the
// authoritative record of what an attempt changed; it is never merged,
// committed or pushed automatically.
func newChangesCmd(a *app.App, out, errOut io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "changes",
		Short: "Inspect, verify and export the changes an attempt produced",
	}
	cmd.AddCommand(
		newChangesListCmd(a, out),
		newChangesShowCmd(a, out),
		newChangesVerifyCmd(a, out),
		newChangesExportCmd(a, out),
	)
	return cmd
}

func currentProject(a *app.App) (*storage.Project, error) {
	db, err := a.DB()
	if err != nil {
		return nil, err
	}
	return project.New(db, core.SystemClock()).Current(a.Cwd)
}

func newChangesListCmd(a *app.App, out io.Writer) *cobra.Command {
	var runID string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the change sets of the active project or of one run",
		RunE: func(cmd *cobra.Command, args []string) error {
			proj, err := currentProject(a)
			if err != nil {
				return err
			}
			db, err := a.DB()
			if err != nil {
				return err
			}
			var sets []storage.ChangeSet
			if runID != "" {
				all, err := db.ListRunChangeSets(runID)
				if err != nil {
					return err
				}
				for _, c := range all {
					if c.ProjectID == proj.ID {
						sets = append(sets, c)
					}
				}
			} else {
				if sets, err = db.ListProjectChangeSets(proj.ID); err != nil {
					return err
				}
			}
			if asJSON {
				return printJSON(out, map[string]any{"change_sets": sets})
			}
			if len(sets) == 0 {
				fmt.Fprintln(out, "no change set recorded")
				return nil
			}
			for _, c := range sets {
				fmt.Fprintf(out, "%s  %-18s %-9s +%d ~%d -%d >%d  %s\n",
					c.ID, c.Step, c.Status,
					c.FilesAdded, c.FilesModified, c.FilesDeleted, c.FilesRenamed,
					c.CreatedAt)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&runID, "run", "", "only the change sets of this run")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit JSON")
	return cmd
}

func newChangesShowCmd(a *app.App, out io.Writer) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "show <change-set>",
		Short: "Show one change set and its changed files",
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
			cs, err := ownedChangeSet(db, proj, args[0])
			if err != nil {
				return err
			}
			files, err := db.ListChangedFiles(cs.ID)
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(out, map[string]any{"change_set": cs, "files": files})
			}
			fmt.Fprintf(out, "change set:   %s\n", cs.ID)
			fmt.Fprintf(out, "run:          %s\n", cs.RunID)
			fmt.Fprintf(out, "step:         %s\n", cs.Step)
			fmt.Fprintf(out, "agent:        %s\n", cs.AgentID)
			fmt.Fprintf(out, "workspace:    %s\n", cs.WorkspaceID)
			fmt.Fprintf(out, "status:       %s\n", cs.Status)
			fmt.Fprintf(out, "files:        +%d ~%d -%d >%d\n", cs.FilesAdded, cs.FilesModified, cs.FilesDeleted, cs.FilesRenamed)
			fmt.Fprintf(out, "patch sha256: %s\n", cs.PatchSHA256)
			fmt.Fprintf(out, "created:      %s\n", cs.CreatedAt)
			if len(files) == 0 {
				fmt.Fprintln(out, "no file changed")
				return nil
			}
			fmt.Fprintln(out, "changed files:")
			for _, f := range files {
				line := fmt.Sprintf("  %-9s %s", f.Status, f.Path)
				if f.PreviousPath != "" {
					line += " (from " + f.PreviousPath + ")"
				}
				if f.Binary {
					line += " [binary]"
				}
				if f.Note != "" {
					line += " (" + f.Note + ")"
				}
				fmt.Fprintln(out, line)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit JSON")
	return cmd
}

func newChangesVerifyCmd(a *app.App, out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "verify <change-set>",
		Short: "Verify the captured files still match the workspace",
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
			cs, err := ownedChangeSet(db, proj, args[0])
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
			if err := a.Workspaces().Verify(snap.Path, files); err != nil {
				if serr := db.SetChangeSetStatus(cs.ID, storage.ChangeSetFailed); serr != nil {
					return fmt.Errorf("change set %s failed verification: %w (recording the failed status also failed: %v)", cs.ID, err, serr)
				}
				return fmt.Errorf("change set %s failed verification: %w", cs.ID, err)
			}
			if err := db.SetChangeSetStatus(cs.ID, storage.ChangeSetVerified); err != nil {
				return err
			}
			fmt.Fprintf(out, "change set %s verified against %s\n", cs.ID, snap.Path)
			return nil
		},
	}
	return cmd
}

func newChangesExportCmd(a *app.App, out io.Writer) *cobra.Command {
	var dir string
	cmd := &cobra.Command{
		Use:   "export <change-set>",
		Short: "Export the patch, manifest and changed files to a directory",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if dir == "" {
				return fmt.Errorf("--dir is required: ΦBelix never exports implicitly")
			}
			proj, err := currentProject(a)
			if err != nil {
				return err
			}
			db, err := a.DB()
			if err != nil {
				return err
			}
			cs, err := ownedChangeSet(db, proj, args[0])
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
			// The exported manifest must represent the stored change
			// set faithfully, integrity metadata included: a truncated
			// patch must never be exported as if it were complete.
			exported := workspace.ChangeSet{
				WorkspaceID:    cs.WorkspaceID,
				Mode:           snap.Mode,
				Path:           snap.Path,
				Patch:          cs.Patch,
				PatchSHA256:    cs.PatchSHA256,
				PatchTruncated: cs.PatchTruncated,
				BaselineHash:   snap.InventoryHash,
				AfterHash:      cs.AfterHash,
			}
			if cs.Findings != "" {
				var findings []workspace.Finding
				if err := json.Unmarshal([]byte(cs.Findings), &findings); err != nil {
					return fmt.Errorf("change set %s findings: %w", cs.ID, err)
				}
				exported.Findings = findings
			}
			for _, f := range files {
				change := workspace.Change{
					Path: f.Path, PreviousPath: f.PreviousPath, Status: f.Status,
					Binary: f.Binary, Mode: f.Mode, Size: f.Size, SHA256: f.SHA256,
					PreviousSHA256: f.PreviousSHA256, Patch: f.Patch, Note: f.Note,
				}
				switch f.Status {
				case storage.ChangeCreated:
					exported.Added = append(exported.Added, change)
				case storage.ChangeModified:
					exported.Modified = append(exported.Modified, change)
				case storage.ChangeDeleted:
					exported.Deleted = append(exported.Deleted, change)
				case storage.ChangeRenamed:
					exported.Renamed = append(exported.Renamed, change)
				}
			}
			if err := exported.Export(dir); err != nil {
				return err
			}
			fmt.Fprintf(out, "exported change set %s to %s\n", cs.ID, dir)
			return nil
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "", "destination directory (must be explicit)")
	return cmd
}

// ownedChangeSet resolves a change set inside the active project. A change
// set from another project is reported exactly like a missing one.
func ownedChangeSet(db *storage.Store, proj *storage.Project, id string) (storage.ChangeSet, error) {
	cs, err := db.GetChangeSet(id)
	if err != nil {
		return storage.ChangeSet{}, fmt.Errorf("change set %q not found in project %q", id, proj.Name)
	}
	if cs.ProjectID != proj.ID {
		return storage.ChangeSet{}, fmt.Errorf("change set %q not found in project %q", id, proj.Name)
	}
	return cs, nil
}
