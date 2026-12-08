package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/obelix-agency/obelix/internal/process"
)

// Defaults for the generic adapter.
const (
	DefaultTimeout   = 30 * time.Minute
	DefaultOutLimit  = 1 << 20 // 1 MiB per stream
	versionProbeTime = 3 * time.Second
	// InstructionPlaceholder, when present in the configured argument
	// list, is replaced by the request instruction. Without it, the
	// instruction is written to the process stdin.
	InstructionPlaceholder = "{instruction}"
)

// Adapter errors. A non-zero exit code is a valid result, not an error.
var (
	// ErrTimeout is returned when the agent process exceeds its deadline.
	ErrTimeout = errors.New("agent process timed out")
	// ErrCancelled is returned when the caller cancelled the execution.
	ErrCancelled = errors.New("agent process cancelled")
)

// Stream names one captured output stream.
type Stream string

// Output streams.
const (
	StreamStdout Stream = "stdout"
	StreamStderr Stream = "stderr"
)

// OutputFunc receives output chunks as the process produces them. It is
// called synchronously from the copying goroutine: a slow callback applies
// backpressure to the child process. Chunks are not secret-masked by the
// adapter; the runtime does that.
type OutputFunc func(stream Stream, chunk []byte)

// logger is the minimal logging surface used to trace executions;
// *slog.Logger satisfies it.
type logger interface {
	Info(msg string, args ...any)
}

// Generic drives any external executable as a one-shot agent. Arguments
// are passed to the OS unmodified (no shell involved). The child process
// inherits only an allowlisted environment, and both output streams are
// capped to bound memory usage. Timeout and cancellation terminate the
// whole process group on Unix.
type Generic struct {
	name       string
	executable string
	args       []string
	timeout    time.Duration
	stdoutCap  int64
	stderrCap  int64
	logger     logger
}

// NewGeneric builds a generic agent adapter. name identifies the adapter,
// executable is resolved through PATH at Detect/Execute time, args are the
// fixed arguments from configuration, and timeout applies when the request
// does not set a shorter one.
func NewGeneric(name, executable string, args []string, timeout time.Duration) *Generic {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &Generic{
		name:       name,
		executable: executable,
		args:       append([]string(nil), args...),
		timeout:    timeout,
		stdoutCap:  DefaultOutLimit,
		stderrCap:  DefaultOutLimit,
	}
}

// SetLogger attaches a structured logger used to trace executions.
func (g *Generic) SetLogger(l logger) { g.logger = l }

func (g *Generic) Name() string { return g.name }

func (g *Generic) Capabilities() Capabilities {
	return Capabilities{
		Communication:   "oneshot-stdio",
		SupportsVersion: true,
		Interactive:     false,
		Streaming:       true,
	}
}

// Detect resolves the executable through PATH and, when possible, probes
// its version with a short "--version" run.
func (g *Generic) Detect(ctx context.Context) (Detection, error) {
	path, err := exec.LookPath(g.executable)
	if err != nil {
		return Detection{Found: false, Detail: fmt.Sprintf("%q not found in PATH", g.executable)}, nil
	}
	det := Detection{Found: true, Path: path}
	if !g.Capabilities().SupportsVersion {
		return det, nil
	}
	// Probe in a throwaway directory: a --version implementation must
	// never be able to write into the caller's project by accident.
	tmpDir, err := os.MkdirTemp("", "obelix-detect-*")
	if err != nil {
		return det, nil
	}
	defer os.RemoveAll(tmpDir)
	vctx, cancel := context.WithTimeout(ctx, versionProbeTime)
	defer cancel()
	out := process.NewCapWriter(64 << 10)
	_, _ = process.Run(vctx, process.Spec{
		Name:    "agent " + g.name + " version",
		Path:    path,
		Args:    []string{"--version"},
		Dir:     tmpDir,
		Env:     sanitizedEnv(nil),
		Timeout: versionProbeTime,
		Grace:   time.Second,
		Stdout:  out,
	})
	if line := firstLine(out.String()); line != "" {
		det.Version = line
	}
	return det, nil
}

