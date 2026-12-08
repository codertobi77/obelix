package artifact

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obelix-agency/obelix/internal/storage"
)

func TestDetectFormat(t *testing.T) {
	cases := []struct {
		name     string
		content  string
		declared Format
		want     Format
	}{
		{"json object", `{"a":1}`, "", JSON},
		{"json array", `[1,2,3]`, "", JSON},
		{"plain text", "hello world", "", Markdown},
		{"invalid json", `{"a":}`, "", Markdown},
		{"declared json wins", "not json", JSON, JSON},
		{"nul byte is binary", "a\x00b", "", Binary},
		{"declared text", "a\x00b", Text, Text},
	}
	for _, tc := range cases {
		if got := DetectFormat([]byte(tc.content), tc.declared); got != tc.want {
			t.Errorf("%s: DetectFormat = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestFormatExtensionAndMIME(t *testing.T) {
	cases := []struct {
		format Format
		ext    string
		mime   string
	}{
		{Markdown, ".md", "text/markdown; charset=utf-8"},
		{JSON, ".json", "application/json"},
		{Text, ".txt", "text/plain; charset=utf-8"},
		{Diff, ".diff", "text/x-diff; charset=utf-8"},
		{Binary, ".bin", "application/octet-stream"},
	}
	for _, tc := range cases {
		if got := tc.format.Extension(); got != tc.ext {
			t.Errorf("%q.Extension = %q, want %q", tc.format, got, tc.ext)
		}
		if got := tc.format.MIME(); got != tc.mime {
			t.Errorf("%q.MIME = %q, want %q", tc.format, got, tc.mime)
		}
	}
	if got := ParseFormat("patch"); got != Diff {
		t.Errorf("ParseFormat(patch) = %q, want diff", got)
	}
	if got := ParseFormat("unknown"); got != Markdown {
		t.Errorf("ParseFormat(unknown) = %q, want markdown", got)
	}
}

func TestSaveWithJSONRecordsFormatMIMEAndProvenance(t *testing.T) {
	svc, store, proj, root := newTestEnv(t)
	a, err := svc.SaveWith(proj, Options{
		Kind: "release-manifest", SubDir: "delivery", Content: `{"run":"run_1"}`, RunID: "run_1",
		Format: JSON,
		Provenance: Provenance{
			Producer: "obelix", Step: "delivery", TaskID: "tsk_1",
			AttemptID: "att_1", ChangeSetID: "chg_1", Source: "engine",
		},
	})
	if err != nil {
		t.Fatalf("SaveWith: %v", err)
	}
	if !strings.HasSuffix(a.Path, ".json") {
		t.Fatalf("path %q must end with .json", a.Path)
	}
	if a.Format != string(JSON) || a.MIME != JSON.MIME() {
		t.Errorf("format/mime = %q/%q", a.Format, a.MIME)
	}
	if a.Step != "delivery" || a.TaskID != "tsk_1" || a.AttemptID != "att_1" || a.ChangeSetID != "chg_1" {
		t.Errorf("provenance columns not persisted: %+v", a)
	}
	if a.Validation != "unvalidated" {
		t.Errorf("validation = %q, want unvalidated", a.Validation)
	}
	data, err := os.ReadFile(filepath.Join(root, a.Path))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"run":"run_1"}` {
		t.Errorf("content = %q", data)
	}
	stored, err := store.GetArtifact(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	var prov Provenance
	if err := json.Unmarshal([]byte(stored.Provenance), &prov); err != nil {
		t.Fatalf("provenance json: %v", err)
	}
	if prov.AgentID != "" || prov.Producer != "obelix" {
		t.Errorf("provenance = %+v", prov)
	}
}

func TestVerifyDetectsModifiedArtifact(t *testing.T) {
	svc, _, proj, root := newTestEnv(t)
	a, err := svc.Save(proj, "brief", "discovery", "original", "run_1")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Verify(proj, *a); err != nil {
		t.Fatalf("fresh artifact must verify: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, a.Path), []byte("TAMPERED"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := svc.Verify(proj, *a); err == nil || !strings.Contains(err.Error(), "content changed") {
		t.Fatalf("modified artifact must fail verification, got %v", err)
	}
}

func TestVerifyDetectsResizedArtifact(t *testing.T) {
	svc, _, proj, root := newTestEnv(t)
	a, err := svc.Save(proj, "brief", "discovery", "original", "run_1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, a.Path), []byte("longer than original"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := svc.Verify(proj, *a); err == nil || !strings.Contains(err.Error(), "size changed") {
		t.Fatalf("resized artifact must fail verification, got %v", err)
	}
}

func TestSaveWithRefusesTraversal(t *testing.T) {
	svc, _, proj, _ := newTestEnv(t)
	if _, err := svc.SaveWith(proj, Options{Kind: "../escape", SubDir: "", Content: "x"}); err == nil {
		t.Fatal("a kind escaping the directory must be refused")
	}
	if _, err := svc.SaveWith(proj, Options{Kind: "brief", SubDir: "../outside", Content: "x"}); err == nil {
		t.Fatal("a subdirectory escaping the project must be refused")
	}
}

func TestSnapshotInventoriesDirectory(t *testing.T) {
	svc, store, proj, root := newTestEnv(t)
	for _, name := range []string{"one", "two"} {
		if _, err := svc.Save(proj, name, "bundle", "# "+name+"\n", "run_1"); err != nil {
			t.Fatal(err)
		}
	}
	m, err := svc.Snapshot(proj, "bundle", "bundle", "run_1")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if m.FileCount != 2 {
		t.Errorf("file count = %d, want 2", m.FileCount)
	}
	if _, err := os.Stat(filepath.Join(root, m.Path)); err != nil {
		t.Errorf("manifest file missing: %v", err)
	}
	files, err := store.ListManifestFiles(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("manifest rows = %d, want 2", len(files))
	}
	for _, f := range files {
		if f.SHA256 == "" || f.SizeBytes == 0 {
			t.Errorf("manifest row lacks hash/size: %+v", f)
		}
	}
}

func TestSnapshotRefusesSymlink(t *testing.T) {
	svc, _, proj, root := newTestEnv(t)
	if _, err := svc.Save(proj, "one", "bundle", "content", "run_1"); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, BaseDir, "bundle", "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Snapshot(proj, "bundle", "bundle", "run_1"); err == nil {
		t.Fatal("a symlink in a manifest directory must be refused")
	}
}

func TestExportWritesManifestAndRefusesTampering(t *testing.T) {
	svc, _, proj, root := newTestEnv(t)
	a, err := svc.Save(proj, "brief", "discovery", "# Brief\n", "run_1")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "export")
	manifestPath, err := svc.Export(proj, []storage.Artifact{*a}, dir)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), a.ID) || !strings.Contains(string(data), a.SHA256) {
		t.Errorf("export manifest does not record the artifact: %s", data)
	}
	if _, err := os.Stat(filepath.Join(dir, "files", a.ID+"-"+filepath.Base(a.Path))); err != nil {
		t.Errorf("exported file missing: %v", err)
	}
	// A second export must never overwrite a destination file.
	if _, err := svc.Export(proj, []storage.Artifact{*a}, dir); err == nil {
		t.Fatal("export must refuse to overwrite an existing file")
	}
	// Tampering is refused before copying.
	if err := os.WriteFile(filepath.Join(root, a.Path), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Export(proj, []storage.Artifact{*a}, filepath.Join(t.TempDir(), "other")); err == nil {
		t.Fatal("export must refuse a tampered artifact")
	}
}

func TestExportRequiresExplicitDirectory(t *testing.T) {
	svc, _, proj, _ := newTestEnv(t)
	a, err := svc.Save(proj, "brief", "discovery", "# Brief\n", "run_1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Export(proj, []storage.Artifact{*a}, "  "); err == nil {
		t.Fatal("export must require an explicit directory")
	}
}
