package workspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ErrControlPathChanged reports a workspace control file that was modified
// by the agent. Control files decide how the project and its Git history are
// interpreted, so a change is a hard integrity failure: the attempt is never
// captured as a normal change set and can never be delivered. A control
// policy that can no longer be read (for example Git no longer resolves the
// repository a worktree points at) fails the same way: unverifiable is not
// verified.
var ErrControlPathChanged = errors.New("workspace control path was modified")

// controlState is the fingerprint of one protected path. Only metadata and a
// content hash are recorded: the control file itself never leaves the tree.
type controlState struct {
	Kind   string // "absent", "dir", "file", "symlink", "path"
	Mode   uint32 // permission bits, so chmod is a change
	Size   int64
	SHA256 string
	// ResolvedMode and ResolvedSHA256 describe the regular file a symlink
	// points at. Editing or chmod-ing the target of a symlinked control
	// file (for example a Git hook) is therefore visible even though the
	// link itself did not change.
	ResolvedMode   uint32
	ResolvedSHA256 string
}

// readControlState implements the explicit integrity policy for the two
// excluded directories. `.obelix` holds the project configuration; `.git`
// holds the repository identity, configuration and hooks. Their other
// contents (SQLite database, object store, logs, refs written by legitimate
// Git commands, the index) are runtime state, not control state, and are
// deliberately excluded so normal operation never trips the guard.
//
// A `.git` file (the pointer used by linked worktrees) is itself protected;
// the per-worktree directory it names is protected through HEAD, config and
// the common directory they may share, including the common hooks.
func readControlState(root string) (map[string]controlState, error) {
	state := map[string]controlState{}
	if err := readControlDirEntry(root, state, ".obelix", ".obelix"); err != nil {
		return nil, err
	}
	if err := readOneControl(root, state, ".obelix/config.yaml", ".obelix/config.yaml"); err != nil {
		return nil, err
	}

	gitPath := filepath.Join(root, ".git")
	info, err := os.Lstat(gitPath)
	switch {
	case os.IsNotExist(err):
		state[".git"] = controlState{Kind: "absent"}
		return state, nil
	case err != nil:
		return nil, fmt.Errorf("read control path .git: %w", err)
	case info.IsDir():
		state[".git"] = controlState{Kind: "dir"}
		if err := readGitControlDir(gitPath, ".git", state); err != nil {
			return nil, err
		}
		if err := readEffectiveHooks(root, state); err != nil {
			return nil, err
		}
		return state, nil
	case info.Mode().IsRegular():
		if err := readOneControl(root, state, ".git", ".git"); err != nil {
			return nil, err
		}
		data, err := os.ReadFile(gitPath)
		if err != nil {
			return nil, fmt.Errorf("read control path .git: %w", err)
		}
		gitDir := parseGitDir(string(data), filepath.Dir(gitPath))
		if gitDir == "" {
			return nil, fmt.Errorf("control path .git does not name a git directory")
		}
		if err := readGitControlDir(gitDir, "gitdir", state); err != nil {
			return nil, err
		}
		common, err := readCommonDir(gitDir)
		if err != nil {
			return nil, err
		}
		if common != "" && !samePath(common, gitDir) {
			if err := readGitControlDir(common, "gitcommon", state); err != nil {
				return nil, err
			}
		}
		// Effective hooks: Git itself resolves core.hooksPath across the
		// system, global, per-worktree and included configuration, so the
		// fingerprinted directory is exactly the one Git will use.
		if err := readEffectiveHooks(root, state); err != nil {
			return nil, err
		}
		return state, nil
	default:
		return nil, fmt.Errorf("control path .git is neither a directory nor a regular file")
	}
}

// readGitControlDir fingerprints the security-relevant files of a Git
// directory. Missing optional files are recorded as absent so that creating
// one later is still a change. Hooks are included: Git executes them on the
// user's behalf, so an agent must not be able to install or alter one
// silently.
func readGitControlDir(dir, prefix string, state map[string]controlState) error {
	for _, name := range []string{"HEAD", "config", "config.worktree"} {
		key := prefix + "/" + name
		if err := readOneControl(dir, state, key, name); err != nil {
			return err
		}
	}
	return readControlTree(dir, prefix+"/hooks", "hooks", state)
}

