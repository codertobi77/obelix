// Package gstack integrates the external gstack dependency as a skill
// provider. gstack supplies the working methods; ΦBelix discovers its
// installation dynamically, reads the SKILL.md metadata and never modifies
// its files.
package gstack

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrNotFound is returned when no gstack installation can be located.
var ErrNotFound = errors.New("gstack installation not found")

// Installation is one gstack installation on disk.
type Installation struct {
	Root    string `json:"root"`    // installation directory
	Version string `json:"version"` // contents of the VERSION file, when present
	Source  string `json:"source"`  // where the path came from: config | env | discovered
}

// Candidate returns the ordered list of locations Find consults for the
// given configuration: the configured path, $GSTACK_HOME, then well-known
// user-level default locations. It exists so diagnostics can show what
// was checked. The project working directory is deliberately absent: a
// skill library inside the repository under audit is repository content,
// and must never silently become trusted agent instructions. A user who
// wants a specific installation names it in the global configuration
// (gstack.path), which is trusted user configuration.
func Candidate(cfgPath, home, cwd string) []string {
	var paths []string
	if cfgPath != "" {
		paths = append(paths, expandTilde(cfgPath, home))
	}
	if env := os.Getenv("GSTACK_HOME"); env != "" {
		paths = append(paths, expandTilde(env, home))
	}
	paths = append(paths,
		filepath.Join(home, ".claude", "skills", "gstack"),
		filepath.Join(home, ".config", "gstack"),
		filepath.Join(home, "gstack"),
	)
	return paths
}

// Find locates the gstack installation to use. The configured path wins
// when set, then $GSTACK_HOME, then the well-known defaults. When nothing
// matches, ErrNotFound wraps the list of paths that were checked.
func Find(cfgPath string, autoDiscover bool, home, cwd string) (*Installation, error) {
	checked := []string{}
	for _, p := range Candidate(cfgPath, home, cwd) {
		checked = append(checked, p)
		if cfgPath != "" && p == expandTilde(cfgPath, home) {
			inst, ok := inspect(p, "config")
			if ok {
				return inst, nil
			}
			continue
		}
		if !autoDiscover {
			continue
		}
		if inst, ok := inspect(p, sourceOf(p, cfgPath)); ok {
			return inst, nil
		}
	}
	if cfgPath != "" {
		return nil, fmt.Errorf("%w: configured path %q is not a gstack installation (checked: %s)",
			ErrNotFound, cfgPath, strings.Join(checked, ", "))
	}
	return nil, fmt.Errorf("%w (looked at: %s)", ErrNotFound, strings.Join(checked, ", "))
}

func sourceOf(path, cfgPath string) string {
	if env := os.Getenv("GSTACK_HOME"); env != "" && path == expandTilde(env, os.Getenv("HOME")) {
		return "env:GSTACK_HOME"
	}
	return "discovered"
}

func inspect(root, source string) (*Installation, bool) {
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		return nil, false
	}
	if !hasSkillEntries(root) {
		return nil, false
	}
	return &Installation{Root: root, Version: readVersion(root), Source: source}, true
}

// hasSkillEntries checks whether the candidate root holds skill files or a
// VERSION marker. It reuses the discovery walker so installation validity
// and skill discovery can never disagree about what counts as a skill.
func hasSkillEntries(root string) bool {
	if fileExists(filepath.Join(root, "VERSION")) {
		return true
	}
	return len(collectSkillFiles(root, 0, nil)) > 0
}

func readVersion(root string) string {
	data, err := os.ReadFile(filepath.Join(root, "VERSION"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(firstLine(string(data)))
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}

func expandTilde(p, home string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		return filepath.Join(home, strings.TrimPrefix(p, "~/"))
	}
	return p
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func listDir(path string) []os.DirEntry {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil
	}
	return entries
}
