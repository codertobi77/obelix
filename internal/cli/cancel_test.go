package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestRunContextCancellationReachesAgent proves the CLI context reaches
// the external agent process: cancelling the context that RunContext
// threads through Cobra, the engine and the process runner terminates
// the agent process group instead of leaving it running.
func TestRunContextCancellationReachesAgent(t *testing.T) {
	home := tempEnv(t)
	pidfile := filepath.Join(t.TempDir(), "agent.pid")
	body := "if [ \"$1\" = \"--version\" ]; then echo fake-agent 1.0; exit 0; fi\n" +
		"echo $$ > " + pidfile + "\nsleep 30\n"
	cfg := runFixtureConfig(t, home, body)
	if code, out, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init exit = %d\n%s\n%s", code, out, errOut)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for i := 0; i < 250; i++ {
			if _, err := os.Stat(pidfile); err == nil {
				cancel()
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		cancel()
	}()

	var outBuf, errBuf bytes.Buffer
	_ = RunContext(ctx, []string{"--config", cfg, "run", "start", "--goal", "x", "--no-skill"}, &outBuf, &errBuf)
	if !strings.Contains(outBuf.String(), "cancelled") {
		t.Fatalf("run must report cancellation, output:\n%s\n%s", outBuf.String(), errBuf.String())
	}
	data, err := os.ReadFile(pidfile)
	if err != nil {
		t.Fatalf("agent pid file: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		t.Fatalf("bad agent pid %q: %v", data, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); err != nil {
			return // agent process is gone
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("agent process %d survived CLI cancellation", pid)
}
