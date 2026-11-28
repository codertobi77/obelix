//go:build !unix

package orchestration

// acquireFlock is unavailable outside unix platforms: the engine refuses
// to execute rather than running without crash-safe mutual exclusion.
func acquireFlock(path string) (func() error, error) {
	return nil, ErrLockUnsupported
}
