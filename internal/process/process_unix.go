//go:build unix

package process

import (
	"os/exec"
	"syscall"
	"time"
)

// configureProcess puts the child in its own process group so the runner
// can terminate it together with its descendants. This is process control,
// not a sandbox: the child keeps its system permissions.
func configureProcess(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// requestTerminate sends SIGTERM to the process group.
func requestTerminate(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	// Negative pid targets the process group created by Setpgid.
	if err := syscall.Kill(-pid, syscall.SIGTERM); err != nil {
		_ = cmd.Process.Signal(syscall.SIGTERM)
	}
}

// forceKill sends SIGKILL to the process group.
func forceKill(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil {
		_ = cmd.Process.Kill()
	}
}

// processGroupGone reports whether no process remains in the child's
// process group. A descendant that created its own session/group is
// outside this guarantee by construction.
func processGroupGone(cmd *exec.Cmd) bool {
	if cmd.Process == nil {
		return true
	}
	return syscall.Kill(-cmd.Process.Pid, 0) != nil
}

// waitProcessGroupGone polls until the group disappears or the timeout
// elapses.
func waitProcessGroupGone(cmd *exec.Cmd, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if processGroupGone(cmd) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}
