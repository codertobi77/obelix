//go:build !unix

package process

import (
	"os/exec"
	"time"
)

func configureProcess(cmd *exec.Cmd) {}

func requestTerminate(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func forceKill(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

// processGroupGone on non-Unix platforms can only attest the direct
// child (already reaped by Wait when this is consulted). Descendants
// are not controllable there; process execution is documented as
// Unix-oriented.
func processGroupGone(cmd *exec.Cmd) bool {
	return cmd.Process == nil
}

// waitProcessGroupGone is a no-op on non-Unix platforms (see
// processGroupGone).
func waitProcessGroupGone(cmd *exec.Cmd, timeout time.Duration) {}
