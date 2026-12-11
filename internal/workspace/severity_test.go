package workspace

import "testing"

// TestFindingSeverityPolicyFailClosed is NEW-05 at the model level: only
// the known benign severities are non-blocking; empty, mis-cased and
// unknown values all block.
func TestFindingSeverityPolicyFailClosed(t *testing.T) {
	cases := []struct {
		severity string
		blocking bool
		valid    bool
	}{
		{SeverityInfo, false, true},
		{SeverityWarning, false, true},
		{SeverityBlocking, true, true},
		{"", true, false},
		{"BLOCKING", true, false},
		{"Blocking", true, false},
		{"fatal", true, false},
		{"error", true, false},
		{"none", true, false},
	}
	for _, tc := range cases {
		f := Finding{Kind: "k", Severity: tc.severity, Message: "m"}
		if got := f.IsBlocking(); got != tc.blocking {
			t.Errorf("severity %q IsBlocking = %v, want %v", tc.severity, got, tc.blocking)
		}
		if got := ValidSeverity(tc.severity); got != tc.valid {
			t.Errorf("ValidSeverity(%q) = %v, want %v", tc.severity, got, tc.valid)
		}
	}
}
