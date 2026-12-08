// Package process runs external commands with a controlled lifecycle.
//
// ΦBelix never builds a shell command line: callers pass an executable and
// separate arguments. The runner owns the timeout, cancellation, graceful
// termination, forced kill, output bounds and (on Unix) the process group,
// so descendants do not survive a cancelled execution.
//
// A non-zero exit code is a valid result, not a Go error: callers classify
// it. Launch failures and an unavailable working directory are errors.
package process

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

// Defaults for command execution.
const (
	DefaultTimeout = 30 * time.Minute
	DefaultGrace   = 3 * time.Second
)

// Errors returned by Run in addition to launch failures.
var (
	// ErrTimeout reports that the command exceeded its deadline and was
	// terminated.
	ErrTimeout = errors.New("process timed out")
	// ErrCancelled reports that the caller cancelled the context.
	ErrCancelled = errors.New("process cancelled")
)

// Spec describes one command execution. Path and Args are passed to the OS
// unmodified; no shell is involved.
type Spec struct {
	// Name is a human label used in errors (defaults to Path).
	Name string
	// Path is the executable, resolved through PATH by the OS.
	Path string
	// Args are the separate process arguments.
	Args []string
	// Dir is the working directory. Empty means the current directory.
	Dir string
	// Env is the complete child environment (already filtered).
	Env []string
	// Timeout bounds the execution. Zero means DefaultTimeout.
	Timeout time.Duration
	// Grace is the delay between SIGTERM and SIGKILL. Zero means
	// DefaultGrace.
	Grace time.Duration
	// Stdin is the child standard input. Nil means an empty input.
	Stdin io.Reader
	// Stdout and Stderr receive the child streams. Nil discards them.
	Stdout io.Writer
	Stderr io.Writer
}

// Result is the outcome of one execution.
type Result struct {
	ExitCode   int
	Duration   time.Duration
	StartedAt  time.Time
	FinishedAt time.Time
	TimedOut   bool
	Cancelled  bool
	// Signaled reports that the process was terminated by a signal.
	Signaled bool
}

// Run executes one command. A non-zero exit code is returned in Result with
// a nil error; ErrTimeout or ErrCancelled is returned (wrapped) when the
// runner had to terminate the command.
func Run(ctx context.Context, spec Spec) (*Result, error) {
	if spec.Path == "" {
		return nil, errors.New("process: empty executable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	name := spec.Name
	if name == "" {
		name = spec.Path
	}
	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	grace := spec.Grace
	if grace <= 0 {
		grace = DefaultGrace
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", name, ErrCancelled)
	}
	dir := spec.Dir
	if dir != "" {
		st, err := os.Stat(dir)
		if err != nil {
			return nil, fmt.Errorf("%s: working directory %q is not accessible: %w", name, dir, err)
		}
		if !st.IsDir() {
			return nil, fmt.Errorf("%s: working directory %q is not a directory", name, dir)
		}
	}

	cmd := exec.Command(spec.Path, spec.Args...)
	cmd.Dir = dir
	cmd.Env = spec.Env
	cmd.Stdin = spec.Stdin
	cmd.Stdout = spec.Stdout
	cmd.Stderr = spec.Stderr
	// If a descendant keeps an output pipe open, Wait must not block
	// forever after the direct child exited.
	cmd.WaitDelay = grace
	configureProcess(cmd)

	started := time.Now()
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("%s: start %q: %w", name, spec.Path, err)
	}
	result := &Result{StartedAt: started}
	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	var (
		waitErr    error
		terminated bool
	)
	select {
	case waitErr = <-waitDone:
	case <-timer.C:
		result.TimedOut = true
		terminated = true
		waitErr = terminate(cmd, waitDone, grace)
	case <-ctx.Done():
		result.Cancelled = true
		terminated = true
		waitErr = terminate(cmd, waitDone, grace)
	}
	if !result.TimedOut && !result.Cancelled && !processGroupGone(cmd) {
		// A one-shot execution must not leak descendants that
		// outlive the leader in its process group.
		forceKill(cmd)
		waitProcessGroupGone(cmd, grace)
		terminated = true
	}
	result.FinishedAt = time.Now()
	result.Duration = result.FinishedAt.Sub(started)

	if waitErr != nil {
		var exitErr *exec.ExitError
		switch {
		case errors.As(waitErr, &exitErr):
			result.ExitCode = exitErr.ExitCode()
			result.Signaled = result.ExitCode < 0
		default:
			return result, fmt.Errorf("%s: wait: %w", name, waitErr)
		}
	}
	switch {
	case result.TimedOut:
		return result, fmt.Errorf("%s: %w after %s", name, ErrTimeout, timeout)
	case result.Cancelled:
		return result, fmt.Errorf("%s: %w", name, ErrCancelled)
	case terminated:
		return result, fmt.Errorf("%s: terminated", name)
	}
	return result, nil
}

// terminate asks the process to stop, waits for the grace period, then
// kills it (and its group on Unix). It always returns the Wait error.
func terminate(cmd *exec.Cmd, waitDone <-chan error, grace time.Duration) error {
	requestTerminate(cmd)
	timer := time.NewTimer(grace)
	defer timer.Stop()
	var waitErr error
	select {
	case waitErr = <-waitDone:
	case <-timer.C:
		forceKill(cmd)
		waitErr = <-waitDone
	}
	// The leader exiting does not prove the process group is gone:
	// descendants that ignored SIGTERM (or detached their pipes) may
	// still be alive. Force-kill the group and wait for it to vanish.
	if !processGroupGone(cmd) {
		forceKill(cmd)
		waitProcessGroupGone(cmd, grace)
	}
	return waitErr
}

// CapWriter captures a bounded prefix of a stream and reports truncation.
// It is safe for concurrent writes and never grows beyond Limit.
type CapWriter struct {
	mu        sync.Mutex
	buf       []byte
	limit     int64
	truncated bool
}

// NewCapWriter builds a bounded writer.
func NewCapWriter(limit int64) *CapWriter {
	if limit < 0 {
		limit = 0
	}
	return &CapWriter{limit: limit}
}

// Write appends up to the remaining capacity and reports success so the
// producer is never blocked or failed by the cap.
func (w *CapWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	remaining := w.limit - int64(len(w.buf))
	if remaining <= 0 {
		if len(p) > 0 {
			w.truncated = true
		}
		return len(p), nil
	}
	if int64(len(p)) > remaining {
		w.buf = append(w.buf, p[:remaining]...)
		w.truncated = true
		return len(p), nil
	}
	w.buf = append(w.buf, p...)
	return len(p), nil
}

// String returns the captured prefix.
func (w *CapWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return string(w.buf)
}

// Bytes returns a copy of the captured prefix.
func (w *CapWriter) Bytes() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]byte(nil), w.buf...)
}

// Len returns the number of captured bytes.
func (w *CapWriter) Len() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return int64(len(w.buf))
}

// Truncated reports whether any byte was discarded.
func (w *CapWriter) Truncated() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.truncated
}
