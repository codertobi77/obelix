// Package workspace isolates the agent's development work from the user's
// repository. A clean Git project runs in a detached `git worktree`; a
// non-Git project is copied into a bounded directory. The original project
// is never modified. A workspace is a working isolation, not a security
// sandbox: the agent keeps the operating-system permissions of its process.
package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/obelix-agency/obelix/internal/core"
	"github.com/obelix-agency/obelix/internal/storage"
)

// Workspace modes.
const (
	ModeGitWorktree = "git-worktree"
	ModeCopy        = "copy"
)

// Errors are typed so the CLI and the engine can report them precisely.
var (
	// ErrDirtyRepository reports a Git project with uncommitted or
	// untracked changes: existing work is never moved, overwritten or
	// committed.
	ErrDirtyRepository = errors.New("repository has uncommitted changes")
	// ErrUnsupportedLayout reports a project that cannot be isolated
	// safely (symlinks, escaping paths).
	ErrUnsupportedLayout = errors.New("project layout cannot be isolated safely")
	// ErrCopyBudget reports a project exceeding the bounded copy limits.
	ErrCopyBudget = errors.New("project exceeds the workspace copy budget")
)

// Limits bounds the copy and capture work.
type Limits struct {
	MaxFiles      int
	MaxBytes      int64
	MaxFileBytes  int64 // files above this size are never patched
	MaxPatchBytes int64
}

// DefaultLimits returns conservative defaults: 20k files, 512 MiB total,
// 8 MiB per patchable file, 4 MiB of patch per change set.
func DefaultLimits() Limits {
	return Limits{
		MaxFiles:      20000,
		MaxBytes:      512 << 20,
		MaxFileBytes:  8 << 20,
		MaxPatchBytes: 4 << 20,
	}
}

// FileInfo is one inventory entry.
type FileInfo struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Mode   string `json:"mode"`
	Binary bool   `json:"binary,omitempty"`
}

// Snapshot is the deterministic inventory of a tree at one point in time.
type Snapshot struct {
	Files  map[string]FileInfo `json:"files"`
	Dirs   []string            `json:"dirs,omitempty"`
	Total  int64               `json:"total_bytes"`
	Status string              `json:"status,omitempty"`
	Base   string              `json:"base_ref,omitempty"`
	Branch string              `json:"branch,omitempty"`
}

