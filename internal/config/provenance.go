package config

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// configOrigin is the provenance of a configuration file that was
// actually opened and will be decoded. The distinction is not cosmetic:
// the user/global layer is the only layer allowed to carry the two
// project-trust booleans, while a project-provenance file may never
// authorise its own commands or agents.
type configOrigin int

const (
	// originUser is a file the user controls outside any ΦBelix project:
	// the default global configuration, or an external file explicitly
	// named with --config.
	originUser configOrigin = iota
	// originProject is a file that belongs to a project tree, whatever
	// its name, directory, inode alias or selection path.
	originProject
)

// projectScope is the canonical identity of one ΦBelix project tree. It
// keeps both the lexical root (the path discovery produced) and the
// fully symlink-resolved root, because either side may be the one named
// on the command line.
type projectScope struct {
	root     string      // absolute, cleaned, symlinks not resolved
	realRoot string      // filepath.EvalSymlinks(root), or root
	rootInfo os.FileInfo // identity of realRoot when it exists
}

func newProjectScope(root string) *projectScope {
	abs, err := filepath.Abs(root)
	if err != nil {
		abs = filepath.Clean(root)
	}
	s := &projectScope{root: abs, realRoot: abs}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		s.realRoot = real
	}
	if st, err := os.Stat(s.realRoot); err == nil && st.IsDir() {
		s.rootInfo = st
	}
	return s
}

// discoverProjectScope returns the project that contains cwd, or nil when
// the working directory is not inside a project. A project is identified
// by the nearest .obelix directory, never by the global workspace marker.
func discoverProjectScope(cwd, home string) *projectScope {
	root, ok := findProjectRoot(cwd, home)
	if !ok {
		return nil
	}
	return newProjectScope(root)
}

// scopeForCandidate returns the project that contains an explicitly
// selected configuration path, walking up from its directory. It is
// deliberately independent from cwd: naming /home/u/other-repo/evil.yaml
// from an unrelated directory must not launder that repository's file
// into a user configuration.
func scopeForCandidate(path, home string) *projectScope {
	root, ok := findProjectRoot(filepath.Dir(path), home)
	if !ok {
		return nil
	}
	return newProjectScope(root)
}

// scopeForOpenedPath returns the project that physically contains a path
// reported by the opened descriptor. It is used when the selected path was
// outside every candidate project (for example an external symlink into a
// repository): the descriptor, not the user-supplied string, names the
// project. The path is never re-opened; only its ancestors are stat'ed.
func scopeForOpenedPath(realPath, home string) *projectScope {
	if strings.TrimSpace(realPath) == "" {
		return nil
	}
	root, ok := findProjectRoot(filepath.Dir(realPath), home)
	if !ok {
		return nil
	}
	return newProjectScope(root)
}

// symlinkProjectHint resolves where a selected symlink pointed before the
// descriptor was opened. On platforms that cannot report the descriptor's
// own path it is the only way to recognise an external symlink into a
// repository. The hint is deliberately conservative: it can classify a
// file as project-owned, never as user-owned, and the decoded bytes still
// come from the descriptor that was actually opened.
func symlinkProjectHint(path string, lexInfo os.FileInfo, home string) *projectScope {
	if lexInfo == nil || lexInfo.Mode()&os.ModeSymlink == 0 {
		return nil
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil
	}
	root, ok := findProjectRoot(filepath.Dir(target), home)
	if !ok {
		return nil
	}
	return newProjectScope(root)
}

// resolutionScopes returns the distinct project scopes that can grant a
// candidate file project provenance: the current project and the project
// that physically contains the candidate, when different.
func resolutionScopes(cwd, home, candidate string) []*projectScope {
	var out []*projectScope
	add := func(s *projectScope) {
		if s == nil {
			return
		}
		for _, existing := range out {
			if existing.realRoot == s.realRoot {
				return
			}
		}
		out = append(out, s)
	}
	add(discoverProjectScope(cwd, home))
	if candidate != "" {
		add(scopeForCandidate(candidate, home))
	}
	return out
}

// findProjectRoot walks up from dir looking for the nearest directory
// that contains a .obelix marker. The global workspace marker
// (<home>/.obelix) is never treated as a project, and the walk stops at
// the home boundary so the global configuration can never be re-applied
// as a project layer.
func findProjectRoot(dir, home string) (string, bool) {
	if strings.TrimSpace(dir) == "" {
		return "", false
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = filepath.Clean(dir)
	}
	homeAbs := ""
	if strings.TrimSpace(home) != "" {
		if h, err := filepath.Abs(home); err == nil {
			homeAbs = filepath.Clean(h)
		} else {
			homeAbs = filepath.Clean(home)
		}
	}
	globalMarker := ""
	if homeAbs != "" {
		globalMarker = filepath.Join(homeAbs, ".obelix")
	}
	for {
		marker := filepath.Join(abs, ".obelix")
		if st, err := os.Stat(marker); err == nil && st.IsDir() {
			if marker == globalMarker {
				return "", false
			}
			return abs, true
		}
		if homeAbs != "" && abs == homeAbs {
			return "", false
		}
		parent := filepath.Dir(abs)
		if parent == abs {
			return "", false
		}
		abs = parent
	}
}