// readControlTree fingerprints every entry of a control directory. Walking
// metadata only is not enough for hooks: an executable hook is code, so its
// content and permission bits are hashed. Symlinks are recorded by target.
func readControlTree(base string, keyPrefix, rel string, state map[string]controlState) error {
	return readControlTreeAbs(filepath.Join(base, filepath.FromSlash(rel)), keyPrefix, state)
}

// readControlTreeAbs is readControlTree for an absolute directory (the
// effective hooks directory named by core.hooksPath may live anywhere).
// A symlinked directory is recorded by target and its resolved contents
// are walked as well, so neither retargeting nor editing the target is
// invisible.
func readControlTreeAbs(dir, keyPrefix string, state map[string]controlState) error {
	info, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		state[keyPrefix] = controlState{Kind: "absent"}
		return nil
	}
	if err != nil {
		return fmt.Errorf("read control path %s: %w", keyPrefix, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(dir)
		if err != nil {
			return fmt.Errorf("read control path %s: %w", keyPrefix, err)
		}
		state[keyPrefix] = controlState{Kind: "symlink", Size: int64(len(target)), SHA256: sha256Hex([]byte(target))}
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return nil
		}
		if st, err := os.Stat(resolved); err != nil || !st.IsDir() {
			return nil
		}
		return walkControlDirEntries(resolved, keyPrefix, state)
	}
	if !info.IsDir() {
		return fmt.Errorf("control path %s is not a directory", keyPrefix)
	}
	state[keyPrefix] = controlState{Kind: "dir"}
	return walkControlDirEntries(dir, keyPrefix, state)
}

func walkControlDirEntries(dir, keyPrefix string, state map[string]controlState) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("read control path %s: %w", p, walkErr)
		}
		if d.IsDir() {
			return nil
		}
		child, err := filepath.Rel(dir, p)
		if err != nil {
			return fmt.Errorf("read control path %s: %w", p, err)
		}
		key := keyPrefix + "/" + filepath.ToSlash(child)
		if err := readOneControl(dir, state, key, child); err != nil {
			return err
		}
		return nil
	})
}

// gitResolveTimeout bounds the Git query that resolves the effective hooks
// directory. A missing, hung or failing Git must never silently disable the
// control check: the caller turns any error into a failed capture.
const gitResolveTimeout = 30 * time.Second

// readEffectiveHooks fingerprints the directory Git will actually use for
// hooks. Git is the only reliable source of truth here: it applies system,
// global, per-repository, per-worktree and included configuration, expands
// ~ and resolves relative values exactly as it will when it runs a hook.
// The resolved path itself is recorded too, so redirecting hooks to another
// directory is a change even when that directory happens to contain the
// same bytes. A missing directory is recorded absent so creating it later
// is a change.
func readEffectiveHooks(root string, state map[string]controlState) error {
	dir, err := effectiveGitHooksPath(root)
	if err != nil {
		return fmt.Errorf("resolve effective Git hooks: %w", err)
	}
	state["hooks-effective-path"] = controlState{
		Kind: "path", Size: int64(len(dir)), SHA256: sha256Hex([]byte(dir)),
	}
	return readControlTreeAbs(dir, "hooks-effective", state)
}

// effectiveGitHooksPath asks Git for the effective hooks path in root. The
// command runs with the sanitized environment used by every ΦBelix Git
// operation (see gitControlEnv), from root itself rather than an inherited
// working directory. Git prints a path relative to root when core.hooksPath
// is relative; it is joined back to root. Any resolution failure is an
// error: ΦBelix never falls back to a guessed directory.
func effectiveGitHooksPath(root string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitResolveTimeout)
	defer cancel()
	out, err := git(ctx, root, "rev-parse", "--git-path", "hooks")
	if err != nil {
		return "", err
	}
	value := strings.TrimSpace(out)
	if value == "" {
		return "", errors.New("git rev-parse --git-path hooks returned an empty path")
	}
	if !filepath.IsAbs(value) {
		value = filepath.Join(root, value)
	}
	return filepath.Clean(value), nil
}

