//go:build unix

package workflowdef

import (
	"os"
	"syscall"
)

// openNoFollow opens a definition without following a final symlink. The
// caller re-checks the descriptor (regular file, size) after opening.
func openNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
}
