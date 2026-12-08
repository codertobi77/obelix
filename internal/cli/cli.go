// Package cli implements the ΦBelix command line interface with Cobra.
// Every essential operation is available without any GUI or TUI.
package cli

import (
	"fmt"
	"io"
	"os"

	"github.com/obelix-agency/obelix/internal/app"
	"github.com/spf13/cobra"
)

const banner = `
   ΦBelix
   ──────
   your AI-powered SaaS development agency.
`

// Run boots the ΦBelix CLI: it builds the composition root, wires the
// command tree and maps errors to a process exit code. Errors are printed
// once, prefixed with the binary name.
func Run(args []string, stdout, stderr io.Writer) int {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(stderr, "obelix:", err)
		return 1
	}
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(stderr, "obelix:", err)
		return 1
	}
	root := New(app.New(home, cwd), stdout, stderr)
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		fmt.Fprintln(stderr, "obelix:", err)
		return 1
	}
	return 0
}

// New builds the complete ΦBelix command tree.
func New(a *app.App, out, errOut io.Writer) *cobra.Command {
	root := &cobra.Command{
		Use:           "obelix",
		Short:         "Your AI-powered SaaS development agency",
		Long:          banner + "\nFrom idea to production, right from your terminal.\nΦBelix orchestrates external coding agents and gstack skills across six departments.",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			fmt.Fprint(out, banner)
			fmt.Fprintf(out, "Version %s (commit %s, built %s)\n\n", app.Version, app.Commit, app.BuildDate)
			return cmd.Help()
		},
	}
	root.SetOut(out)
	root.SetErr(errOut)

	var configPath string
	root.PersistentFlags().StringVar(&configPath, "config", "", "path to the global configuration file (default ~/.obelix/config.yaml)")
	root.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		return a.Load(configPath)
	}

	root.AddCommand(
		newVersionCmd(a, out),
		newInitCmd(a, out, errOut),
		newDoctorCmd(a, out, errOut),
		newStatusCmd(a, out),
		newConfigCmd(a, out),
		newAgentCmd(a, out, errOut),
		newSkillsCmd(a, out, errOut),
		newTeamCmd(a, out),
		newWorkflowsCmd(a, out),
		newWorkflowCmd(a, out, errOut),
		newRunCmd(a, out, errOut),
		newApprovalsCmd(a, out, errOut),
		newChangesCmd(a, out, errOut),
		newVerifyCmd(a, out, errOut),
		newArtifactCmd(a, out),
		newUICmd(a, out, errOut),
	)
	return root
}
