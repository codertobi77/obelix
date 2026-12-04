package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/obelix-agency/obelix/internal/app"
	"github.com/obelix-agency/obelix/internal/workflow"
	"github.com/obelix-agency/obelix/internal/workflowdef"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

// userWorkflowDir returns <workspace>/workflows for the global user library.
func userWorkflowDir(a *app.App) string {
	if cfg := a.Cfg(); cfg != nil {
		return filepath.Join(cfg.Workspace.Path, "workflows")
	}
	return ""
}

// workflowRegistry builds the resolver over the three definition libraries:
// built-ins embedded in the binary, user definitions in the global
// workspace and project definitions in the nearest .obelix directory.
func workflowRegistry(a *app.App) *workflowdef.Registry {
	return workflowdef.NewRegistry(userWorkflowDir(a), projectWorkflowDir(a.Cwd, a.Home))
}

// projectWorkflowDir returns <project>/.obelix/workflows for the nearest
// project root. The global workspace marker is never a project. Discovery
// never crosses a VCS root and refuses a symlinked or world-writable
// marker: a repository must not be able to relocate the project library.
func projectWorkflowDir(cwd, home string) string {
	globalMarker := ""
	if home != "" {
		globalMarker = filepath.Join(home, ".obelix")
	}
	dir := filepath.Clean(cwd)
	for {
		marker := filepath.Join(dir, ".obelix")
		if st, err := os.Lstat(marker); err == nil {
			if st.Mode()&os.ModeSymlink != 0 {
				return ""
			}
			if st.IsDir() {
				if marker == globalMarker {
					return ""
				}
				if st.Mode().Perm()&0o002 != 0 {
					return ""
				}
				// The workflows directory must not be a symlink either: a
				// repository could point it at an arbitrary host directory.
				workflows := filepath.Join(marker, "workflows")
				if wf, err := os.Lstat(workflows); err == nil {
					if wf.Mode()&os.ModeSymlink != 0 || wf.IsDir() && wf.Mode().Perm()&0o002 != 0 {
						return ""
					}
				}
				return workflows
			}
		}
		// Stop at the repository root: a workflow outside the project's
		// VCS boundary belongs to another checkout, not to this project.
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return ""
		}
		if home != "" && dir == filepath.Clean(home) {
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// newWorkflowCmd groups the declarative workflow definition commands.
func newWorkflowCmd(a *app.App, out, errOut io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "workflow",
		Short: "Discover, inspect, validate and compose declarative workflows",
	}
	cmd.AddCommand(
		newWorkflowListCmd(a, out, errOut),
		newWorkflowShowCmd(a, out, errOut),
		newWorkflowInspectCmd(a, out, errOut),
		newWorkflowValidateCmd(a, out),
		newWorkflowComposeCmd(a, out, errOut),
	)
	return cmd
}

func newWorkflowListCmd(a *app.App, out, errOut io.Writer) *cobra.Command {
	var asJSON bool
	var source string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the workflows available from builtin, user and project sources",
		RunE: func(cmd *cobra.Command, args []string) error {
			reg := workflowRegistry(a)
			entries := reg.Discover()
			if source != "" {
				var filtered []workflowdef.Entry
				for _, e := range entries {
					if e.Source == source {
						filtered = append(filtered, e)
					}
				}
				entries = filtered
			}
			if asJSON {
				type row struct {
					ID       string `json:"id"`
					Version  string `json:"version"`
					Name     string `json:"name"`
					Source   string `json:"source"`
					Steps    int    `json:"steps"`
					Composed bool   `json:"composed"`
					Status   string `json:"status"`
					Error    string `json:"error,omitempty"`
				}
				rows := make([]row, 0, len(entries))
				for _, e := range entries {
					r := row{ID: e.ID, Version: e.Version, Name: e.Name, Source: e.Source,
						Steps: e.Steps, Composed: e.Composed, Status: "valid"}
					if e.Err != nil {
						r.Status = "invalid"
						r.Error = e.Err.Error()
					}
					rows = append(rows, r)
				}
				return printJSON(out, map[string]any{"workflows": rows})
			}
			if len(entries) == 0 {
				fmt.Fprintln(out, "no workflow found")
				return nil
			}
			for _, e := range entries {
				if e.Err != nil {
					fmt.Fprintf(errOut, "warning: %s: %v\n", orDashStr(e.Path), e.Err)
					continue
				}
				composed := ""
				if e.Composed {
					composed = " [composed]"
				}
				fmt.Fprintf(out, "%-28s %-8s %-8s %2d steps%s\n", e.ID, e.Version, e.Source, e.Steps, composed)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	cmd.Flags().StringVar(&source, "source", "", "only list definitions from one source (builtin, user, project)")
	return cmd
}

// resolveWorkflowRef resolves a reference, optionally pinned to a source.
func resolveWorkflowRef(a *app.App, ref, source string) (*workflow.Definition, error) {
	reg := workflowRegistry(a)
	return reg.ResolveFrom(ref, source)
}

func newWorkflowShowCmd(a *app.App, out, errOut io.Writer) *cobra.Command {
	var asJSON bool
	var source string
	var raw bool
	cmd := &cobra.Command{
		Use:   "show <workflow-id>",
		Short: "Show a workflow definition and its resolved steps",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			def, err := resolveWorkflowRef(a, strings.TrimSpace(args[0]), source)
			if err != nil {
				return err
			}
			if raw {
				decl, err := rawDeclaration(a, strings.TrimSpace(args[0]), source)
				if err != nil {
					return err
				}
				if asJSON {
					return printJSON(out, decl)
				}
				data, err := yamlRender(decl)
				if err != nil {
					return err
				}
				fmt.Fprint(out, data)
				return nil
			}
			if asJSON {
				return printJSON(out, def)
			}
			writeWorkflowText(out, def)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	cmd.Flags().StringVar(&source, "source", "", "require one source (builtin, user, project)")
	cmd.Flags().BoolVar(&raw, "raw", false, "show the raw YAML declaration instead of the compiled steps")
	return cmd
}

func newWorkflowInspectCmd(a *app.App, out, errOut io.Writer) *cobra.Command {
	var asJSON bool
	var source string
	cmd := &cobra.Command{
		Use:   "inspect <workflow-id>",
		Short: "Inspect a workflow: origin, validation and resolved steps",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref := strings.TrimSpace(args[0])
			reg := workflowRegistry(a)
			entry, err := reg.Lookup(ref, source)
			if err != nil {
				return err
			}
			if asJSON {
				payload := map[string]any{
					"id": entry.ID, "version": entry.Version, "name": entry.Name,
					"source": entry.Source, "steps": entry.Steps,
					"composed": entry.Composed,
				}
				if entry.Err != nil {
					payload["status"] = "invalid"
					payload["error"] = entry.Err.Error()
				} else {
					def, err := reg.ResolveFrom(ref, source)
					if err != nil {
						payload["status"] = "invalid"
						payload["error"] = err.Error()
					} else {
						payload["status"] = "valid"
						payload["definition"] = def
					}
				}
				return printJSON(out, payload)
			}
			fmt.Fprintf(out, "workflow %s@%s\n", entry.ID, entry.Version)
			fmt.Fprintf(out, "  name:   %s\n", entry.Name)
			fmt.Fprintf(out, "  source: %s\n", entry.Source)
			if entry.Path != "" {
				fmt.Fprintf(out, "  path:   %s\n", entry.Path)
			}
			if entry.Err != nil {
				return fmt.Errorf("%s is invalid: %w", orDashStr(entry.Path), entry.Err)
			}
			def, err := reg.ResolveFrom(ref, source)
			if err != nil {
				return err
			}
			fmt.Fprintln(out)
			writeWorkflowText(out, def)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	cmd.Flags().StringVar(&source, "source", "", "require one source (builtin, user, project)")
	return cmd
}

func newWorkflowValidateCmd(a *app.App, out io.Writer) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "validate <path>",
		Short: "Validate a workflow definition file without running it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := strings.TrimSpace(args[0])
			decl, err := workflowdef.LoadFile(path)
			if err == nil {
				err = workflowdef.Validate(decl)
			}
			var def *workflow.Definition
			if err == nil {
				// Resolve compose blocks and verify upstream producers with
				// the same rules a run applies, so a file reported valid can
				// actually start. References are resolved against the file's
				// own directory as the project library.
				def, err = validateDeclaration(a, decl, filepath.Dir(path))
			}
			if asJSON {
				payload := map[string]any{"path": path, "valid": err == nil}
				if err != nil {
					payload["error"] = err.Error()
					if printErr := printJSON(out, payload); printErr != nil {
						return printErr
					}
					// The JSON payload reports the reason, but the exit
					// status must still fail so scripts cannot treat an
					// invalid definition as accepted.
					return err
				}
				payload["id"] = decl.Metadata.ID
				payload["version"] = decl.Metadata.Version
				payload["steps"] = len(def.Steps)
				payload["composed"] = len(decl.Spec.Compose) > 0
				return printJSON(out, payload)
			}
			if err != nil {
				return err
			}
			kind := "workflow"
			if len(decl.Spec.Compose) > 0 {
				kind = "composed workflow"
			}
			fmt.Fprintf(out, "%s: valid %s %q version %s (%d steps)\n", path, kind, decl.Metadata.ID, decl.Metadata.Version, len(def.Steps))
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func newWorkflowComposeCmd(a *app.App, out, errOut io.Writer) *cobra.Command {
	var asJSON bool
	var source string
	cmd := &cobra.Command{
		Use:   "compose <workflow-id>",
		Short: "Resolve a composed workflow into its final executable step list",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			def, err := resolveWorkflowRef(a, strings.TrimSpace(args[0]), source)
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(out, map[string]any{"workflow": def})
			}
			fmt.Fprintf(out, "composed workflow %q — %d steps\n\n", def.Name, len(def.Steps))
			for i, s := range def.Steps {
				fmt.Fprintf(out, "  %d. %s — department: %s, deliverable: %s", i+1, s.State, s.Department, orDashStr(s.Deliverable))
				if len(s.Upstream) > 0 {
					fmt.Fprintf(out, " [upstream: %s]", strings.Join(s.Upstream, ", "))
				}
				if s.RequireApproval {
					fmt.Fprint(out, " [approval required]")
				}
				fmt.Fprintln(out)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	cmd.Flags().StringVar(&source, "source", "", "require one source (builtin, user, project)")
	return cmd
}

// validateDeclaration compiles a loaded declaration with the same rules a
// run applies and verifies upstream producers on the assembled workflow.
// Composition references are resolved against the user library and the
// directory that contains the validated file.
func validateDeclaration(a *app.App, decl *workflowdef.Decl, dir string) (*workflow.Definition, error) {
	userDir := userWorkflowDir(a)
	projectDir := dir
	// A file validated from the user library would otherwise be discovered
	// twice — once as a user definition, once as a project definition —
	// and every reference to it would look ambiguous.
	if userDir != "" {
		if absUser, errUser := filepath.Abs(userDir); errUser == nil {
			if absDir, errDir := filepath.Abs(dir); errDir == nil && absUser == absDir {
				projectDir = ""
			}
		}
	}
	reg := workflowdef.NewRegistry(userDir, projectDir)
	return workflowdef.CompileDeclaration(decl, reg.Resolver())
}

// rawDeclaration returns the parsed declaration backing a reference.
func rawDeclaration(a *app.App, ref, source string) (*workflowdef.Decl, error) {
	reg := workflowRegistry(a)
	entry, err := reg.Lookup(ref, source)
	if err != nil {
		return nil, err
	}
	if entry.Err != nil {
		return nil, entry.Err
	}
	if entry.Decl == nil {
		return nil, fmt.Errorf("workflow %q declaration is unreadable", ref)
	}
	return entry.Decl, nil
}

// writeWorkflowText renders the resolved steps of a Definition.
func writeWorkflowText(out io.Writer, def *workflow.Definition) {
	title := def.Name
	if def.ID != "" && def.ID != def.Name {
		title = def.Name + " (" + def.ID + "@" + def.Version + ")"
	}
	fmt.Fprintf(out, "workflow %q — %d steps\n", title, len(def.Steps))
	if def.Description != "" {
		fmt.Fprintf(out, "  %s\n", strings.TrimSpace(def.Description))
	}
	if def.Source != "" {
		fmt.Fprintf(out, "  source: %s\n", def.Source)
	}
	fmt.Fprintln(out)
	for i, s := range def.Steps {
		fmt.Fprintf(out, "  %d. %s — department: %s, skill: %s, deliverable: %s",
			i+1, s.State, s.Department, orDashStr(s.Skill), orDashStr(s.Deliverable))
		if s.SkillOptional {
			fmt.Fprint(out, " [skill optional]")
		}
		if s.RequireApproval {
			fmt.Fprint(out, " [approval required]")
		}
		if len(s.Upstream) > 0 {
			fmt.Fprintf(out, " [upstream: %s]", strings.Join(s.Upstream, ", "))
		}
		fmt.Fprintln(out)
		if len(s.ExitCriteria) > 0 {
			fmt.Fprintln(out, "     exit criteria:")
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
}

// yamlRender renders a declaration as YAML for --raw output.
func yamlRender(v any) (string, error) {
	data, err := yaml.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(data), nil
}
