// Package evidence evaluates the deterministic exit criteria of a
// workflow step against the artifacts a run produced. Evidence is
// recorded in the database; an agent's own claims are never trusted: only
// checks executed by ΦBelix or a human approval can turn a criterion into
// a valid proof.
package evidence

import (
	"fmt"
	"os"
	"strings"

	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/storage"
	"github.com/obelix-agency/obelix/internal/workflow"
)

// Result is the outcome of one deterministic check.
type Result struct {
	Criterion string `json:"criterion"`
	Mechanism string `json:"mechanism"`
	Status    string `json:"status"` // passed | failed
	Detail    string `json:"detail"`
}

// Evaluate runs every check against the artifacts recorded for the run.
// It is read-only: the caller persists the results inside the state
// transition transaction. An unknown check kind is an error (definitions
// must be validated, not silently skipped).
func Evaluate(proj *storage.Project, runID string, checks []workflow.Check, store *storage.Store) ([]Result, error) {
	artifacts, err := store.ListArtifacts(proj.ID)
	if err != nil {
		return nil, fmt.Errorf("evidence: list artifacts: %w", err)
	}
	results := make([]Result, 0, len(checks))
	for _, check := range checks {
		res, err := evaluateOne(proj, runID, check, artifacts)
		if err != nil {
			return nil, err
		}
		results = append(results, res)
	}
	return results, nil
}

func evaluateOne(proj *storage.Project, runID string, check workflow.Check, artifacts []storage.Artifact) (Result, error) {
	switch check.Kind {
	case workflow.CheckArtifactExists:
		return checkArtifactExists(proj, runID, check, artifacts)
	default:
		return Result{}, fmt.Errorf("evidence: unknown check kind %q for criterion %q", check.Kind, check.Criterion)
	}
}

func checkArtifactExists(proj *storage.Project, runID string, check workflow.Check, artifacts []storage.Artifact) (Result, error) {
	// Latest artifact of the expected kind produced by this run: retries
	// supersede earlier attempts.
	candidates := make([]storage.Artifact, 0, 1)
	for _, a := range artifacts {
		if a.RunID == runID && a.Kind == check.Artifact {
			candidates = append(candidates, a)
		}
	}
	if len(candidates) == 0 {
		return Result{
			Criterion: check.Criterion,
			Mechanism: check.Kind,
			Status:    storage.EvidenceFailed,
			Detail:    fmt.Sprintf("no artifact of kind %q was produced by this run", check.Artifact),
		}, nil
	}
	// ListArtifacts already returns the project's artifacts in storage
	// chronological order (exact instant, then id). The last matching row
	// is therefore the latest one. Re-sorting here with a different key
	// would contradict the SQL order and make ties arbitrary, so the
	// caller's order is authoritative.
	latest := candidates[len(candidates)-1]

	full, err := safeJoin(proj.RootPath, latest.Path)
	if err != nil {
		return Result{}, fmt.Errorf("evidence: %w", err)
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return Result{
			Criterion: check.Criterion,
			Mechanism: check.Kind,
			Status:    storage.EvidenceFailed,
			Detail:    fmt.Sprintf("artifact %q exists in the database but its file is unreadable: %v", latest.Path, err),
		}, nil
	}
	content := string(data)

	var missing []string
	for _, want := range check.Contains {
		if !contentHasMarker(content, want) {
			missing = append(missing, want)
		}
	}
	if len(missing) > 0 {
		return Result{
			Criterion: check.Criterion,
			Mechanism: check.Kind,
			Status:    storage.EvidenceFailed,
			Detail:    fmt.Sprintf("artifact %q is missing required sections: %s", latest.Path, strings.Join(missing, ", ")),
		}, nil
	}
	return Result{
		Criterion: check.Criterion,
		Mechanism: check.Kind,
		Status:    storage.EvidencePassed,
		Detail:    fmt.Sprintf("artifact %q contains all required sections", latest.Path),
	}, nil
}

// contentHasMarker reports whether the artifact contains a required
// marker. Markdown section headers (lines starting with #) must appear at
// the start of a line and match the whole heading line: this keeps an agent
// from satisfying the check by merely echoing the mission, whose criteria
// enumeration quotes the expected section names inline, and from passing a
// longer heading such as "## Objectives and scope" when "## Objectives" was
// required. Headings inside fenced code blocks are ignored, and an optional
// ATX closing sequence ("## Objectives ##") is normalized away. Other
// markers are matched as substrings.
func contentHasMarker(content, want string) bool {
	want = strings.TrimSpace(want)
	if !strings.HasPrefix(want, "#") {
		return strings.Contains(content, want)
	}
	inFence := false
	fence := ""
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			marker := trimmed[:3]
			if !inFence {
				inFence, fence = true, marker
			} else if marker == fence {
				inFence, fence = false, ""
			}
			continue
		}
		if inFence {
			continue
		}
		if normalizeHeading(line) == want {
			return true
		}
	}
	return false
}

// normalizeHeading trims trailing whitespace and an optional ATX closing
// sequence ("## Section ##" → "## Section").
func normalizeHeading(line string) string {
	line = strings.TrimRight(line, " \t\r")
	trimmed := strings.TrimRight(line, "#")
	if trimmed != line && strings.HasSuffix(trimmed, " ") {
		line = strings.TrimRight(trimmed, " \t")
	}
	return line
}

// safeJoin resolves rel under the project root and refuses anything that
// would escape it, including through symlinks. Artifact paths come from
// the database, but they are treated as untrusted data.
func safeJoin(root, rel string) (string, error) {
	full, err := core.ResolveWithin(root, rel)
	if err != nil {
		return "", fmt.Errorf("path %q escapes the project directory: %w", rel, err)
	}
	return full, nil
}