// Execute runs the agent once and returns its streams. The instruction is
// passed as an argument when the configured arguments contain the
// "{instruction}" placeholder, otherwise it is written to stdin.
func (g *Generic) Execute(ctx context.Context, req Request) (*Result, error) {
	timeout := g.timeout
	if req.Timeout > 0 && req.Timeout < timeout {
		timeout = req.Timeout
	}
	dir := req.WorkingDir
	if dir == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("agent %q: resolve working directory: %w", g.name, err)
		}
		dir = cwd
	}
	abs, err := absDir(dir)
	if err != nil {
		return nil, fmt.Errorf("agent %q: %w", g.name, err)
	}

	args, inArgs := resolveArgs(g.args, req.Instruction)
	var stdin io.Reader
	if !inArgs {
		stdin = strings.NewReader(req.Instruction)
	}
	ob := process.NewCapWriter(g.stdoutCap)
	eb := process.NewCapWriter(g.stderrCap)

	started := time.Now()
	res, runErr := process.Run(ctx, process.Spec{
		Name:    "agent " + g.name,
		Path:    g.executable,
		Args:    args,
		Dir:     abs,
		Env:     sanitizedEnv(req.Env),
		Timeout: timeout,
		Stdin:   stdin,
		Stdout:  &notifyWriter{w: ob, stream: StreamStdout, fn: req.Output},
		Stderr:  &notifyWriter{w: eb, stream: StreamStderr, fn: req.Output},
	})
	result := &Result{
		Stdout:    ob.String(),
		Stderr:    eb.String(),
		Truncated: ob.Truncated() || eb.Truncated(),
		Duration:  time.Since(started),
	}
	if res != nil {
		result.ExitCode = res.ExitCode
		result.Timeout = res.TimedOut
		result.Cancelled = res.Cancelled
		result.Duration = res.Duration
	}
	switch {
	case errors.Is(runErr, process.ErrTimeout):
		return result, fmt.Errorf("agent %q: %w (after %s)", g.name, ErrTimeout, timeout)
	case errors.Is(runErr, process.ErrCancelled):
		return result, fmt.Errorf("agent %q: %w", g.name, ErrCancelled)
	case runErr != nil:
		return result, fmt.Errorf("agent %q: %w", g.name, runErr)
	}
	if g.logger != nil {
		g.logger.Info("agent executed",
			"agent", g.name,
			"exit_code", result.ExitCode,
			"duration", result.Duration.String(),
			"truncated", result.Truncated)
	}
	return result, nil
}

// notifyWriter copies a chunk to the bounded capture and forwards it to
// the optional progress callback.
type notifyWriter struct {
	w      *process.CapWriter
	stream Stream
	fn     OutputFunc
}

func (w *notifyWriter) Write(p []byte) (int, error) {
	n, err := w.w.Write(p)
	if w.fn != nil && n > 0 {
		chunk := append([]byte(nil), p[:n]...)
		w.fn(w.stream, chunk)
	}
	return n, err
}

func resolveArgs(fixed []string, instruction string) ([]string, bool) {
	args := make([]string, 0, len(fixed)+1)
	inArgs := false
	for _, a := range fixed {
		if a == InstructionPlaceholder {
			args = append(args, instruction)
			inArgs = true
		} else {
			args = append(args, a)
		}
	}
	return args, inArgs
}

func absDir(dir string) (string, error) {
	abs, err := absPath(dir)
	if err != nil {
		return "", fmt.Errorf("resolve %q: %w", dir, err)
	}
	st, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("working directory %q is not accessible: %w", abs, err)
	}
	if !st.IsDir() {
		return "", fmt.Errorf("working directory %q is not a directory", abs)
	}
	return abs, nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}
