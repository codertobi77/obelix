package core

import "time"

// Clock returns the current time. Services depend on it instead of calling
// time.Now directly so that time-dependent behavior stays testable.
type Clock func() time.Time

// SystemClock returns the real system clock.
func SystemClock() Clock {
	return func() time.Time { return time.Now() }
}

// FormatTime renders t in the canonical RFC 3339 UTC form used by storage:
// a fixed nine-digit fractional second, so the string's lexicographic order
// is always its chronological order.
//
// Ordering contract (N-09, A5-03): SQLite's julianday() keeps only
// millisecond precision, so time-ordered queries do not use it. They order
// by the UTC whole-second form produced by strftime(), then by the exact
// fractional second extracted from the stored text, then by a deterministic
// tie-breaker. This also orders legacy variable-width RFC 3339 values and
// timestamps carrying an offset; the guaranteed precision is nanoseconds for
// rows written by FormatTime and the precision actually present in legacy
// rows.
func FormatTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000000000Z")
}
