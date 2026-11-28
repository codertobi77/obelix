//go:build unix

package orchestration

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// acquireFlock takes an exclusive, non-blocking advisory lock on path.
// The lock is released by the kernel when the process dies (including
// SIGKILL), which makes crash recovery immune to PID reuse. The returned
// release function closes the file descriptor; the lock file itself is
// left in place, re-locking it works for future runs. File descriptors
// are close-on-exec so child agent processes never inherit the lock.
func acquireFlock(path string) (func() error, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock %s: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("%w: %s", ErrLockHeld, filepath.Base(path))
	}
	return f.Close, nil
}
