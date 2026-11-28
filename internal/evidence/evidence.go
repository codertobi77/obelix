// Package evidence evaluates the deterministic exit criteria of a
// workflow step against the artifacts a run produced. Evidence is
// recorded in the database; an agent's own claims are never trusted: only
// checks executed by ΦBelix or a human approval can turn a criterion into
// a valid proof.
package evidence

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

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
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].CreatedAt > candidates[j].CreatedAt })
	latest := candidates[0]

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
// the start of a line: this keeps an agent from satisfying the check by
// merely echoing the mission, whose criteria enumeration quotes the
// expected section names inline. Other markers are matched as substrings.
func contentHasMarker(content, want string) bool {
	if !strings.HasPrefix(want, "#") {
		return strings.Contains(content, want)
	}
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(strings.TrimRight(line, "\r"), want) {
			return true
		}
	}
	return false
}

// safeJoin resolves rel under root and refuses anything that would escape
// the project directory, including through symlinks. Artifact paths come
// from the database, but they are treated as untrusted data.
func safeJoin(root, rel string) (string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("resolve project root: %w", err)
	}
	if resolvedRoot, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = resolvedRoot
	}
	full := filepath.Join(absRoot, rel)
	if resolved, err := filepath.EvalSymlinks(full); err == nil {
		full = resolved
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("resolve %q: %w", rel, err)
	}
	inside, err := filepath.Rel(absRoot, full)
	if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) || filepath.IsAbs(inside) {
		return "", fmt.Errorf("path %q escapes the project directory", rel)
	}
	return full, nil
}
