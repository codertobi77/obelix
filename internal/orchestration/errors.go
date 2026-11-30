package orchestration

import (
	"errors"
	"fmt"
)

// ErrNoAgent is returned before anything is created when no external
// agent is configured.
var ErrNoAgent = errors.New("no agent configured: set agent.executable in the configuration to enable execution")

// ErrLockHeld is returned when an execution lock is held by another live
// process: the run must not be started or resumed twice.
var ErrLockHeld = errors.New("execution lock is held by another process")

// ErrLockUnsupported is returned on platforms without file locking; the
// engine refuses to execute rather than running unguarded.
var ErrLockUnsupported = errors.New("execution locking is not supported on this platform")

// ErrParallelUnsupported is returned when the configuration asks for more
// than one parallel task; v0.3 executes sequentially only.
var ErrParallelUnsupported = errors.New("parallel execution is not implemented in v0.3: execution.max_parallel_tasks must be 1")

// ErrUpstreamMissing is returned when a reference deliverable an earlier
// validated step should have produced is absent from the run.
var ErrUpstreamMissing = errors.New("upstream deliverable missing")

// ErrUpstreamIntegrity is returned when a reference deliverable cannot be
// read or its content does not match the recorded SHA-256.
var ErrUpstreamIntegrity = errors.New("upstream deliverable integrity check failed")

// SkillUnavailableError reports that the skill a step depends on could
// not be resolved or loaded. It is a typed error so the CLI can suggest
// concrete remediations (install gstack, fix gstack.path, or pass
// --no-skill to run on the department role alone).
type SkillUnavailableError struct {
	Skill  string
	Reason string
}

func (e *SkillUnavailableError) Error() string {
	return fmt.Sprintf("skill %q unavailable: %s", e.Skill, e.Reason)
}
