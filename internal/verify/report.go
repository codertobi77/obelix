package verify

import (
	"fmt"
	"strings"
)

// Markdown renders a bounded, human-readable verification report. It never
// contains environment values or secret matches: a detail line holds a path
// and a line number only.
func (r *Report) Markdown(step string) string {
	if r == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("# Verification report\n\n")
	fmt.Fprintf(&b, "- step: `%s`\n", step)
	fmt.Fprintf(&b, "- verification: `%s`\n", r.ID)
	fmt.Fprintf(&b, "- status: `%s`\n", r.Status)
	fmt.Fprintf(&b, "- required failures: %d\n", r.RequiredFailed)
	if !r.StartedAt.IsZero() {
		fmt.Fprintf(&b, "- started: %s\n", r.StartedAt.UTC().Format("2006-01-02T15:04:05Z"))
	}
	if !r.FinishedAt.IsZero() {
		fmt.Fprintf(&b, "- finished: %s\n", r.FinishedAt.UTC().Format("2006-01-02T15:04:05Z"))
	}
	if len(r.Results) == 0 {
		b.WriteString("\nNo check was configured for this step.\n")
		return b.String()
	}
	b.WriteString("\n## Checks\n\n")
	b.WriteString("| check | type | required | status | summary |\n")
	b.WriteString("| --- | --- | --- | --- | --- |\n")
	for _, res := range r.Results {
		required := "no"
		if res.Required {
			required = "yes"
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n",
			escapeCell(res.CheckID), escapeCell(res.Type), required, res.Status, escapeCell(res.Summary))
	}
	failed := r.Failures()
	if len(failed) == 0 {
		b.WriteString("\nEvery required check passed.\n")
		return b.String()
	}
	b.WriteString("\n## Blocking failures\n\n")
	for _, res := range failed {
		fmt.Fprintf(&b, "- `%s`: %s\n", res.CheckID, res.Summary)
		for _, detail := range res.Details {
			fmt.Fprintf(&b, "  - %s\n", detail)
		}
	}
	b.WriteString("\nA required failure cannot be promoted by approval: the step is not complete.\n")
	return b.String()
}

func escapeCell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	if s == "" {
		return "—"
	}
	return s
}
