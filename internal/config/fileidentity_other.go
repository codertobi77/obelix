//go:build !unix

package config

import "os"

// fileLinkCount is unavailable on this platform. Provenance then relies
// on the descriptor real path when the OS exposes it, and on the
// identity scan otherwise; the guarantee is identical, at the cost of a
// project-tree metadata scan for external configuration files.
func fileLinkCount(os.FileInfo) (uint64, bool) {
	return 0, false
}
