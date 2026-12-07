// Package agent defines the provider-agnostic abstraction used to drive
// external programming agents as separate processes. ΦBelix never embeds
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

// Capability names used by routing requirements and workflow steps. A
// capability is always declarative: the adapter remains authoritative and
// a configuration can only restrict what the adapter implements.
const (
	CapabilityExecute          = "execute"
	CapabilityDetect           = "detect"
	CapabilityStdin            = "stdin"
	CapabilityArgsInstruction  = "args-instruction"
	CapabilityInteractive      = "interactive"
	CapabilityStreaming        = "streaming"
	CapabilityStructuredOutput = "structured-output"
)

// Capabilities describes the communication mode and features of an agent.
type Capabilities struct {
	// Communication is the protocol used for one-shot runs, e.g.
	// "oneshot-stdin" (instruction on stdin) or "args-instruction"
	// (instruction as the final command argument).
	Communication string `json:"communication" yaml:"communication"`
	// SupportsVersion reports whether Detect attempts a version probe.
	SupportsVersion bool `json:"supports_version" yaml:"supports_version"`
	// Interactive reports whether the adapter keeps a persistent session.
	Interactive bool `json:"interactive" yaml:"interactive"`
	// Streaming reports whether the adapter reports output as it is
	// produced instead of only at the end of the execution.
	Streaming bool `json:"streaming" yaml:"streaming"`
	// StructuredOutput reports whether the adapter can return a
	// machine-readable result. No v0.6 adapter claims it by default.
	StructuredOutput bool `json:"structured_output" yaml:"structured_output"`
	// Features lists adapter-specific capability names. They are
	// informational for listings and can be required by a route.
	Features []string `json:"features,omitempty" yaml:"features,omitempty"`
}

// Names returns the capability names this declaration supports, in a
// deterministic order and without duplicates.
func (c Capabilities) Names() []string {
	seen := map[string]bool{}
	out := make([]string, 0, 8)
	add := func(name string) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	add(CapabilityExecute)
	add(CapabilityDetect)
	switch c.Communication {
	case "oneshot-stdio", "oneshot-stdin":
		add(CapabilityStdin)
	case "args-instruction":
		add(CapabilityArgsInstruction)
	default:
		add(c.Communication)
	}
	if c.Interactive {
		add(CapabilityInteractive)
	}
	if c.Streaming {
		add(CapabilityStreaming)
	}
	if c.StructuredOutput {
		add(CapabilityStructuredOutput)
	}
	for _, f := range c.Features {
		add(f)
	}
	return out
}

// Supports reports whether the declaration lists a capability name.
func (c Capabilities) Supports(name string) bool {
	for _, got := range c.Names() {
		if got == name {
			return true
		}
	}
	return false
}

// ValidCapability reports whether a name is a known capability. Unknown
// feature names are refused so a typo cannot silently weaken a route.
func ValidCapability(name string) bool {
	switch name {
	case CapabilityExecute, CapabilityDetect, CapabilityStdin,
		CapabilityArgsInstruction, CapabilityInteractive,
		CapabilityStreaming, CapabilityStructuredOutput:
		return true
	default:
		return false
	}
}

// EffectiveCapabilities intersects what the adapter implements with what
// the configuration declares. A declaration may restrict capabilities but
// can never extend them: a missing implementation stays missing.
func EffectiveCapabilities(adapter Capabilities, declared *Capabilities) Capabilities {
	if declared == nil {
		return adapter
	}
	eff := adapter
	eff.SupportsVersion = adapter.SupportsVersion && declared.SupportsVersion
	eff.Interactive = adapter.Interactive && declared.Interactive
	eff.Streaming = adapter.Streaming && declared.Streaming
	eff.StructuredOutput = adapter.StructuredOutput && declared.StructuredOutput
	if len(declared.Features) > 0 {
		allowed := make(map[string]bool, len(declared.Features))
		for _, f := range declared.Features {
			allowed[f] = true
		}
		var features []string
		for _, f := range adapter.Features {
			if allowed[f] {
				features = append(features, f)
			}
		}
		eff.Features = features
	}
	return eff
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
	// Output receives chunks as the process produces them. Nil disables
	// progress reporting; captured Stdout/Stderr are unaffected.
	Output OutputFunc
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
	Cancelled bool          `json:"cancelled,omitempty"`
}
