// Command obelix is the entry point of the ΦBelix agency CLI.
package main

import (
	"os"

	"github.com/obelix-agency/obelix/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
