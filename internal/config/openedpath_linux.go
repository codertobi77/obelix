//go:build linux

package config

import (
	"fmt"
	"os"
	"path/filepath"
)

// openedFilePath returns the kernel's real path for the opened
// descriptor. Reading /proc/self/fd is not a re-resolution of the
// user-supplied path: it names the file the process actually holds, so a
// symlink or rename race cannot make classification disagree with the
// bytes that will be decoded.
func openedFilePath(f *os.File) (string, bool) {
	if f == nil {
		return "", false
	}
	p, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", f.Fd()))
	if err != nil || !filepath.IsAbs(p) {
		return "", false
	}
	return p, true
}