// readControlDirEntry records the identity kind of a control directory so
// that replacing it with a symlink (or a regular file) is a change even when
// the files it points at keep the same content. The directory's own entries
// are fingerprinted separately.
func readControlDirEntry(base string, state map[string]controlState, key, rel string) error {
	full := filepath.Join(base, filepath.FromSlash(rel))
	info, err := os.Lstat(full)
	if os.IsNotExist(err) {
		state[key] = controlState{Kind: "absent"}
		return nil
	}
	if err != nil {
		return fmt.Errorf("read control path %s: %w", key, err)
	}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		target, err := os.Readlink(full)
		if err != nil {
			return fmt.Errorf("read control path %s: %w", key, err)
		}
		state[key] = controlState{Kind: "symlink", Size: int64(len(target)), SHA256: sha256Hex([]byte(target))}
	case info.IsDir():
		state[key] = controlState{Kind: "dir"}
	case info.Mode().IsRegular():
		return fmt.Errorf("control path %s is a regular file, not a directory", key)
	default:
		return fmt.Errorf("control path %s is not a directory", key)
	}
	return nil
}

// readOneControl records one path relative to base. A symlink is a control
// change in itself: a link could redirect a trusted control file outside the
// tree, so it is recorded by target and therefore changes when retargeted.
func readOneControl(base string, state map[string]controlState, key, rel string) error {
	full := filepath.Join(base, filepath.FromSlash(rel))
	info, err := os.Lstat(full)
	if os.IsNotExist(err) {
		state[key] = controlState{Kind: "absent"}
		return nil
	}
	if err != nil {
		return fmt.Errorf("read control path %s: %w", key, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(full)
		if err != nil {
			return fmt.Errorf("read control path %s: %w", key, err)
		}
		symlinkState, err := symlinkControlState(full, target)
		if err != nil {
			return fmt.Errorf("read control path %s: %w", key, err)
		}
		state[key] = symlinkState
		return nil
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("control path %s is not a regular file", key)
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return fmt.Errorf("read control path %s: %w", key, err)
	}
	state[key] = controlState{Kind: "file", Mode: uint32(info.Mode().Perm()), Size: int64(len(data)), SHA256: sha256Hex(data)}
	return nil
}

// symlinkControlState records a symlink by its target string and, when the
// target is a regular file, by the resolved content and permission bits. A
// hook symlinked to a mutable file is therefore a control change when the
// target is edited or chmod-ed, not only when the link is retargeted. A
// dangling link or a link to a directory is recorded by target alone; a
// hooks directory reached through a symlink is walked separately by
// readControlTreeAbs.
func symlinkControlState(full, target string) (controlState, error) {
	state := controlState{Kind: "symlink", Size: int64(len(target)), SHA256: sha256Hex([]byte(target))}
	resolved, err := filepath.EvalSymlinks(full)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return state, nil
		}
		return state, fmt.Errorf("resolve symlink target: %w", err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return state, nil
		}
		return state, fmt.Errorf("stat symlink target: %w", err)
	}
	if !info.Mode().IsRegular() {
		return state, nil
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return state, fmt.Errorf("read symlink target: %w", err)
	}
	state.ResolvedMode = uint32(info.Mode().Perm())
	state.ResolvedSHA256 = sha256Hex(data)
	return state, nil
}

// parseGitDir extracts the path from a `gitdir: <path>` file. A relative
// path is resolved against the directory containing the `.git` file.
func parseGitDir(content, base string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "gitdir:") {
			continue
		}
		dir := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
		if dir == "" {
			return ""
		}
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(base, dir)
		}
		return filepath.Clean(dir)
	}
	return ""
}

// readCommonDir resolves the common directory shared by linked worktrees.
// The `commondir` file is relative to the per-worktree git directory.
func readCommonDir(gitDir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read control path gitdir/commondir: %w", err)
	}
	dir := strings.TrimSpace(string(data))
	if dir == "" {
		return "", nil
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(gitDir, dir)
	}
	return filepath.Clean(dir), nil
}

// diffControlState returns a human-readable description of the protected
// paths that changed, or "" when the tree is intact.
func diffControlState(before, after map[string]controlState) string {
	keys := make(map[string]bool, len(before)+len(after))
	for key := range before {
		keys[key] = true
	}
	for key := range after {
		keys[key] = true
	}
	var changed []string
	for key := range keys {
		if before[key] != after[key] {
			changed = append(changed, key)
		}
	}
	sort.Strings(changed)
	if len(changed) == 0 {
		return ""
	}
	return strings.Join(changed, ", ")
}
