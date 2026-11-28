// Package agent defines the provider-agnostic abstraction used to drive
// external programming agents as separate processes. Obelix never embeds
// AI models: it orchestrates executables such as coding agents.
package agent

import (
	"context"
	"time"
)

// Agent is the contract every external coding agent adapter must fulfill.
// Each adapter states its capabilities explicitly: adapters are not
// assumed to share a protocol.
type Agent interface {
	// Name returns the stable identifier of the agent.
	Name() string
	// Capabilities describes how the agent communicates and what it supports.
	Capabilities() Capabilities
	// Detect checks whether the agent is available on this machine.
	Detect(ctx context.Context) (Detection, error)
	// Execute runs one one-shot request in an external process.
	Execute(ctx context.Context, req Request) (*Result, error)
}

// Capabilities describes the communication mode and features of an agent.
type Capabilities struct {
	// Communication is the protocol used for one-shot runs, e.g.
	// "oneshot-stdin" (instruction on stdin) or "args-instruction"
	// (instruction as the final command argument).
	Communication string
	// SupportsVersion reports whether Detect attempts a version probe.
	SupportsVersion bool
	// Interactive reports whether the adapter keeps a persistent session.
	Interactive bool
}

// Detection is the outcome of looking for an agent on this machine.
// Finding nothing is a valid, error-free result.
type Detection struct {
	Found   bool   `json:"found"`
	Path    string `json:"path,omitempty"`
	Version string `json:"version,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

// Request is a one-shot agent execution request.
type Request struct {
	// Instruction is the task handed to the agent. It is transmitted
	// according to the adapter capabilities.
	Instruction string
	// WorkingDir is the directory the process runs in. Empty means the
	// current working directory. It must exist.
	WorkingDir string
	// Env carries additional environment variables for the process,
	// merged after the sanitized base environment.
	Env map[string]string
	// Timeout overrides the agent default timeout when shorter.
	Timeout time.Duration
}

// Result is the outcome of an agent execution. Non-zero exit codes are a
// valid result (not a Go error); launch failures and timeouts are errors.
type Result struct {
	ExitCode  int           `json:"exit_code"`
	Stdout    string        `json:"stdout"`
	Stderr    string        `json:"stderr"`
	Truncated bool          `json:"truncated"`
	Duration  time.Duration `json:"duration"`
	Timeout   bool          `json:"timeout"`
}