// classifyOpenedConfig determines the provenance of the file actually
// opened. The decision uses, in order:
//
//  1. the lexical path relative to every candidate project root;
//  2. the real path of the opened descriptor (where the platform exposes
//     it), never a re-resolution of the path string, and the project that
//     physically contains that real path even when the selected path was
//     outside it (an external symlink into a repository);
//  3. the pre-open target of a symlink, as a conservative hint for
//     platforms without a descriptor path (it can only classify a file
//     as project-owned, never as user-owned);
//  4. file identity: a regular file with a single hard link cannot alias
//     any project file, so it is provably user-owned;
//  5. an identity scan of the project tree when the descriptor is
//     ambiguous (symlink, hard link, unknown link count).
//
// Because step 5 compares the descriptor's own FileInfo with every
// project entry, provenance follows the file that will be decoded even
// if the path was substituted between open and classification: the audit
// TOCTOU window is closed, not merely narrowed.
//
// Residual limitation: a project process that renames an already-open
// project file out of the tree before classification can make the
// descriptor look user-owned on platforms that report the descriptor's
// current path (Linux included: /proc/self/fd follows the rename). The
// content decoded is still the same descriptor, and a configuration file
// is opened and classified at process startup before any project code
// runs, but the race is not claimed to be impossible.
func classifyOpenedConfig(scopes []*projectScope, home string, linkHint *projectScope, path string, f *os.File, info, lexInfo os.FileInfo) (configOrigin, string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = filepath.Clean(path)
	}

	// 1. The lexical path is inside a project: even a project symlink
	// pointing outside keeps project provenance (fail closed).
	for _, s := range scopes {
		if s == nil {
			continue
		}
		if pathWithin(s.root, abs) || pathWithin(s.realRoot, abs) {
			return originProject, s.root, nil
		}
		if s.rootInfo != nil && withinDirIdentity(s.rootInfo, abs) {
			return originProject, s.root, nil
		}
	}

	// 2. The opened descriptor resolves inside a project. This also
	// recognises an external symlink whose target is a project file.
	if realPath, ok := openedFilePath(f); ok {
		if isDeletedOpenedPath(realPath) {
			// The file was unlinked after open: provenance cannot be
			// established, so trust must fail closed.
			return originProject, projectRootsLabel(scopes), nil
		}
		for _, s := range scopes {
			if s == nil {
				continue
			}
			if pathWithin(s.root, realPath) || pathWithin(s.realRoot, realPath) {
				return originProject, s.root, nil
			}
			if s.rootInfo != nil && withinDirIdentity(s.rootInfo, realPath) {
				return originProject, s.root, nil
			}
		}
		// The descriptor may name a project that was not a candidate:
		// selecting an external symlink from outside the repository must
		// not launder the repository file it points at. The project is
		// discovered from the descriptor's own path, never re-opened.
		if s := scopeForOpenedPath(realPath, home); s != nil {
			return originProject, s.root, nil
		}
	}

	// 3. A conservative pre-open hint for platforms without a descriptor
	// path: if the selected path was a symlink and its target resolved
	// into a project before the descriptor was opened, classify project.
	// The hint can only over-classify as project-owned (fail closed); the
	// bytes decoded always come from the descriptor that was opened.
	if linkHint != nil {
		return originProject, linkHint.root, nil
	}

	// 4. A regular file that still has the inode observed before open
	// and exactly one hard link cannot be another name of a project
	// file. This is the fast path for an ordinary external config.
	if provablySingleName(lexInfo, info) {
		return originUser, "", nil
	}

	// 5. Ambiguous descriptor: compare its identity with every entry of
	// every relevant project tree. Directory entries are stat'ed, file
	// contents are never read.
	for _, s := range scopes {
		if s == nil {
			continue
		}
		found, err := s.containsIdentity(info)
		if err != nil {
			return originUser, "", err
		}
		if found {
			return originProject, s.root, nil
		}
	}
	return originUser, "", nil
}

// pathWithin reports whether p is the root itself or a descendant of it.
// filepath.Rel plus filepath.IsLocal is separator- and boundary-aware;
// a string prefix test would accept /repo-evil for /repo and is never
// used.
func pathWithin(root, p string) bool {
	if root == "" || p == "" {
		return false
	}
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return filepath.IsLocal(rel)
}

// withinDirIdentity compares the identity of the root directory with
// every ancestor of p. It catches case-insensitive filesystems and
// bind-like aliases without trusting string comparison.
func withinDirIdentity(root os.FileInfo, p string) bool {
	dir := filepath.Dir(p)
	for {
		if st, err := os.Stat(dir); err == nil && os.SameFile(root, st) {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

// provablySingleName reports whether the opened file is provably not
// another name of a project file: the pre-open Lstat and the descriptor
// observe the same inode, the path is a regular file (not a symlink),
// and the filesystem reports exactly one hard link.
func provablySingleName(lexInfo, info os.FileInfo) bool {
	if lexInfo == nil || info == nil || !os.SameFile(lexInfo, info) {
		return false
	}
	if !lexInfo.Mode().IsRegular() {
		return false
	}
	n, ok := fileLinkCount(info)
	return ok && n == 1
}

// containsIdentity walks a project tree and reports whether any entry
// shares the descriptor's identity. Only directory metadata is read; no
// file content is opened. An unreadable subtree is an error because
// absence of a match could not then be proven.
func (s *projectScope) containsIdentity(info os.FileInfo) (bool, error) {
	if s == nil || s.realRoot == "" || info == nil {
		return false, nil
	}
	found := false
	err := filepath.WalkDir(s.realRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("cannot verify configuration provenance in %s: %w", p, walkErr)
		}
		if d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return fmt.Errorf("cannot verify configuration provenance for %s: %w", p, err)
		}
		if os.SameFile(fi, info) {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	return found, nil
}

func projectRootsLabel(scopes []*projectScope) string {
	for _, s := range scopes {
		if s != nil {
			return s.root
		}
	}
	return "unknown project"
}

func isDeletedOpenedPath(p string) bool {
	return strings.HasSuffix(p, " (deleted)")
}
