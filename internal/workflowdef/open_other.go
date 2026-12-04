//go:build !unix

package workflowdef

import "os"

// openNoFollow is the portable fallback: the caller still re-checks the
// opened descriptor, but platforms without O_NOFOLLOW cannot refuse a
// symlink at open time.
func openNoFollow(path string) (*os.File, error) {
	return os.Open(path)
}