// Hash returns a stable fingerprint of the inventory.
func (s Snapshot) Hash() string {
	paths := make([]string, 0, len(s.Files))
	for path := range s.Files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	h := sha256.New()
	for _, path := range paths {
		info := s.Files[path]
		fmt.Fprintf(h, "%s\x00%s\x00%d\x00%s\n", path, info.SHA256, info.Size, info.Mode)
	}
	for _, dir := range s.Dirs {
		fmt.Fprintf(h, "dir\x00%s\n", dir)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Workspace is one isolated working tree.
type Workspace struct {
	ID           string
	Path         string
	SourceRoot   string
	Mode         string
	BaseRef      string
	Branch       string
	Baseline     Snapshot
	BaselineHash string
	// Controls is the fingerprint of the security-relevant control paths
	// (the `.obelix` directory and its config, the worktree `.git` pointer,
	// Git HEAD/configuration and hooks) captured when the workspace was
	// prepared. A change at capture time is a hard integrity failure.
	Controls map[string]controlState
}

// Manager prepares and captures workspaces under one root directory.
type Manager struct {
	Root   string
	Clock  core.Clock
	Limits Limits
}

// New builds a manager rooted at the global workspace directory.
func New(root string, clock core.Clock) *Manager {
	if clock == nil {
		clock = core.SystemClock()
	}
	return &Manager{Root: root, Clock: clock, Limits: DefaultLimits()}
}

// Prepare creates the isolated working tree for one attempt. A Git project
// must be clean; a non-Git project is copied with bounds. The destination
// is always below the manager root and is never reused.
func (m *Manager) Prepare(ctx context.Context, proj *storage.Project, runID string, attempt int) (*Workspace, error) {
	if proj == nil || strings.TrimSpace(proj.RootPath) == "" {
		return nil, errors.New("workspace: project root is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	source, err := filepath.Abs(proj.RootPath)
	if err != nil {
		return nil, err
	}
	dest := filepath.Join(m.Root, safeComponent(proj.ID), safeComponent(runID), fmt.Sprintf("attempt-%d", attempt))
	if _, err := os.Stat(dest); err == nil {
		return nil, fmt.Errorf("workspace %q already exists: refusing to reuse another attempt's work", dest)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return nil, fmt.Errorf("create workspace root: %w", err)
	}

	ws := &Workspace{Path: dest, SourceRoot: source, Mode: ModeCopy}
	// Any failure before the agent runs leaves only a clean baseline
	// behind, so the partial tree is discarded and the attempt can be
	// prepared again under a fresh number.
	cleanup := func(err error) (*Workspace, error) {
		m.discardTree(ws)
		return nil, err
	}
	if top, ok := gitTopLevel(ctx, source); ok && samePath(top, source) {
		ws.Mode = ModeGitWorktree
		if err := prepareWorktree(ctx, ws); err != nil {
			return cleanup(err)
		}
	} else if err := copyTree(source, dest, m.Limits); err != nil {
		return cleanup(err)
	}

	baseline, err := snapshotTree(dest, m.Limits)
	if err != nil {
		return cleanup(err)
	}
	ws.Baseline = baseline
	ws.BaselineHash = baseline.Hash()
	controls, err := readControlState(dest)
	if err != nil {
		return cleanup(err)
	}
	ws.Controls = controls
	ws.ID = core.NewID("wsp")
	return ws, nil
}

// discardTree removes a prepared tree that the agent never touched
// (creation failed partway, or its recording failed). It must only be
// called before the agent runs or after verifying the tree still
// matches its baseline: work produced by an agent is never deleted
// through this path.
func (m *Manager) discardTree(ws *Workspace) {
	if ws.Mode == ModeGitWorktree {
		_, _ = git(context.Background(), ws.SourceRoot, "worktree", "remove", "--force", ws.Path)
	}
	_ = os.RemoveAll(ws.Path)
}

// DiscardPrepared removes a freshly prepared workspace whose tree
// still matches its baseline exactly. If anything changed, it refuses
// and leaves the tree in place for explicit recovery.
func (m *Manager) DiscardPrepared(ws *Workspace) error {
	if ws == nil {
		return nil
	}
	snap, err := snapshotTree(ws.Path, m.Limits)
	if err != nil {
		return err
	}
	if snap.Hash() != ws.BaselineHash {
		return fmt.Errorf("workspace %q no longer matches its baseline; refusing to discard", ws.Path)
	}
	m.discardTree(ws)
	return nil
}

// prepareWorktree refuses a dirty repository and creates the detached
// worktree at the pinned HEAD.
func prepareWorktree(ctx context.Context, ws *Workspace) error {
	status, err := git(ctx, ws.SourceRoot, "status", "--porcelain", "--untracked-files=normal", "--", ".", ":(exclude).obelix")
	if err != nil {
		return err
	}
	if strings.TrimSpace(status) != "" {
		lines := strings.Split(strings.TrimSpace(status), "\n")
		excerpt := lines[0]
		if len(lines) > 1 {
			excerpt = fmt.Sprintf("%s (+%d more)", excerpt, len(lines)-1)
		}
		return fmt.Errorf("%w: commit or stash them first, e.g. %q", ErrDirtyRepository, excerpt)
	}
	base, err := git(ctx, ws.SourceRoot, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	ws.BaseRef = strings.TrimSpace(base)
	branch, err := git(ctx, ws.SourceRoot, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return err
	}
	ws.Branch = strings.TrimSpace(branch)
	ws.Baseline.Status = strings.TrimSpace(status)
	ws.Baseline.Base = ws.BaseRef
	ws.Baseline.Branch = ws.Branch
	if _, err := git(ctx, ws.SourceRoot, "worktree", "add", "--detach", ws.Path, ws.BaseRef); err != nil {
		return err
	}
	return nil
}

// Capture computes the change set between the baseline and the current
// workspace state. Content never leaves the workspace except as a bounded
// patch and per-file hashes. Control paths (the `.obelix` directory and its
// config, the Git worktree pointer, HEAD, Git configuration and hooks) are
// checked first: an agent that rewrites them fails the attempt instead of
// hiding the change behind the excluded control directories.
func (m *Manager) Capture(ws *Workspace) (*ChangeSet, error) {
	if ws == nil {
		return nil, errors.New("workspace: nil workspace")
	}
	controls, err := readControlState(ws.Path)
	if err != nil {
		return nil, fmt.Errorf("%w: control state cannot be verified: %w", ErrControlPathChanged, err)
	}
	if changed := diffControlState(ws.Controls, controls); changed != "" {
		return nil, fmt.Errorf("%w: %s", ErrControlPathChanged, changed)
	}
	after, err := snapshotTree(ws.Path, m.Limits)
	if err != nil {
		return nil, err
	}
	cs, err := m.capture(ws, after)
	if err != nil {
		return nil, err
	}
	cs.BaselineHash = ws.BaselineHash
	cs.AfterHash = after.Hash()
	return cs, nil
}

// directoryFindings reports empty directories created or removed
// relative to the baseline. Directories containing files are already
// represented by their file changes.
func directoryFindings(before, after Snapshot) []Finding {
	baseDirs := map[string]bool{}
	for _, d := range before.Dirs {
		baseDirs[d] = true
	}
	afterDirs := map[string]bool{}
	for _, d := range after.Dirs {
		afterDirs[d] = true
	}
	hasFiles := func(files map[string]FileInfo, dir string) bool {
		prefix := dir + "/"
		for p := range files {
			if strings.HasPrefix(p, prefix) {
				return true
			}
		}
		return false
	}
	var out []Finding
	for _, d := range after.Dirs {
		if !baseDirs[d] && !hasFiles(after.Files, d) {
			out = append(out, Finding{Kind: "directory", Severity: SeverityInfo, Path: d, Message: "empty directory created (not a file change)"})
		}
	}
	for _, d := range before.Dirs {
		if !afterDirs[d] && !hasFiles(before.Files, d) {
			out = append(out, Finding{Kind: "directory", Severity: SeverityInfo, Path: d, Message: "empty directory removed (not a file change)"})
		}
	}
	return out
}

// capture compares inventories, detects renames by content identity and
// builds the per-file patches within the configured budget.
func (m *Manager) capture(ws *Workspace, after Snapshot) (*ChangeSet, error) {
	cs := &ChangeSet{WorkspaceID: ws.ID, Mode: ws.Mode, Path: ws.Path}
	var deleted, created []string
	for path := range ws.Baseline.Files {
		if _, ok := after.Files[path]; !ok {
			deleted = append(deleted, path)
		}
	}
	for path := range after.Files {
		if _, ok := ws.Baseline.Files[path]; !ok {
			created = append(created, path)
		}
	}
	sort.Strings(deleted)
	sort.Strings(created)

	claimed := map[string]bool{}
	renames := map[string]string{} // old path -> new path
	for _, old := range deleted {
		before := ws.Baseline.Files[old]
		for _, newPath := range created {
			if claimed[newPath] {
				continue
			}
			now := after.Files[newPath]
			if now.SHA256 == before.SHA256 && now.Size == before.Size {
				renames[old] = newPath
				claimed[newPath] = true
				break
			}
		}
	}

	for _, old := range deleted {
		if newPath, ok := renames[old]; ok {
			cs.Renamed = append(cs.Renamed, m.change(ws, "renamed", newPath, old, after.Files[newPath]))
			continue
		}
		cs.Deleted = append(cs.Deleted, m.change(ws, "deleted", old, "", FileInfo{}))
	}
	for _, path := range created {
		if claimed[path] {
			continue
		}
		cs.Added = append(cs.Added, m.change(ws, "created", path, "", after.Files[path]))
	}
	modified := make([]string, 0, 4)
	for path, now := range after.Files {
		before, ok := ws.Baseline.Files[path]
		if !ok || before.SHA256 == now.SHA256 {
			continue
		}
		modified = append(modified, path)
	}
	sort.Strings(modified)
	for _, path := range modified {
		cs.Modified = append(cs.Modified, m.change(ws, "modified", path, "", after.Files[path]))
	}

	cs.Patch = cs.buildPatch()
	for _, f := range cs.Files() {
		if f.Note == "patch truncated" {
			cs.PatchTruncated = true
		}
	}
	cs.PatchSHA256 = sha256Hex([]byte(cs.Patch))
	cs.Findings = append(cs.Findings, directoryFindings(ws.Baseline, after)...)
	cs.Findings = append(cs.Findings, cs.policyFindings()...)
	return cs, nil
}

// change builds one ChangedFile and, for text content within budget, its
// unified patch.
func (m *Manager) change(ws *Workspace, status, path, previous string, info FileInfo) Change {
	change := Change{
		Path: path, PreviousPath: previous, Status: status,
		Binary: info.Binary, Size: info.Size, SHA256: info.SHA256,
		Mode: info.Mode,
	}
	if previous != "" {
		if before, ok := ws.Baseline.Files[previous]; ok {
			change.PreviousSHA256 = before.SHA256
		}
	}
	if status == "deleted" {
		return change
	}
	if info.Binary || info.Size > m.Limits.MaxFileBytes {
		return change
	}
	after, err := os.ReadFile(filepath.Join(ws.Path, filepath.FromSlash(path)))
	if err != nil {
		change.Note = "unreadable: " + err.Error()
		return change
	}
	var before []byte
	if status == "created" {
		before = nil
	} else {
		beforePath := path
		if previous != "" {
			beforePath = previous
		}
		b, err := readBaseline(ws, beforePath)
		if err != nil {
			change.Note = "baseline unavailable: " + err.Error()
			return change
		}
		before = b
	}
	if isBinary(before) || isBinary(after) {
		change.Binary = true
		return change
	}
	patch := unifiedPatch(patchNames(status, previous, path), "b/"+path, before, after)
	if int64(len(patch)) > m.Limits.MaxPatchBytes {
		patch = patch[:m.Limits.MaxPatchBytes] + "\n... (patch truncated)\n"
		change.Note = "patch truncated"
	}
	change.Patch = patch
	return change
}

// readBaseline returns the baseline content of a path: the Git object for a
// worktree, the untouched project file for a copy.
func readBaseline(ws *Workspace, path string) ([]byte, error) {
	if ws.Mode == ModeGitWorktree && ws.BaseRef != "" {
		out, err := git(context.Background(), ws.Path, "show", ws.BaseRef+":"+path)
		if err != nil {
			return nil, err
		}
		return []byte(out), nil
	}
	data, err := os.ReadFile(filepath.Join(ws.SourceRoot, filepath.FromSlash(path)))
	if err != nil {
		return nil, err
	}
	if base, ok := ws.Baseline.Files[path]; ok && sha256Hex(data) != base.SHA256 {
		return nil, fmt.Errorf("source baseline %q changed during execution", path)
	}
	return data, nil
}

// snapshotTree walks a tree, skipping `.git` and `.obelix`, and records a
// content hash per regular file. Symlinks are not followed.
func snapshotTree(root string, limits Limits) (Snapshot, error) {
	snap := Snapshot{Files: map[string]FileInfo{}}
	count := 0
	var total int64
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if rel == ".git" || rel == ".obelix" || strings.HasPrefix(rel, ".git/") || strings.HasPrefix(rel, ".obelix/") {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		mode := info.Mode()
		if mode&os.ModeSymlink != 0 {
			// A symlink is recorded by its target, never followed: an
			// agent-created link must not make the capture read outside the
			// workspace. It is flagged for human review.
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			snap.Files[rel] = FileInfo{
				SHA256: sha256Hex([]byte(target)),
				Size:   0,
				Mode:   "symlink",
				Binary: true,
			}
			return nil
		}
		if mode.IsDir() {
			snap.Dirs = append(snap.Dirs, rel)
			return nil
		}
		if !mode.IsRegular() {
			count++
			if count > limits.MaxFiles {
				return fmt.Errorf("%w: more than %d files", ErrCopyBudget, limits.MaxFiles)
			}
			snap.Files[rel] = FileInfo{SHA256: sha256Hex([]byte("special:" + modeString(mode))), Mode: "special", Binary: true}
			return nil
		}
		count++
		if count > limits.MaxFiles {
			return fmt.Errorf("%w: more than %d files", ErrCopyBudget, limits.MaxFiles)
		}
		total += info.Size()
		if total > limits.MaxBytes {
			return fmt.Errorf("%w: more than %d bytes", ErrCopyBudget, limits.MaxBytes)
		}
		sum, binary, err := hashFile(path, info.Size())
		if err != nil {
			return err
		}
		snap.Files[rel] = FileInfo{SHA256: sum, Size: info.Size(), Mode: modeString(mode), Binary: binary}
		return nil
	})
	if err != nil {
		return Snapshot{}, err
	}
	snap.Total = total
	return snap, nil
}

func hashFile(path string, size int64) (string, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	head := make([]byte, 8000)
	n, _ := io.ReadFull(f, head)
	binary := isBinary(head[:n])
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", false, err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", false, err
	}
	return hex.EncodeToString(h.Sum(nil)), binary, nil
}

func isBinary(data []byte) bool {
	for _, b := range data {
		if b == 0 {
			return true
		}
	}
	return false
}

// copyTree copies a non-Git project with bounds. Any symlink is refused:
// the copy must never traverse or reproduce a link that could escape.
func copyTree(source, dest string, limits Limits) error {
	count := 0
	var total int64
	return filepath.WalkDir(source, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return os.MkdirAll(dest, 0o700)
		}
		rel = filepath.ToSlash(rel)
		if rel == ".git" || rel == ".obelix" {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		target := filepath.Join(dest, filepath.FromSlash(rel))
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			return fmt.Errorf("%w: symlink %q", ErrUnsupportedLayout, rel)
		case info.IsDir():
			return os.MkdirAll(target, 0o700)
		case info.Mode().IsRegular():
			count++
			if count > limits.MaxFiles {
				return fmt.Errorf("%w: more than %d files", ErrCopyBudget, limits.MaxFiles)
			}
			total += info.Size()
			if total > limits.MaxBytes {
				return fmt.Errorf("%w: more than %d bytes", ErrCopyBudget, limits.MaxBytes)
			}
			return copyFile(path, target, info.Mode().Perm())
		default:
			return fmt.Errorf("%w: special file %q", ErrUnsupportedLayout, rel)
		}
	})
}

func copyFile(source, dest string, mode fs.FileMode) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode|0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// Verify checks that the workspace still matches the captured change set.
// A modified or deleted file after capture is a verification failure.
// SnapshotTree records the current inventory of a tree with the
// manager's limits. Orchestration uses it to compare a workspace
// before and after a verification suite.
func (m *Manager) SnapshotTree(root string) (Snapshot, error) {
	return snapshotTree(root, m.Limits)
}

func (m *Manager) Verify(path string, files []storage.ChangedFile) error {
	snap, err := snapshotTree(path, m.Limits)
	if err != nil {
		return err
	}
	for _, file := range files {
		switch file.Status {
		case storage.ChangeCreated, storage.ChangeModified:
			now, ok := snap.Files[file.Path]
			if !ok {
				return fmt.Errorf("changed file %q is missing", file.Path)
			}
			if now.SHA256 != file.SHA256 {
				return fmt.Errorf("changed file %q no longer matches its captured sha256", file.Path)
			}
		case storage.ChangeDeleted:
			if _, ok := snap.Files[file.Path]; ok {
				return fmt.Errorf("deleted file %q was recreated", file.Path)
			}
		case storage.ChangeRenamed:
			now, ok := snap.Files[file.Path]
			if !ok {
				return fmt.Errorf("renamed file %q is missing", file.Path)
			}
			if now.SHA256 != file.SHA256 {
				return fmt.Errorf("renamed file %q no longer matches its captured sha256", file.Path)
			}
			if _, ok := snap.Files[file.PreviousPath]; ok {
				return fmt.Errorf("renamed file's previous path %q was recreated", file.PreviousPath)
			}
		}
	}
	return nil
}

// gitTopLevel resolves the repository root containing dir.
func gitTopLevel(ctx context.Context, dir string) (string, bool) {
	out, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(out), true
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = gitControlEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return string(out), nil
}

// gitControlEnv returns the process environment without variables that let
// an ambient shell select another repository or inject Git configuration.
// ΦBelix always resolves paths and history in the repository it was given;
// the standard system, global and per-repository configuration files still
// apply normally. Keeping this sanitized environment shared by every Git
// call also guarantees that the hooks directory fingerprinted by the control
// policy is the one Git would use for the same workspace.
func gitControlEnv() []string {
	env := os.Environ()
	filtered := make([]string, 0, len(env))
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		// Windows environment names are case-insensitive, so normalize
		// before matching; on Unix this only affects inert spellings of
		// names Git itself reads in upper case.
		key = strings.ToUpper(key)
		switch key {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR",
			"GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
			"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE",
			"GIT_CEILING_DIRECTORIES", "GIT_DISCOVERY_ACROSS_FILESYSTEM",
			"GIT_CONFIG", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM",
			"GIT_CONFIG_COUNT", "GIT_CONFIG_PARAMETERS":
			continue
		}
		if strings.HasPrefix(key, "GIT_CONFIG_KEY_") || strings.HasPrefix(key, "GIT_CONFIG_VALUE_") {
			continue
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

func samePath(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return filepath.Clean(ra) == filepath.Clean(rb)
}

func modeString(mode fs.FileMode) string {
	return fmt.Sprintf("%06o", uint32(mode.Perm()))
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// safeComponent keeps a path segment free of separators and traversal.
func safeComponent(value string) string {
	cleaned := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		default:
			return '-'
		}
	}, value)
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "unknown"
	}
	return cleaned
}

// now is a small seam used by tests and callers that need timestamps.
func (m *Manager) now() time.Time {
	if m.Clock == nil {
		return time.Now().UTC()
	}
	return m.Clock().UTC()
}
