package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ResolveWithin resolves rel under root, following symlinks, and refuses
// any result that escapes root. Non-existent path components are allowed:
// the deepest existing ancestor is resolved through symlinks and the
// remaining components are appended (they cannot be symlinks yet — note
// that a component created later is not covered by this check).
func ResolveWithin(root, rel string) (string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("resolve root: %w", err)
	}
	if resolvedRoot, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = resolvedRoot
	}
	resolved, err := resolveExisting(filepath.Join(absRoot, rel))
	if err != nil {
		return "", err
	}
	inside, err := filepath.Rel(absRoot, resolved)
	if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) || filepath.IsAbs(inside) {
		return "", fmt.Errorf("path %q escapes the root directory", rel)
	}
	return resolved, nil
}

// resolveExisting resolves path through symlinks down to the deepest
// existing ancestor, walking up when components do not exist yet.
func resolveExisting(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err == nil {
		return resolved, nil
	}
	if !os.IsNotExist(err) {
		return "", fmt.Errorf("resolve %q: %w", path, err)
	}
	parent, base := filepath.Split(filepath.Clean(path))
	parent = filepath.Clean(parent)
	resolvedParent, parentErr := filepath.EvalSymlinks(parent)
	if parentErr != nil {
		if !os.IsNotExist(parentErr) {
			return "", fmt.Errorf("resolve %q: %w", parent, parentErr)
		}
		resolvedParent, err = resolveExisting(parent)
		if err != nil {
			return "", err
		}
	}
	return filepath.Join(resolvedParent, base), nil
}
