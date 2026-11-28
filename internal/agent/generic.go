package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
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

// ErrTimeout is returned when the agent process exceeds its deadline.
var ErrTimeout = errors.New("agent process timed out")

// logger is the minimal logging surface used to trace executions;
// *slog.Logger satisfies it.
type logger interface {
	Info(msg string, args ...any)
}

// Generic drives any external executable as a one-shot agent. Arguments
// are passed to the OS unmodified (no shell involved). The child process
// inherits only an allowlisted environment, and both output streams are
// capped to bound memory usage.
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
	vctx, cancel := context.WithTimeout(ctx, versionProbeTime)
	defer cancel()
	cmd := exec.CommandContext(vctx, path, "--version")
	cmd.Env = sanitizedEnv(nil)
	out, err := cmd.Output()
	if err == nil {
		if line := firstLine(string(out)); line != "" {
			det.Version = line
		}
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
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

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
	start := time.Now()
	cmd := exec.CommandContext(ctx, g.executable, args...)
	cmd.Dir = abs
	cmd.Env = sanitizedEnv(req.Env)
	cmd.WaitDelay = 5 * time.Second

	ob := newLimitWriter(g.stdoutCap)
	eb := newLimitWriter(g.stderrCap)
	cmd.Stdout = ob
	cmd.Stderr = eb

	if !inArgs {
		stdin, err := cmd.StdinPipe()
		if err != nil {
			return nil, fmt.Errorf("agent %q: stdin pipe: %w", g.name, err)
		}
		go func() {
			defer stdin.Close()
			_, _ = io.WriteString(stdin, req.Instruction)
		}()
	}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("agent %q: start %q: %w", g.name, g.executable, err)
	}
	waitErr := cmd.Wait()
	res := &Result{
		Stdout:    ob.String(),
		Stderr:    eb.String(),
		Truncated: ob.truncated || eb.truncated,
		Duration:  time.Since(start),
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		switch {
		case ctx.Err() != nil:
			res.Timeout = true
			return res, fmt.Errorf("agent %q: %w (after %s)", g.name, ErrTimeout, timeout)
		case errors.As(waitErr, &exitErr):
			res.ExitCode = exitErr.ExitCode()
		default:
			return res, fmt.Errorf("agent %q: start %q: %w", g.name, g.executable, waitErr)
		}
	}
	if g.logger != nil {
		g.logger.Info("agent executed",
			"agent", g.name,
			"exit_code", res.ExitCode,
			"duration", res.Duration.String(),
			"truncated", res.Truncated)
	}
	return res, nil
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

// limitWriter captures a bounded amount of output and discards the rest,
// reporting truncation instead of growing with the child process.
type limitWriter struct {
	mu        sync.Mutex
	buf       strings.Builder
	limit     int64
	truncated bool
}

func newLimitWriter(limit int64) *limitWriter { return &limitWriter{limit: limit} }

func (w *limitWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if remaining := w.limit - int64(w.buf.Len()); remaining > 0 {
		if int64(len(p)) > remaining {
			w.buf.Write(p[:remaining])
			w.truncated = true
			return len(p), nil
		}
		w.buf.Write(p)
		return len(p), nil
	}
	w.truncated = true
	return len(p), nil
}

func (w *limitWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}
