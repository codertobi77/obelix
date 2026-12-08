package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/obelix-agency/obelix/internal/app"
	"github.com/obelix-agency/obelix/internal/artifact"
	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/storage"
	"github.com/spf13/cobra"
)

// newArtifactCmd groups the artifact system: listing, inspection,
// integrity verification and explicit export. Artifacts are project
// evidence; nothing here ever mutates a project or renders agent output
// executable.
func newArtifactCmd(a *app.App, out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "artifact",
		Short: "Inspect, verify and export the artifacts of the active project",
	}
	cmd.AddCommand(
		newArtifactListCmd(a, out),
		newArtifactShowCmd(a, out),
		newArtifactVerifyCmd(a, out),
		newArtifactExportCmd(a, out),
	)
	return cmd
}

// projectArtifacts returns the artifacts of the active project, optionally
// filtered by run and kind.
func projectArtifacts(a *app.App, runID, kind string) (*storage.Project, []storage.Artifact, error) {
	proj, err := currentProject(a)
	if err != nil {
		return nil, nil, err
	}
	db, err := a.DB()
	if err != nil {
		return nil, nil, err
	}
	var all []storage.Artifact
	if runID != "" {
		all, err = db.ListRunArtifacts(runID)
		if err != nil {
			return nil, nil, err
		}
	} else {
		all, err = db.ListArtifacts(proj.ID)
		if err != nil {
			return nil, nil, err
		}
	}
	filtered := make([]storage.Artifact, 0, len(all))
	for _, art := range all {
		if art.ProjectID != proj.ID {
			continue
		}
		if kind != "" && art.Kind != kind {
			continue
		}
		filtered = append(filtered, art)
	}
	return proj, filtered, nil
}

func newArtifactListCmd(a *app.App, out io.Writer) *cobra.Command {
	var runID, kind string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the artifacts of the active project or of one run",
		RunE: func(cmd *cobra.Command, args []string) error {
			_, arts, err := projectArtifacts(a, runID, kind)
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(out, map[string]any{"artifacts": arts})
			}
			if len(arts) == 0 {
				fmt.Fprintln(out, "no artifact recorded")
				return nil
			}
			for _, art := range arts {
				fmt.Fprintf(out, "%s  %-18s %-9s %-12s %8d  %s\n",
					art.ID, art.Kind, orDashStr(art.Format), art.Validation, art.SizeBytes, art.Path)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&runID, "run", "", "only the artifacts of this run")
	cmd.Flags().StringVar(&kind, "kind", "", "only artifacts of this kind")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit JSON")
	return cmd
}

