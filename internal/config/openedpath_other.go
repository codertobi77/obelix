//go:build !linux

package config

import "os"

// openedFilePath is not available on this platform. Classification then
// falls back to lexical containment and the descriptor identity scan,
// which still binds provenance to the file that is decoded.
func openedFilePath(*os.File) (string, bool) {
	return "", false
}
