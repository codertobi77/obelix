package cli

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/obelix-agency/obelix/internal/agent"
	"github.com/obelix-agency/obelix/internal/agentruntime"
	"github.com/obelix-agency/obelix/internal/app"
	"github.com/spf13/cobra"
)

// newAgentCmd groups the agent runtime commands.
func newAgentCmd(a *app.App, out, errOut io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agent",
		Short: "Inspect, detect and test the configured external agents",
	}
	cmd.AddCommand(
		newAgentListCmd(a, out),
		newAgentShowCmd(a, out),
		newAgentDetectCmd(a, out, errOut),
		newAgentCapabilitiesCmd(a, out),
		newAgentTestCmd(a, out, errOut),
	)
	return cmd
}

func newAgentListCmd(a *app.App, out io.Writer) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the configured agents and their routes",
		RunE: func(cmd *cobra.Command, args []string) error {
			registry, err := a.AgentRegistry()
			if err != nil {
				return err
			}
			entries := registry.List()
			if asJSON {
				return printJSON(out, map[string]any{
					"agents":  entries,
					"default": registry.DefaultID(),
				})
			}
			if len(entries) == 0 {
				fmt.Fprintln(out, "no agent configured: add agent.agents[] or agent.executable to the configuration")
				return nil
			}
			fmt.Fprintf(out, "default: %s\n\n", orDashStr(registry.DefaultID()))
			for _, e := range entries {
				flags := make([]string, 0, 2)
				if e.Default {
					flags = append(flags, "default")
				}
				if e.DepartmentDefault {
					flags = append(flags, "department-default")
				}
				fmt.Fprintf(out, "%-16s %-10s %-28s %s\n", e.ID, e.Provider, orDashStr(e.Executable), strings.Join(flags, ","))
				if len(e.Departments) > 0 {
					fmt.Fprintf(out, "  departments: %s\n", strings.Join(e.Departments, ", "))
				}
				if e.FallbackID != "" {
					fmt.Fprintf(out, "  fallback:    %s\n", e.FallbackID)
				}
				fmt.Fprintf(out, "  capabilities: %s\n", strings.Join(e.Capabilities.Names(), ", "))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func newAgentShowCmd(a *app.App, out io.Writer) *cobra.Command {
	var asJSON bool
	var detect bool
	cmd := &cobra.Command{
		Use:   "show <id>",
		Short: "Show one agent specification",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			registry, err := a.AgentRegistry()
			if err != nil {
				return err
			}
			spec, err := registry.Spec(strings.TrimSpace(args[0]))
			if err != nil {
				return err
			}
			adapter, _, err := registry.Resolve(spec.ID)
			if err != nil {
				return err
			}
			var detection *agent.Detection
			if detect {
				det, err := adapter.Detect(cmd.Context())
				if err != nil {
					return err
				}
				detection = &det
			}
			payload := map[string]any{"spec": spec, "capabilities": adapter.Capabilities()}
			if detection != nil {
				payload["detection"] = *detection
			}
			if asJSON {
				return printJSON(out, payload)
			}
			fmt.Fprintf(out, "id:           %s\n", spec.ID)
			fmt.Fprintf(out, "name:         %s\n", spec.Name)
			fmt.Fprintf(out, "provider:     %s\n", spec.Provider)
			fmt.Fprintf(out, "executable:   %s\n", orDashStr(spec.Executable))
			fmt.Fprintf(out, "arguments:    %s\n", strings.Join(spec.Arguments, " "))
			fmt.Fprintf(out, "timeout:      %s\n", spec.EffectiveTimeout())
			fmt.Fprintf(out, "departments:  %s\n", orDashStr(strings.Join(spec.Departments, ", ")))
			fmt.Fprintf(out, "fallback:     %s\n", orDashStr(spec.FallbackID))
			fmt.Fprintf(out, "env refs:     %s\n", orDashStr(strings.Join(spec.Env, ", ")))
			fmt.Fprintf(out, "default:      %v\n", spec.Default)
			fmt.Fprintf(out, "disabled:     %v\n", spec.Disabled)
			fmt.Fprintf(out, "capabilities: %s\n", strings.Join(adapter.Capabilities().Names(), ", "))
			if detection != nil {
				fmt.Fprintf(out, "detection:    found=%v path=%s version=%s\n", detection.Found, detection.Path, detection.Version)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	cmd.Flags().BoolVar(&detect, "detect", false, "also detect the executable")
	return cmd
}

func newAgentDetectCmd(a *app.App, out, errOut io.Writer) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "detect [id]",
		Short: "Detect the external executables of the configured agents",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			registry, err := a.AgentRegistry()
			if err != nil {
				return err
			}
			specs := registry.Specs()
			if len(args) == 1 {
				spec, err := registry.Spec(strings.TrimSpace(args[0]))
				if err != nil {
					return err
				}
				specs = []agent.Spec{spec}
			}
			sort.Slice(specs, func(i, j int) bool { return specs[i].ID < specs[j].ID })
			results := make([]map[string]any, 0, len(specs))
			for _, spec := range specs {
				adapter, _, err := registry.Resolve(spec.ID)
				if err != nil {
					results = append(results, map[string]any{"id": spec.ID, "error": err.Error()})
					continue
				}
				det, err := adapter.Detect(cmd.Context())
				item := map[string]any{"id": spec.ID, "detection": det}
				if err != nil {
					item["error"] = err.Error()
				}
				results = append(results, item)
			}
			if asJSON {
				return printJSON(out, map[string]any{"agents": results})
			}
			if len(results) == 0 {
				fmt.Fprintln(out, "no agent configured")
				return nil
			}
			for _, item := range results {
				det, _ := item["detection"].(agent.Detection)
				if det.Found {
					fmt.Fprintf(out, "✓ %-16s %s\n", item["id"], detDetail(det))
				} else {
					fmt.Fprintf(out, "✗ %-16s %s\n", item["id"], orDashStr(det.Detail))
				}
				if msg, ok := item["error"].(string); ok && msg != "" {
					fmt.Fprintf(errOut, "warning: %s: %s\n", item["id"], msg)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func newAgentCapabilitiesCmd(a *app.App, out io.Writer) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "capabilities <id>",
		Short: "Show the effective capabilities of one agent",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			registry, err := a.AgentRegistry()
			if err != nil {
				return err
			}
			adapter, spec, err := registry.Resolve(strings.TrimSpace(args[0]))
			if err != nil {
				return err
			}
			caps := agent.EffectiveCapabilities(adapter.Capabilities(), spec.Capabilities)
			if asJSON {
				return printJSON(out, map[string]any{"id": spec.ID, "capabilities": caps, "names": caps.Names()})
			}
			fmt.Fprintf(out, "agent %s capabilities:\n", spec.ID)
			for _, name := range caps.Names() {
				fmt.Fprintf(out, "  %s\n", name)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func newAgentTestCmd(a *app.App, out, errOut io.Writer) *cobra.Command {
	var instruction string
	var timeout time.Duration
	var asJSON bool
	var department string
	cmd := &cobra.Command{
		Use:   "test <id>",
		Short: "Run one instruction through the agent runtime (no workflow)",
		Long: "Run one instruction through the agent runtime without any workflow.\n" +
			"The agent executes in the current directory with a filtered environment.\n" +
			"Captured output is secret-masked before display.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			runner, err := a.AgentRuntime()
			if err != nil {
				return err
			}
			if strings.TrimSpace(instruction) == "" {
				instruction = "ΦBelix agent runtime self-test: reply with a short confirmation."
			}
			if !asJSON {
				// Streaming chunks would corrupt the JSON document: the
				// captured streams are part of the result instead.
				runner.SetSink(func(e agentruntime.Event) {
					fmt.Fprint(out, e.Text)
				})
			}
			res, runErr := runner.Run(cmd.Context(), agentruntime.Request{
				Step:        "manual",
				Department:  strings.TrimSpace(department),
				AgentID:     strings.TrimSpace(args[0]),
				Instruction: instruction,
				WorkingDir:  a.Cwd,
				Timeout:     timeout,
			})
			if asJSON {
				if res != nil {
					if err := printJSON(out, res); err != nil {
						return err
					}
				}
				return runErr
			}
			if res != nil {
				fmt.Fprintln(out)
				fmt.Fprintf(out, "outcome:  %s\nagent:    %s\nexit:     %d\nduration: %s\n",
					res.Outcome, res.AgentID, res.ExitCode, res.Duration.Round(time.Millisecond))
				if res.Stderr != "" {
					fmt.Fprintf(errOut, "stderr:\n%s\n", res.Stderr)
				}
			}
			return runErr
		},
	}
	cmd.Flags().StringVar(&instruction, "instruction", "", "instruction handed to the agent")
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "execution timeout (default: the configured agent timeout)")
	cmd.Flags().StringVar(&department, "department", "", "department used for routing when the id is omitted")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}