func newArtifactShowCmd(a *app.App, out io.Writer) *cobra.Command {
	var asJSON bool
	var content bool
	cmd := &cobra.Command{
		Use:   "show <artifact>",
		Short: "Show one artifact, its provenance and its integrity status",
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
			art, err := db.GetArtifact(args[0])
			if err != nil || art.ProjectID != proj.ID {
				return fmt.Errorf("artifact %q not found in project %q", args[0], proj.Name)
			}
			integrity := "ok"
			svc := artifact.New(db, core.SystemClock())
			if err := svc.Verify(proj, art); err != nil {
				integrity = err.Error()
			}
			if asJSON {
				payload := map[string]any{"artifact": art, "integrity": integrity}
				if content {
					text, err := artifactText(proj, art)
					if err != nil {
						return err
					}
					payload["content"] = text
				}
				return printJSON(out, payload)
			}
			fmt.Fprintf(out, "id:          %s\n", art.ID)
			fmt.Fprintf(out, "kind:        %s\n", art.Kind)
			fmt.Fprintf(out, "format:      %s (%s)\n", orDashStr(art.Format), orDashStr(art.MIME))
			fmt.Fprintf(out, "path:        %s\n", art.Path)
			fmt.Fprintf(out, "size:        %d bytes\n", art.SizeBytes)
			fmt.Fprintf(out, "sha256:      %s\n", art.SHA256)
			fmt.Fprintf(out, "run:         %s\n", orDashStr(art.RunID))
			fmt.Fprintf(out, "step:        %s\n", orDashStr(art.Step))
			fmt.Fprintf(out, "attempt:     %s\n", orDashStr(art.AttemptID))
			fmt.Fprintf(out, "change set:  %s\n", orDashStr(art.ChangeSetID))
			fmt.Fprintf(out, "validation:  %s\n", orDashStr(art.Validation))
			fmt.Fprintf(out, "created:     %s\n", art.CreatedAt)
			if art.Provenance != "" && art.Provenance != "{}" {
				fmt.Fprintf(out, "provenance:  %s\n", art.Provenance)
			}
			fmt.Fprintf(out, "integrity:   %s\n", integrity)
			if content {
				text, err := artifactText(proj, art)
				if err != nil {
					return err
				}
				fmt.Fprintln(out, "--- content ---")
				fmt.Fprint(out, text)
				if !strings.HasSuffix(text, "\n") {
					fmt.Fprintln(out)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&content, "content", false, "also print the artifact content")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit JSON")
	return cmd
}

// artifactText reads an artifact, refusing anything outside the project or
// larger than MaxReadBytes. The bound keeps a `show --content` from
// loading a multi-gigabyte log into memory.
func artifactText(proj *storage.Project, art storage.Artifact) (string, error) {
	const MaxReadBytes = 1 << 20
	full, err := core.ResolveWithin(proj.RootPath, art.Path)
	if err != nil {
		return "", fmt.Errorf("artifact path: %w", err)
	}
	info, err := os.Lstat(full)
	if err != nil {
		return "", fmt.Errorf("artifact is unreadable: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("artifact is not a regular file")
	}
	if info.Size() > MaxReadBytes {
		return "", fmt.Errorf("artifact is larger than %d bytes; use export instead", MaxReadBytes)
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return "", fmt.Errorf("read artifact: %w", err)
	}
	return string(data), nil
}

func newArtifactVerifyCmd(a *app.App, out io.Writer) *cobra.Command {
	var all bool
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "verify [<artifact>...]",
		Short: "Recompute artifact hashes and record their integrity status",
		Long: "Recompute artifact hashes and record their integrity status.\n\n" +
			"--all verifies every artifact of the active project. A missing,\n" +
			"resized, symlinked or modified artifact is recorded as invalid and\n" +
			"reported with a non-zero exit code.",
		RunE: func(cmd *cobra.Command, args []string) error {
			proj, err := currentProject(a)
			if err != nil {
				return err
			}
			db, err := a.DB()
			if err != nil {
				return err
			}
			if len(args) == 0 && !all {
				return fmt.Errorf("name at least one artifact or pass --all")
			}
			var targets []storage.Artifact
			if all {
				targets, err = db.ListArtifacts(proj.ID)
				if err != nil {
					return err
				}
			} else {
				for _, id := range args {
					art, err := db.GetArtifact(id)
					if err != nil || art.ProjectID != proj.ID {
						return fmt.Errorf("artifact %q not found in project %q", id, proj.Name)
					}
					targets = append(targets, art)
				}
			}
			svc := artifact.New(db, core.SystemClock())
			type outcome struct {
				ID     string `json:"id"`
				Kind   string `json:"kind"`
				Status string `json:"status"`
				Error  string `json:"error,omitempty"`
				Path   string `json:"path"`
			}
			results := make([]outcome, 0, len(targets))
			failed := 0
			for _, art := range targets {
				o := outcome{ID: art.ID, Kind: art.Kind, Path: art.Path}
				if err := svc.Verify(proj, art); err != nil {
					o.Status = storage.ArtifactInvalid
					o.Error = err.Error()
					failed++
				} else {
					o.Status = storage.ArtifactValid
				}
				if err := db.SetArtifactValidation(art.ID, o.Status); err != nil {
					return err
				}
				results = append(results, o)
			}
			if asJSON {
				if err := printJSON(out, map[string]any{"results": results, "failed": failed}); err != nil {
					return err
				}
			} else {
				for _, r := range results {
					fmt.Fprintf(out, "%-10s %-18s %s", r.Status, r.Kind, r.ID)
					if r.Error != "" {
						fmt.Fprintf(out, "  %s", r.Error)
					}
					fmt.Fprintln(out)
				}
			}
			if failed > 0 {
				return fmt.Errorf("%d of %d artifact(s) failed integrity verification", failed, len(results))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "verify every artifact of the active project")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit JSON")
	return cmd
}

func newArtifactExportCmd(a *app.App, out io.Writer) *cobra.Command {
	var dir, runID string
	var all bool
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "export [<artifact>...]",
		Short: "Copy verified artifacts into an explicit directory with a manifest",
		Long: "Copy verified artifacts into an explicit directory with a manifest.\n\n" +
			"Export is explicit and read-only for the project: --to is required,\n" +
			"existing destination files are never overwritten, and every source\n" +
			"artifact is integrity-checked before it is copied. Use --run to\n" +
			"export a whole run and --all for the whole project.",
		RunE: func(cmd *cobra.Command, args []string) error {
			proj, err := currentProject(a)
			if err != nil {
				return err
			}
			db, err := a.DB()
			if err != nil {
				return err
			}
			if strings.TrimSpace(dir) == "" {
				return fmt.Errorf("--to is required: export always names an explicit directory")
			}
			if len(args) == 0 && !all && runID == "" {
				return fmt.Errorf("name at least one artifact, pass --run, or pass --all")
			}
			var targets []storage.Artifact
			switch {
			case len(args) > 0:
				for _, id := range args {
					art, err := db.GetArtifact(id)
					if err != nil || art.ProjectID != proj.ID {
						return fmt.Errorf("artifact %q not found in project %q", id, proj.Name)
					}
					targets = append(targets, art)
				}
			case runID != "":
				runArts, err := db.ListRunArtifacts(runID)
				if err != nil {
					return err
				}
				for _, art := range runArts {
					if art.ProjectID == proj.ID {
						targets = append(targets, art)
					}
				}
			default:
				if targets, err = db.ListArtifacts(proj.ID); err != nil {
					return err
				}
			}
			if len(targets) == 0 {
				return fmt.Errorf("no artifact to export")
			}
			svc := artifact.New(db, core.SystemClock())
			manifest, err := svc.Export(proj, targets, dir)
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(out, map[string]any{
					"exported": len(targets), "manifest": manifest, "directory": dir,
				})
			}
			fmt.Fprintf(out, "exported %d artifact(s) to %s\n", len(targets), dir)
			fmt.Fprintf(out, "manifest: %s\n", manifest)
			return nil
		},
	}
	cmd.Flags().StringVar(&dir, "to", "", "explicit export directory (required)")
	cmd.Flags().StringVar(&runID, "run", "", "export every artifact of this run")
	cmd.Flags().BoolVar(&all, "all", false, "export every artifact of the active project")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit JSON")
	return cmd
}
