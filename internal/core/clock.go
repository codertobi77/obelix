package core

import "time"

// Clock returns the current time. Services depend on it instead of calling
// time.Now directly so that time-dependent behavior stays testable.
type Clock func() time.Time

// SystemClock returns the real system clock.
func SystemClock() Clock {
	return func() time.Time { return time.Now() }
}

// FormatTime renders t in the canonical RFC 3339 UTC form used by storage.
func FormatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}
