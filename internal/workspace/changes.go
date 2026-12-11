package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Finding severities. A blocking finding prevents the step from advancing;
// warnings are recorded for the human reviewer. The policy is fail-closed:
// any severity outside this closed set — empty, mis-cased, unknown, or
// produced by a future version this build does not understand — is treated
// as blocking (see Finding.IsBlocking), never as benign.
const (
	SeverityInfo     = "info"
	SeverityWarning  = "warning"
	SeverityBlocking = "blocking"
)

// ValidSeverity reports whether s is one of the severities this build
// understands.
func ValidSeverity(s string) bool {
	switch s {
	case SeverityInfo, SeverityWarning, SeverityBlocking:
		return true
	}
	return false
}

// IsBlocking reports whether the finding must prevent the step from
// advancing. Only the explicitly benign severities (info, warning) are
// non-blocking; every other value fails closed as blocking.
func (f Finding) IsBlocking() bool {
	switch f.Severity {
	case SeverityInfo, SeverityWarning:
		return false
	}
	return true
}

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
	WorkspaceID    string   `json:"workspace_id"`
	Mode           string   `json:"mode"`
	Path           string   `json:"path"`
	Added          []Change `json:"added,omitempty"`
	Modified       []Change `json:"modified,omitempty"`
	Deleted        []Change `json:"deleted,omitempty"`
	Renamed        []Change `json:"renamed,omitempty"`
	Patch          string   `json:"patch,omitempty"`
	PatchSHA256    string   `json:"patch_sha256,omitempty"`
	PatchTruncated bool     `json:"patch_truncated,omitempty"`
	// BaselineHash is the inventory hash of the workspace tree before
	// the agent ran: Snapshot.Hash() over every file's path, SHA-256,
	// size and mode, plus directory entries — an inventory digest, not
	// a single file's hash. It is created at workspace Prepare, persisted
	// as workspace_snapshots.inventory_hash (change_sets has no such
	// column), and re-attached when a change set is rebuilt from storage
	// (ChangeSetFromStoredWithBaseline) and at export. AfterHash is the
	// same digest over the tree at capture. A divergence means the tree
	// changed outside the captured file rows; the per-file hashes remain
	// the binding evidence for exported content.
	BaselineHash string    `json:"baseline_hash"`
	AfterHash    string    `json:"after_hash"`
	Findings     []Finding `json:"findings,omitempty"`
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
		if f.IsBlocking() {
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
			cs.PatchTruncated = true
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
	if cs == nil {
		return fmt.Errorf("export: nil change set")
	}
	if strings.TrimSpace(dir) == "" {
		return fmt.Errorf("export directory is required")
	}
	base, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if err := checkExportDestination(base); err != nil {
		return err
	}
	type item struct {
		change Change
		source string
	}
	var items []item
	for _, change := range cs.Files() {
		rel := filepath.FromSlash(change.Path)
		if !safeRel(rel) {
			return fmt.Errorf("refusing to export unsafe path %q", change.Path)
		}
		source := filepath.Join(cs.Path, rel)
		if !within(cs.Path, source) {
			return fmt.Errorf("refusing to export %q outside the workspace", change.Path)
		}
		if change.Status == "deleted" {
			if _, err := os.Lstat(source); err == nil {
				return fmt.Errorf("export %s: deleted file exists again in the workspace", change.Path)
			}
			continue
		}
		if change.Mode == "symlink" {
			return fmt.Errorf("refusing to export symlink %q", change.Path)
		}
		info, err := os.Lstat(source)
		if err != nil {
			return fmt.Errorf("export %s: %w", change.Path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("refusing to export non-regular file %q", change.Path)
		}
		if info.Size() != change.Size {
			return fmt.Errorf("export %s: size changed since capture (%d bytes, recorded %d)", change.Path, info.Size(), change.Size)
		}
		sum, _, err := hashFile(source, info.Size())
		if err != nil {
			return fmt.Errorf("export %s: %w", change.Path, err)
		}
		if change.SHA256 != "" && sum != change.SHA256 {
			return fmt.Errorf("export %s: content changed since capture", change.Path)
		}
		items = append(items, item{change: change, source: source})
	}

	parent := filepath.Dir(base)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(parent, ".obelix-export-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	for _, it := range items {
		target := filepath.Join(tmp, "files", filepath.FromSlash(it.change.Path))
		if !within(tmp, target) {
			return fmt.Errorf("refusing to export %q outside the destination", it.change.Path)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		if err := copyVerifiedFile(it.source, target, it.change.SHA256); err != nil {
			return fmt.Errorf("export %s: %w", it.change.Path, err)
		}
	}
	if err := writeExclusive(filepath.Join(tmp, "patch.diff"), []byte(cs.Patch)); err != nil {
		return err
	}
	manifest, err := json.MarshalIndent(cs, "", "  ")
	if err != nil {
		return err
	}
	if err := writeExclusive(filepath.Join(tmp, "manifest.json"), append(manifest, '\n')); err != nil {
		return err
	}
	return publishExportDir(tmp, base)
}

// checkExportDestination refuses symlinked destination components and
// a destination that already exists with content.
func checkExportDestination(base string) error {
	parts := strings.Split(base, string(filepath.Separator))
	cur := string(filepath.Separator)
	for _, part := range parts {
		if part == "" {
			continue
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			break
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing export destination with symlinked component %q", cur)
		}
	}
	info, err := os.Lstat(base)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("export destination %q exists and is not a directory", base)
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("export destination %q already exists and is not empty", base)
	}
	return nil
}

// publishExportDir atomically renames a completed temporary export
// into place. An existing empty destination directory is replaced.
func publishExportDir(tmp, base string) error {
	if _, err := os.Lstat(base); err == nil {
		if err := os.Remove(base); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(tmp, base); err != nil {
		_ = os.MkdirAll(base, 0o755)
		return err
	}
	return nil
}

func writeExclusive(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// copyVerifiedFile streams one regular file to an exclusive
// destination, recomputing its hash during the copy.
func copyVerifiedFile(source, target, wantSHA string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("source is not a regular file")
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(out, h), in); err != nil {
		out.Close()
		os.Remove(target)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(target)
		return err
	}
	if wantSHA != "" && hex.EncodeToString(h.Sum(nil)) != wantSHA {
		os.Remove(target)
		return fmt.Errorf("content changed during export")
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
