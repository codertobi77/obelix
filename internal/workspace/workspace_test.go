package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/storage"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func projectAt(t *testing.T) *storage.Project {
	t.Helper()
	root := filepath.Join(t.TempDir(), "project")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	return &storage.Project{ID: "prj_test", Name: "demo", RootPath: root}
}

func toStorageFiles(cs *ChangeSet) []storage.ChangedFile {
	var out []storage.ChangedFile
	for _, c := range cs.Files() {
		out = append(out, storage.ChangedFile{
			Path: c.Path, PreviousPath: c.PreviousPath, Status: c.Status,
			SHA256: c.SHA256, PreviousSHA256: c.PreviousSHA256, Binary: c.Binary,
		})
	}
	return out
}

func TestCopyWorkspaceCapturesAndExportsChanges(t *testing.T) {
	proj := projectAt(t)
	write(t, filepath.Join(proj.RootPath, "a.txt"), "hello\nworld\n")
	write(t, filepath.Join(proj.RootPath, "keep.txt"), "keep\n")
	write(t, filepath.Join(proj.RootPath, "gone.txt"), "gone\n")
	write(t, filepath.Join(proj.RootPath, "old.txt"), "same content\n")

	m := New(filepath.Join(t.TempDir(), "worktrees"), core.SystemClock())
	ws, err := m.Prepare(context.Background(), proj, "run_1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if ws.Mode != ModeCopy {
		t.Fatalf("mode = %q, want copy", ws.Mode)
	}
	if len(ws.Baseline.Files) != 4 {
		t.Fatalf("baseline files = %d, want 4", len(ws.Baseline.Files))
	}

	// The agent edits its isolated copy only.
	write(t, filepath.Join(ws.Path, "a.txt"), "hello\nthere\n")
	write(t, filepath.Join(ws.Path, "new.txt"), "brand new\n")
	if err := os.Remove(filepath.Join(ws.Path, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(ws.Path, "old.txt"), filepath.Join(ws.Path, "renamed.txt")); err != nil {
		t.Fatal(err)
	}

	cs, err := m.Capture(ws)
	if err != nil {
		t.Fatal(err)
	}
	added, modified, deleted, renamed := cs.Counts()
	if added != 1 || modified != 1 || deleted != 1 || renamed != 1 {
		t.Fatalf("counts = +%d ~%d -%d >%d, want 1/1/1/1\n%s", added, modified, deleted, renamed, cs.Patch)
	}
	if !strings.Contains(cs.Patch, "-world") || !strings.Contains(cs.Patch, "+there") {
		t.Errorf("patch does not describe the modification:\n%s", cs.Patch)
	}
	if !strings.Contains(cs.Patch, "brand new") {
		t.Errorf("patch does not describe the created file:\n%s", cs.Patch)
	}
	if cs.PatchSHA256 == "" {
		t.Error("patch hash is empty")
	}
	for _, f := range cs.Files() {
		if f.Status == "renamed" && f.PreviousPath != "old.txt" {
			t.Errorf("renamed previous path = %q", f.PreviousPath)
		}
	}

	// The user's project is untouched: the agent never wrote in it.
	if got := read(t, filepath.Join(proj.RootPath, "a.txt")); got != "hello\nworld\n" {
		t.Errorf("source file changed: %q", got)
	}
	if _, err := os.Stat(filepath.Join(proj.RootPath, "new.txt")); !os.IsNotExist(err) {
		t.Error("new file leaked into the source project")
	}

	files := toStorageFiles(cs)
	if err := m.Verify(ws.Path, files); err != nil {
		t.Fatalf("verify: %v", err)
	}
	// A modification after capture is a verification failure.
	write(t, filepath.Join(ws.Path, "a.txt"), "tampered\n")
	if err := m.Verify(ws.Path, files); err == nil {
		t.Fatal("verify must fail after the workspace changed")
	}

	// Restore the captured content: export must refuse the tampered
	// tree, and succeeds again once it matches the capture.
	write(t, filepath.Join(ws.Path, "a.txt"), "hello\nthere\n")
	dir := filepath.Join(t.TempDir(), "export")
	if err := cs.Export(dir); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(dir, "files", "new.txt")) != "brand new\n" {
		t.Error("exported created file is wrong")
	}
	if !strings.Contains(read(t, filepath.Join(dir, "patch.diff")), "+there") {
		t.Error("exported patch is wrong")
	}
	if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err != nil {
		t.Errorf("manifest missing: %v", err)
	}
}

