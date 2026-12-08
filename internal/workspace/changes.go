package workspace

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Finding severities. A blocking finding prevents the step from advancing;
// warnings are recorded for the human reviewer.
const (
	SeverityInfo     = "info"
	SeverityWarning  = "warning"
	SeverityBlocking = "blocking"
)

// Change is one created, modified, deleted or renamed file.
type Change struct {
	Path           string `json:"path"`
	PreviousPath   string `json:"previous_path,omitempty"`
	Status         string `json:"status"`
	Binary         bool   `json:"binary,omitempty"`
	Mode           string `json:"mode,omitempty"`
	Size           int64  `json:"size,omitempty"`
	SHA256         string `json:"sha256,omitempty"`
	PreviousSHA256 string `json:"previous_sha256,omitempty"`
	Patch          string `json:"patch,omitempty"`
	Note           string `json:"note,omitempty"`
}

// Finding is one change-set policy observation.
type Finding struct {
	Kind     string `json:"kind"`
	Severity string `json:"severity"`
	Path     string `json:"path,omitempty"`
	Message  string `json:"message"`
}

// ChangeSet is the deterministic description of what an attempt changed.
type ChangeSet struct {
	WorkspaceID    string    `json:"workspace_id"`
	Mode           string    `json:"mode"`
	Path           string    `json:"path"`
	Added          []Change  `json:"added,omitempty"`
	Modified       []Change  `json:"modified,omitempty"`
	Deleted        []Change  `json:"deleted,omitempty"`
	Renamed        []Change  `json:"renamed,omitempty"`
	Patch          string    `json:"patch,omitempty"`
	PatchSHA256    string    `json:"patch_sha256,omitempty"`
	PatchTruncated bool      `json:"patch_truncated,omitempty"`
	BaselineHash   string    `json:"baseline_hash"`
	AfterHash      string    `json:"after_hash"`
	Findings       []Finding `json:"findings,omitempty"`
}

// Files returns every change in a deterministic order.
func (cs *ChangeSet) Files() []Change {
	if cs == nil {
		return nil
	}
	out := make([]Change, 0, len(cs.Added)+len(cs.Modified)+len(cs.Deleted)+len(cs.Renamed))
	out = append(out, cs.Added...)
	out = append(out, cs.Modified...)
	out = append(out, cs.Deleted...)
	out = append(out, cs.Renamed...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path == out[j].Path {
			return out[i].PreviousPath < out[j].PreviousPath
		}
		return out[i].Path < out[j].Path
	})
	return out
}

// Counts returns the four change categories.
func (cs *ChangeSet) Counts() (added, modified, deleted, renamed int) {
	if cs == nil {
		return
	}
	return len(cs.Added), len(cs.Modified), len(cs.Deleted), len(cs.Renamed)
}

// Blocking returns the findings that prevent the step from advancing.
func (cs *ChangeSet) Blocking() []Finding {
	var out []Finding
	for _, f := range cs.Findings {
		if f.Severity == SeverityBlocking {
			out = append(out, f)
		}
	}
	return out
}

// maxChangeSetPatch bounds the total patch persisted in one change set.
const maxChangeSetPatch = 4 << 20 // 4 MiB

// buildPatch concatenates the per-file patches in deterministic order. The
// total is bounded: a large change set stays inspectable and SQLite never
// receives an unbounded blob.
func (cs *ChangeSet) buildPatch() string {
	var b strings.Builder
	b.WriteString("# ΦBelix change set\n")
	b.WriteString(fmt.Sprintf("# workspace: %s (%s)\n", cs.WorkspaceID, cs.Mode))
	truncated := false
	for _, change := range cs.Files() {
		if change.Patch == "" {
			continue
		}
		if b.Len()+len(change.Patch)+2 > maxChangeSetPatch {
			truncated = true
			break
		}
		b.WriteString("\n")
		b.WriteString(change.Patch)
		if !strings.HasSuffix(change.Patch, "\n") {
			b.WriteString("\n")
		}
	}
	if truncated {
		b.WriteString("\n# patch truncated: the change set exceeds the stored budget\n")
	}
	return b.String()
}

// policyFindings flags sensitive files and unusually large change sets.
// Sensitivity is a warning for the human reviewer, not an automatic
// rejection: the whole point of the change set is to make it inspectable.
func (cs *ChangeSet) policyFindings() []Finding {
	var findings []Finding
	files := cs.Files()
	for _, change := range files {
		if sensitivePath(change.Path) {
			findings = append(findings, Finding{
				Kind: "sensitive-file", Severity: SeverityWarning, Path: change.Path,
				Message: "sensitive file changed; review before merging",
			})
		}
		if change.Mode == "symlink" {
			findings = append(findings, Finding{
				Kind: "symlink", Severity: SeverityWarning, Path: change.Path,
				Message: "symlink changed; its target was recorded but never followed",
			})
		}
	}
	if len(files) > 200 {
		findings = append(findings, Finding{
			Kind: "large-change", Severity: SeverityWarning,
			Message: fmt.Sprintf("%d files changed in one attempt", len(files)),
		})
	}
	if change := cs.Patch; int64(len(change)) > 1<<20 {
		findings = append(findings, Finding{
			Kind: "large-patch", Severity: SeverityWarning,
			Message: fmt.Sprintf("patch is %d bytes", len(change)),
		})
	}
	if len(cs.Deleted) > 50 {
		findings = append(findings, Finding{
			Kind: "many-deletions", Severity: SeverityWarning,
			Message: fmt.Sprintf("%d files deleted in one attempt", len(cs.Deleted)),
		})
	}
	return findings
}

