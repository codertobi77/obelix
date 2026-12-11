//go:build unix

package config

import (
	"os"
	"syscall"
)

// fileLinkCount returns the hard-link count of the opened file. It is
// used to prove that a regular file cannot alias a project entry; when
// the platform does not expose the count the caller falls back to the
// identity scan.
func fileLinkCount(info os.FileInfo) (uint64, bool) {
	if info == nil {
		return 0, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint64(st.Nlink), true
}
