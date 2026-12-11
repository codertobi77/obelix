package storage

import "strings"

// timeOrder returns the SQL ORDER BY body for a stored timestamp column.
//
// The first key is the instant truncated to a whole UTC second, rendered as
// a fixed-width string. SQLite's strftime parses the historical RFC 3339
// forms (variable-width fractions, offsets, a space instead of "T") and
// normalizes them to UTC, so unlike the raw text this key always compares
// chronologically.
//
// The second key is the fractional second as a REAL. It is built by
// prefixing the text after the dot with "0.", which makes SQLite consume the
// digit run and stop at any terminator ("Z", "+", "-", end of string). This
// preserves every fractional digit a stored value actually has, including
// legacy values shorter than nine digits, instead of the millisecond
// precision of julianday(). Nine fractional digits are ordered exactly:
// double precision is about 2e-16, far below the 1e-9 nanosecond step.
//
// Ties are broken by the supplied columns (normally id), which gives every
// query a deterministic total order even for equal instants. No schema or
// data migration is involved; existing databases keep their exact text.
func timeOrder(column string, descending bool, ties ...string) string {
	direction := ""
	if descending {
		direction = " DESC"
	}
	parts := []string{
		"strftime('%Y-%m-%dT%H:%M:%S', " + column + ")" + direction,
		"CASE WHEN instr(" + column + ", '.') > 0 THEN CAST('0.' || substr(" + column + ", instr(" + column + ", '.') + 1) AS REAL) ELSE 0 END" + direction,
	}
	for _, tie := range ties {
		parts = append(parts, tie+direction)
	}
	return strings.Join(parts, ", ")
}
