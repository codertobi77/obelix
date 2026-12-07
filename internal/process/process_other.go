//go:build !unix

package process

import "os/exec"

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