func sensitivePath(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	switch {
	case base == ".env" || strings.HasPrefix(base, ".env."):
		return true
	case base == "id_rsa" || base == "id_ed25519" || strings.HasPrefix(base, "id_rsa."):
		return true
	case strings.HasSuffix(base, ".pem") || strings.HasSuffix(base, ".key") ||
		strings.HasSuffix(base, ".p12") || strings.HasSuffix(base, ".pfx"):
		return true
	case base == "credentials" || strings.HasPrefix(base, "credentials."):
		return true
	case strings.HasPrefix(base, "secrets"):
		return true
	}
	lower := strings.ToLower(filepath.ToSlash(path))
	return strings.HasPrefix(lower, ".github/workflows/")
}

// SummaryMarkdown renders the artifact attached to the step. The full
// patch stays in the change set row and in the exported directory.
func (cs *ChangeSet) SummaryMarkdown(projectID, runID, step string) string {
	added, modified, deleted, renamed := cs.Counts()
	var b strings.Builder
	b.WriteString("## Change set\n\n")
	fmt.Fprintf(&b, "- Project: %s\n- Run: %s\n- Step: %s\n", projectID, runID, step)
	fmt.Fprintf(&b, "- Workspace: %s (%s)\n", cs.Path, cs.Mode)
	fmt.Fprintf(&b, "- Baseline: %s\n- After: %s\n", cs.BaselineHash, cs.AfterHash)
	fmt.Fprintf(&b, "- Files: %d created, %d modified, %d deleted, %d renamed\n", added, modified, deleted, renamed)
	fmt.Fprintf(&b, "- Patch sha256: %s\n", cs.PatchSHA256)
	b.WriteString("\n### Changed files\n\n")
	for _, change := range cs.Files() {
		fmt.Fprintf(&b, "- `%s` — %s", change.Path, change.Status)
		if change.PreviousPath != "" {
			fmt.Fprintf(&b, " from `%s`", change.PreviousPath)
		}
		if change.Binary {
			b.WriteString(" (binary)")
		}
		if change.Note != "" {
			fmt.Fprintf(&b, " (%s)", change.Note)
		}
		b.WriteString("\n")
	}
	if len(cs.Findings) > 0 {
		b.WriteString("\n### Findings\n\n")
		for _, finding := range cs.Findings {
			fmt.Fprintf(&b, "- [%s] %s", finding.Severity, finding.Kind)
			if finding.Path != "" {
				fmt.Fprintf(&b, " `%s`", finding.Path)
			}
			fmt.Fprintf(&b, ": %s\n", finding.Message)
		}
	}
	return b.String()
}

// Export writes the patch, a manifest and the changed files under dir. The
// export is explicit: ΦBelix never merges, commits or pushes it.
func (cs *ChangeSet) Export(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return fmt.Errorf("export directory is required")
	}
	base, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(base, "patch.diff"), []byte(cs.Patch), 0o600); err != nil {
		return err
	}
	manifest, err := json.MarshalIndent(cs, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(base, "manifest.json"), append(manifest, '\n'), 0o600); err != nil {
		return err
	}
	for _, change := range cs.Files() {
		if change.Status == "deleted" {
			continue
		}
		rel := filepath.FromSlash(change.Path)
		if !safeRel(rel) {
			return fmt.Errorf("refusing to export unsafe path %q", change.Path)
		}
		target := filepath.Join(base, "files", rel)
		if !within(base, target) {
			return fmt.Errorf("refusing to export %q outside the destination", change.Path)
		}
		source := filepath.Join(cs.Path, rel)
		data, err := os.ReadFile(source)
		if err != nil {
			return fmt.Errorf("export %s: %w", change.Path, err)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(target, data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func safeRel(path string) bool {
	if path == "" || filepath.IsAbs(path) {
		return false
	}
	clean := filepath.Clean(path)
	return clean != ".." && !strings.HasPrefix(clean, ".."+string(filepath.Separator))
}

func within(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// patchNames builds the unified-diff labels for one change.
func patchNames(status, previous, path string) string {
	if status == "created" {
		return "/dev/null"
	}
	label := path
	if previous != "" {
		label = previous
	}
	return "a/" + label
}
