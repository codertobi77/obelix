package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// exportFixture builds a workspace with one file per change category and the
// matching change set (including integrity metadata and findings).
func exportFixture(t *testing.T) (*ChangeSet, string) {
	t.Helper()
	ws := t.TempDir()
	write := func(name, content string) Change {
		t.Helper()
		if err := os.WriteFile(filepath.Join(ws, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return Change{
			Path: name, Status: "modified", Mode: "0644",
			Size: int64(len(content)), SHA256: sha256Hex([]byte(content)),
		}
	}

	added := write("added.txt", "new\n")
	added.Status = "created"
	added.Patch = "+new\n"
	modified := write("modified.txt", "changed\n")
	modified.Patch = "-old\n+changed\n"
	renamed := write("renamed.txt", "renamed\n")
	renamed.Status = "renamed"
	renamed.PreviousPath = "old.txt"
	renamed.Patch = "rename old.txt -> renamed.txt\n"

	cs := &ChangeSet{
		WorkspaceID: "wsp_export", Mode: ModeCopy, Path: ws,
		Added:    []Change{added},
		Modified: []Change{modified},
		Renamed:  []Change{renamed},
		Deleted:  []Change{{Path: "deleted.txt", Status: "deleted", SHA256: sha256Hex([]byte("gone\n"))}},
		Findings: []Finding{{
			Kind: "sensitive-file", Severity: SeverityWarning,
			Path: "added.txt", Message: "review before merging",
		}},
		BaselineHash: "baseline-hash", AfterHash: "after-hash",
	}
	cs.Patch = "# ΦBelix change set\n\n+new\n-changed\n"
	cs.PatchSHA256 = sha256Hex([]byte(cs.Patch))
	return cs, ws
}

// TestChangeSetExportRoundTrip is SUBQ-05: the exported directory must
// reproduce the stored change set exactly, integrity metadata included.
func TestChangeSetExportRoundTrip(t *testing.T) {
	cs, _ := exportFixture(t)
	dir := filepath.Join(t.TempDir(), "export")
	if err := cs.Export(dir); err != nil {
		t.Fatalf("Export: %v", err)
	}

	manifestData, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var restored ChangeSet
	if err := json.Unmarshal(manifestData, &restored); err != nil {
		t.Fatalf("manifest is not valid JSON: %v", err)
	}
	if !reflect.DeepEqual(&restored, cs) {
		t.Fatalf("manifest round trip mismatch:\n got %+v\nwant %+v", restored, *cs)
	}

	patch, err := os.ReadFile(filepath.Join(dir, "patch.diff"))
	if err != nil {
		t.Fatalf("read patch: %v", err)
	}
	if string(patch) != cs.Patch {
		t.Errorf("patch.diff = %q, want %q", patch, cs.Patch)
	}

	for _, change := range cs.Files() {
		target := filepath.Join(dir, "files", change.Path)
		switch change.Status {
		case "deleted":
			if _, err := os.Stat(target); !os.IsNotExist(err) {
				t.Errorf("deleted file %q was exported", change.Path)
			}
		default:
			data, err := os.ReadFile(target)
			if err != nil {
				t.Errorf("exported file %q: %v", change.Path, err)
				continue
			}
			if sha256Hex(data) != change.SHA256 {
				t.Errorf("exported file %q does not match its captured hash", change.Path)
			}
		}
	}
}

// TestChangeSetExportPreservesTruncationAndFindings proves the exporter
// never presents a truncated patch as complete and never drops findings.
func TestChangeSetExportPreservesTruncationAndFindings(t *testing.T) {
	cs, _ := exportFixture(t)
	cs.Patch = "# ΦBelix change set\n\n# patch truncated: the change set exceeds the stored budget\n"
	cs.PatchSHA256 = sha256Hex([]byte(cs.Patch))
	cs.PatchTruncated = true
	dir := filepath.Join(t.TempDir(), "export")
	if err := cs.Export(dir); err != nil {
		t.Fatalf("Export: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var restored ChangeSet
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	if !restored.PatchTruncated {
		t.Error("patch_truncated flag was lost")
	}
	if len(restored.Findings) != 1 || restored.Findings[0].Kind != "sensitive-file" {
		t.Errorf("findings were lost: %+v", restored.Findings)
	}
	if !strings.Contains(restored.Patch, "patch truncated") {
		t.Errorf("truncated patch lost its marker: %q", restored.Patch)
	}
}

// TestChangeSetExportRefusesChangedWorkspace proves export is bound to the
// captured hashes: content changed after capture is never exported.
func TestChangeSetExportRefusesChangedWorkspace(t *testing.T) {
	cs, ws := exportFixture(t)
	if err := os.WriteFile(filepath.Join(ws, "modified.txt"), []byte("tamperd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := cs.Export(filepath.Join(t.TempDir(), "export"))
	if err == nil || !strings.Contains(err.Error(), "content changed since capture") {
		t.Fatalf("tampered workspace must be refused, got %v", err)
	}

	cs, ws = exportFixture(t)
	if err := os.WriteFile(filepath.Join(ws, "deleted.txt"), []byte("gone\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err = cs.Export(filepath.Join(t.TempDir(), "export"))
	if err == nil || !strings.Contains(err.Error(), "deleted file exists again") {
		t.Fatalf("resurrected deleted file must be refused, got %v", err)
	}
}

// TestChangeSetExportRefusesDuplicatePaths proves the exporter never
// silently merges two changes that claim the same destination path.
func TestChangeSetExportRefusesDuplicatePaths(t *testing.T) {
	cs, ws := exportFixture(t)
	content := "duplicate\n"
	if err := os.WriteFile(filepath.Join(ws, "dup.txt"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	change := Change{
		Path: "dup.txt", Status: "modified", Mode: "0644",
		Size: int64(len(content)), SHA256: sha256Hex([]byte(content)),
	}
	cs.Added = append(cs.Added, change)
	cs.Modified = append(cs.Modified, change)
	if err := cs.Export(filepath.Join(t.TempDir(), "export")); err == nil {
		t.Fatal("duplicate change paths must be refused, not merged")
	}
}

// TestChangeSetExportRefusesExistingDestination keeps the explicit export
// semantics: an existing directory is never merged into or overwritten.
func TestChangeSetExportRefusesExistingDestination(t *testing.T) {
	cs, _ := exportFixture(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cs.Export(dir); err == nil {
		t.Fatal("export into an existing directory must fail")
	}
	if _, err := os.Stat(filepath.Join(dir, "keep.txt")); err != nil {
		t.Fatal("existing destination content was modified")
	}
}
