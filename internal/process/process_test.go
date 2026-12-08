package process

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// helperMode returns the arguments after "--" when this test binary is
// being used as a simulated external command.
func helperMode() ([]string, bool) {
	for i, arg := range os.Args {
		if arg == "--" && i+1 < len(os.Args) {
			return os.Args[i+1:], true
		}
	}
	return nil, false
}

// TestProcessHelper is not a real test: it is the behavior of the simulated
// executable spawned by the tests below.
func TestProcessHelper(t *testing.T) {
	args, ok := helperMode()
	if !ok {
		t.Skip("helper process only")
	}
	switch args[0] {
	case "echo":
		os.Stdout.WriteString("out:" + strings.Join(args[1:], ","))
		os.Stderr.WriteString("err")
		os.Exit(0)
	case "exit":
		code, _ := strconv.Atoi(args[1])
		os.Exit(code)
	case "sleep":
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "spawn-sleep", "spawn-ignore":
		mode := "sleep"
		if args[0] == "spawn-ignore" {
			mode = "ignore-sleep"
		}
		childArgs := []string{os.Args[0], "-test.run=TestProcessHelper", "--", mode}
		if mode == "ignore-sleep" {
			childArgs = append(childArgs, args[1])
		}
		child := exec.Command(childArgs[0], childArgs[1:]...)
		child.Stdout = os.Stdout
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			os.Stderr.WriteString("child start failed: " + err.Error())
			os.Exit(9)
		}
		os.Stdout.WriteString("leader:" + strconv.Itoa(os.Getpid()) + " child:" + strconv.Itoa(child.Process.Pid))
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "ignore-sleep":
		signal.Ignore(syscall.SIGTERM)
		side := args[1]
		for i := 0; i < 600; i++ {
			f, err := os.OpenFile(side, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
			if err == nil {
				_, _ = f.WriteString("tick\n")
				_ = f.Close()
			}
			time.Sleep(50 * time.Millisecond)
		}
		os.Exit(0)
	}
	os.Exit(2)
}

func runHelper(t *testing.T, args []string, spec Spec) (*Result, error) {
	t.Helper()
	spec.Path = os.Args[0]
	spec.Args = append([]string{"-test.run=TestProcessHelper", "--"}, args...)
	return Run(context.Background(), spec)
}

func TestRunCapturesStreamsAndArgs(t *testing.T) {
	out := NewCapWriter(1024)
	errOut := NewCapWriter(1024)
	res, err := runHelper(t, []string{"echo", "a", "b c"}, Spec{
		Stdout: out,
		Stderr: errOut,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit code = %d, want 0", res.ExitCode)
	}
	if got, want := out.String(), "out:a,b c"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
	if got, want := errOut.String(), "err"; got != want {
		t.Fatalf("stderr = %q, want %q", got, want)
	}
}

func TestRunNonZeroExitIsAValidResult(t *testing.T) {
	res, err := runHelper(t, []string{"exit", "7"}, Spec{})
	if err != nil {
		t.Fatalf("Run returned error for a non-zero exit: %v", err)
	}
	if res.ExitCode != 7 {
		t.Fatalf("exit code = %d, want 7", res.ExitCode)
	}
}

func TestRunTimeoutIsReported(t *testing.T) {
	start := time.Now()
	res, err := runHelper(t, []string{"sleep"}, Spec{Timeout: 200 * time.Millisecond, Grace: time.Second})
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("error = %v, want ErrTimeout", err)
	}
	if res == nil || !res.TimedOut {
		t.Fatalf("result = %+v, want TimedOut", res)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("timeout took %s", elapsed)
	}
}

func TestRunCancellationIsReported(t *testing.T) {
	ctx2, cancel2 := context.WithCancel(context.Background())
	go func() {
		time.Sleep(150 * time.Millisecond)
		cancel2()
	}()
	out := NewCapWriter(64)
	res2, err2 := Run(ctx2, Spec{
		Path:    os.Args[0],
		Args:    []string{"-test.run=TestProcessHelper", "--", "sleep"},
		Timeout: 10 * time.Second,
		Grace:   time.Second,
		Stdout:  out,
	})
	if !errors.Is(err2, ErrCancelled) {
		t.Fatalf("error = %v, want ErrCancelled", err2)
	}
	if res2 == nil || !res2.Cancelled {
		t.Fatalf("result = %+v, want Cancelled", res2)
	}
}

func parseLeaderChild(t *testing.T, out string) (int, int) {
	t.Helper()
	fields := strings.Fields(out)
	if len(fields) != 2 {
		t.Fatalf("leader/child pids not captured: %q", out)
	}
	leader, err1 := strconv.Atoi(strings.TrimPrefix(fields[0], "leader:"))
	child, err2 := strconv.Atoi(strings.TrimPrefix(fields[1], "child:"))
	if err1 != nil || err2 != nil {
		t.Fatalf("leader/child pids not captured: %q", out)
	}
	return leader, child
}

func waitGroupGone(t *testing.T, leader, child int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		groupErr := syscall.Kill(-leader, 0)
		childErr := syscall.Kill(child, 0)
		if groupErr != nil && childErr != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("process group %d (child %d) survived termination", leader, child)
}

func TestRunKillsDescendantsOnTimeout(t *testing.T) {
	out := NewCapWriter(256)
	start := time.Now()
	_, err := runHelper(t, []string{"spawn-sleep"}, Spec{
		Timeout: 500 * time.Millisecond,
		Grace:   300 * time.Millisecond,
		Stdout:  out,
	})
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("error = %v, want ErrTimeout", err)
	}
	if elapsed := time.Since(start); elapsed > 6*time.Second {
		t.Fatalf("descendant termination took %s", elapsed)
	}
	leader, child := parseLeaderChild(t, out.String())
	// The descendant's group is the leader's group: probing -child
	// would be meaningless (no such group), so probe -leader and the
	// child PID itself.
	waitGroupGone(t, leader, child)
}

func TestRunKillsSIGTERMIgnoringDescendants(t *testing.T) {
	dir := t.TempDir()
	side := dir + "/ticks"
	out := NewCapWriter(256)
	_, err := runHelper(t, []string{"spawn-ignore", side}, Spec{
		Timeout: 500 * time.Millisecond,
		Grace:   300 * time.Millisecond,
		Stdout:  out,
	})
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("error = %v, want ErrTimeout", err)
	}
	leader, child := parseLeaderChild(t, out.String())
	waitGroupGone(t, leader, child)
	// The SIGTERM-ignoring descendant must have stopped writing.
	info1, err1 := os.Stat(side)
	time.Sleep(300 * time.Millisecond)
	info2, err2 := os.Stat(side)
	if err1 == nil && err2 == nil && info2.Size() != info1.Size() {
		t.Fatalf("descendant kept writing after termination: %d -> %d bytes", info1.Size(), info2.Size())
	}
}

func TestRunRejectsMissingDirectory(t *testing.T) {
	_, err := Run(context.Background(), Spec{Path: os.Args[0], Dir: "/does/not/exist"})
	if err == nil || !strings.Contains(err.Error(), "working directory") {
		t.Fatalf("error = %v, want working directory error", err)
	}
}

func TestCapWriterBoundsMemory(t *testing.T) {
	w := NewCapWriter(5)
	if n, err := w.Write([]byte("abcdefgh")); err != nil || n != 8 {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if w.String() != "abcde" || !w.Truncated() {
		t.Fatalf("captured %q truncated=%v", w.String(), w.Truncated())
	}
}
