package agent

import (
	"fmt"
	"strings"
	"time"

	"github.com/obelix-agency/obelix/internal/department"
)

// Spec is the declarative configuration of one external agent. It is
// provider-agnostic: the provider selects the adapter factory, everything
// else is data. No secret value is ever stored in a Spec: the Env field
// lists variable names that may be inherited from the ΦBelix environment.
type Spec struct {
	// ID is the stable identifier used by the registry, routing, run
	// snapshots and task records.
	ID string
	// Name is the human label.
	Name string
	// Provider selects the adapter factory ("generic" by default).
	Provider string
	// Executable is resolved through PATH at detection/execution time.
	Executable string
	// Arguments are the fixed adapter arguments. The Generic adapter
	// replaces "{instruction}" with the request instruction; without it
	// the instruction is written to stdin.
	Arguments []string
	// Timeout bounds one execution. Zero means the adapter default.
	Timeout time.Duration
	// Departments lists the departments this agent serves. Empty means
	// "only through an explicit default/route".
	Departments []string
	// Default marks the global fallback agent used when no department
	// route matches. At most one agent may be the global default.
	Default bool
	// DepartmentDefault designates the agent when several enabled
	// agents serve the same department. It is scoped to the agent's
	// departments, so it does not conflict with the global default.
	DepartmentDefault bool
	// FallbackID names the agent to use when this one is unavailable. An
	// empty value means "fail explicitly": ΦBelix never silently swaps
	// agents.
	FallbackID string
	// Env lists additional environment variable names inherited from the
	// ΦBelix process. Only names are configuration; values are resolved at
	// execution time and never persisted.
	Env []string
	// Capabilities optionally declares/restricts the adapter capabilities.
	// The adapter remains authoritative: a declaration can never claim a
	// capability the adapter does not implement.
	Capabilities *Capabilities
	// Adapter carries provider-specific non-secret parameters.
	Adapter map[string]string
	// Disabled excludes an agent from routing.
	Disabled bool
}

// Validate checks the invariants of one agent specification.
func (s Spec) Validate() error {
	var errs []string
	if strings.TrimSpace(s.ID) == "" {
		errs = append(errs, "id must not be empty")
	} else if !validID(s.ID) {
		errs = append(errs, fmt.Sprintf("id %q must match [a-z][a-z0-9-]{1,62}", s.ID))
	}
	if strings.TrimSpace(s.Provider) == "" {
		errs = append(errs, "provider must not be empty")
	}
	if strings.TrimSpace(s.Executable) == "" {
		errs = append(errs, "executable must not be empty")
	}
	if s.Timeout < 0 {
		errs = append(errs, "timeout must not be negative")
	}
	for _, arg := range s.Arguments {
		if strings.ContainsRune(arg, '\x00') {
			errs = append(errs, "arguments must not contain NUL bytes")
			break
		}
	}
	for _, name := range s.Env {
		if !validEnvKey(name) {
			errs = append(errs, fmt.Sprintf("env %q is not a valid environment variable name", name))
			continue
		}
		if reservedEnv[name] {
			errs = append(errs, fmt.Sprintf("env %q is reserved by the runtime", name))
		}
	}
	for _, d := range s.Departments {
		if _, ok := department.Get(d); !ok {
			errs = append(errs, fmt.Sprintf("department %q is not a known department", d))
		}
	}
	if s.Capabilities != nil {
		for _, f := range s.Capabilities.Features {
			if !ValidCapability(f) {
				errs = append(errs, fmt.Sprintf("capability %q is not a known capability", f))
			}
		}
	}
	if s.FallbackID != "" {
		if s.FallbackID == s.ID {
			errs = append(errs, "fallback must reference another agent")
		} else if !validID(s.FallbackID) {
			errs = append(errs, fmt.Sprintf("fallback %q is not a valid agent id", s.FallbackID))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("agent %q: %s", s.ID, strings.Join(errs, "; "))
	}
	return nil
}

// EffectiveTimeout returns the configured timeout or the generic default.
func (s Spec) EffectiveTimeout() time.Duration {
	if s.Timeout > 0 {
		return s.Timeout
	}
	return DefaultTimeout
}

func validID(id string) bool {
	if len(id) < 2 || len(id) > 63 {
		return false
	}
	for i, c := range id {
		switch {
		case c >= 'a' && c <= 'z':
		case c >= '0' && c <= '9' && i > 0:
		case c == '-' && i > 0:
		default:
			return false
		}
	}
	return true
}

// Entry is a read-only projection of a registered agent for listings.
type Entry struct {
	ID                string            `json:"id"`
	Name              string            `json:"name"`
	Provider          string            `json:"provider"`
	Executable        string            `json:"executable"`
	Arguments         []string          `json:"arguments,omitempty"`
	Timeout           string            `json:"timeout,omitempty"`
	Departments       []string          `json:"departments,omitempty"`
	Default           bool              `json:"default"`
	DepartmentDefault bool              `json:"department_default,omitempty"`
	FallbackID        string            `json:"fallback_id,omitempty"`
	Env               []string          `json:"env,omitempty"`
	Adapter           map[string]string `json:"adapter,omitempty"`
	Capabilities      Capabilities      `json:"capabilities"`
}
