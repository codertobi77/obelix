package process

import (
	"context"
	"errors"
	"os"
	"os/exec"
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
	case "spawn-sleep":
		child := exec.Command(os.Args[0], "-test.run=TestProcessHelper", "--", "sleep")
		child.Stdout = os.Stdout
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			os.Stderr.WriteString("child start failed: " + err.Error())
			os.Exit(9)
		}
		os.Stdout.WriteString("child:" + strconv.Itoa(child.Process.Pid))
		time.Sleep(30 * time.Second)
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
	pidText := strings.TrimPrefix(out.String(), "child:")
	pid, convErr := strconv.Atoi(pidText)
	if convErr != nil {
		t.Fatalf("child pid not captured: %q", out.String())
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(-pid, 0); err != nil {
			return // group is gone
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("descendant process group %d survived cancellation", pid)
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
