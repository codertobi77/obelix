// Package core provides small building blocks shared across ΦBelix packages.
package core

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"
)

// NewID returns a short, sortable, unique identifier with the given prefix,
// e.g. "prj_1930a1b2c3d4e5f6...". It combines the current Unix time in
// nanoseconds with 8 random bytes, both hex-encoded. The time prefix keeps
// IDs chronologically sortable; the random suffix avoids collisions.
func NewID(prefix string) string {
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return fmt.Sprintf("%s_%x", prefix, time.Now().UnixNano())
	}
	return fmt.Sprintf("%s_%x%s", prefix, time.Now().UnixNano(), hex.EncodeToString(rnd[:]))
}