func TestPrepareRefusesSymlinksInCopy(t *testing.T) {
	proj := projectAt(t)
	write(t, filepath.Join(proj.RootPath, "a.txt"), "hello\n")
	if err := os.Symlink("/etc/passwd", filepath.Join(proj.RootPath, "leak")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	m := New(filepath.Join(t.TempDir(), "worktrees"), core.SystemClock())
	_, err := m.Prepare(context.Background(), proj, "run_1", 1)
	if !errors.Is(err, ErrUnsupportedLayout) {
		t.Fatalf("err = %v, want ErrUnsupportedLayout", err)
	}
}

func TestPrepareRefusesExistingAttempt(t *testing.T) {
	proj := projectAt(t)
	write(t, filepath.Join(proj.RootPath, "a.txt"), "hello\n")
	m := New(filepath.Join(t.TempDir(), "worktrees"), core.SystemClock())
	if _, err := m.Prepare(context.Background(), proj, "run_1", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Prepare(context.Background(), proj, "run_1", 1); err == nil {
		t.Fatal("reusing an attempt workspace must be refused")
	}
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// isolateGitConfig gives a test its own Git identity/config home so the
// developer's global core.hooksPath, includes or system config cannot change
// the expected hooks directory. gitProject calls it automatically; tests
// that need to write a global config can read os.Getenv("HOME") afterwards.
//
// The identity variables matter for speed and determinism: without an
// explicit committer identity Git synthesizes one from the hostname, and on
// machines whose resolver cannot answer for that hostname every reflog
// write (worktree add, update-ref) stalls in getaddrinfo for tens of
// seconds.
func isolateGitConfig(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Obelix Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@obelix.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "Obelix Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@obelix.invalid")
	return home
}

func gitProject(t *testing.T) *storage.Project {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available")
	}
	isolateGitConfig(t)
	proj := projectAt(t)
	write(t, filepath.Join(proj.RootPath, "main.txt"), "line one\nline two\n")
	gitRun(t, proj.RootPath, "init", "-q")
	gitRun(t, proj.RootPath, "add", ".")
	gitRun(t, proj.RootPath, "commit", "-q", "-m", "initial")
	return proj
}

func TestGitWorkspaceIsolatesAndTracksChanges(t *testing.T) {
	proj := gitProject(t)
	original, err := os.ReadFile(filepath.Join(proj.RootPath, "main.txt"))
	if err != nil {
		t.Fatal(err)
	}
	m := New(filepath.Join(t.TempDir(), "worktrees"), core.SystemClock())
	ws, err := m.Prepare(context.Background(), proj, "run_1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if ws.Mode != ModeGitWorktree || ws.BaseRef == "" {
		t.Fatalf("workspace = %+v, want a pinned git worktree", ws)
	}
	if samePath(ws.Path, proj.RootPath) {
		t.Fatal("worktree must not be the source repository")
	}

	write(t, filepath.Join(ws.Path, "main.txt"), "line one\nline changed\n")
	write(t, filepath.Join(ws.Path, "added.txt"), "added\n")
	cs, err := m.Capture(ws)
	if err != nil {
		t.Fatal(err)
	}
	added, modified, _, _ := cs.Counts()
	if added != 1 || modified != 1 {
		t.Fatalf("counts = +%d ~%d, want 1/1\n%s", added, modified, cs.Patch)
	}
	if !strings.Contains(cs.Patch, "+line changed") {
		t.Errorf("patch = %s", cs.Patch)
	}

	// The source repository keeps its committed content and status.
	if got := read(t, filepath.Join(proj.RootPath, "main.txt")); got != string(original) {
		t.Errorf("source repository was modified: %q", got)
	}
	status, err := git(context.Background(), proj.RootPath, "status", "--porcelain")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(status) != "" {
		t.Errorf("source repository is dirty after the attempt: %q", status)
	}
}

func TestDirtyRepositoryIsRefused(t *testing.T) {
	proj := gitProject(t)
	write(t, filepath.Join(proj.RootPath, "main.txt"), "uncommitted work\n")
	m := New(filepath.Join(t.TempDir(), "worktrees"), core.SystemClock())
	_, err := m.Prepare(context.Background(), proj, "run_1", 1)
	if !errors.Is(err, ErrDirtyRepository) {
		t.Fatalf("err = %v, want ErrDirtyRepository", err)
	}
	if !strings.Contains(err.Error(), "commit or stash") {
		t.Errorf("error must tell the operator what to do: %v", err)
	}
	// The uncommitted work must still be there.
	if got := read(t, filepath.Join(proj.RootPath, "main.txt")); got != "uncommitted work\n" {
		t.Errorf("existing changes were altered: %q", got)
	}
}

func TestCaptureRecordsSymlinksWithoutFollowing(t *testing.T) {
	proj := gitProject(t)
	m := New(filepath.Join(t.TempDir(), "worktrees"), core.SystemClock())
	ws, err := m.Prepare(context.Background(), proj, "run_1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(ws.Path, "leak")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	cs, err := m.Capture(ws)
	if err != nil {
		t.Fatal(err)
	}
	var found *Change
	for i := range cs.Added {
		if cs.Added[i].Path == "leak" {
			found = &cs.Added[i]
		}
	}
	if found == nil {
		t.Fatalf("symlink not captured: %+v", cs.Added)
	}
	if !found.Binary || found.Patch != "" || found.Mode != "symlink" {
		t.Errorf("symlink change = %+v", *found)
	}
	var flagged bool
	for _, f := range cs.Findings {
		if f.Kind == "symlink" && f.Path == "leak" {
			flagged = true
		}
	}
	if !flagged {
		t.Errorf("symlink finding missing: %+v", cs.Findings)
	}
	if err := m.Verify(ws.Path, toStorageFiles(cs)); err != nil {
		t.Fatalf("verify: %v", err)
	}
}

func TestUnifiedPatchHeaderAndHunks(t *testing.T) {
	patch := unifiedPatch("a/x.txt", "b/x.txt", []byte("a\nb\nc\n"), []byte("a\nB\nc\n"))
	if !strings.HasPrefix(patch, "--- a/x.txt\n+++ b/x.txt\n@@") {
		t.Fatalf("bad header:\n%s", patch)
	}
	if !strings.Contains(patch, "-b\n+B\n") {
		t.Errorf("bad hunk:\n%s", patch)
	}
	created := unifiedPatch("/dev/null", "b/new.txt", nil, []byte("hello\n"))
	if !strings.Contains(created, "--- /dev/null") || !strings.Contains(created, "+hello") {
		t.Errorf("created patch = %s", created)
	}
	if unifiedPatch("a", "b", []byte("same\n"), []byte("same\n")) != "" {
		t.Error("identical content must produce no patch")
	}
}
