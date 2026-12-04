package workflowdef

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/obelix-agency/obelix/internal/workflow"
)

// Source names of the three definition libraries.
const (
	SourceBuiltin = "builtin"
	SourceUser    = "user"
	SourceProject = "project"
)

// ErrNotFound is returned when no definition matches the reference.
var ErrNotFound = errors.New("workflow not found")

// ErrAmbiguous is returned when the same workflow id and version is
// defined in several sources: ΦBelix never silently picks one.
var ErrAmbiguous = errors.New("workflow id is defined in multiple sources")

// SplitRef parses a workflow reference into id and pinned version.
// "product-discovery@1.0.0" → ("product-discovery", "1.0.0");
// "product-discovery" → ("product-discovery", "").
func SplitRef(ref string) (string, string) {
	ref = strings.TrimSpace(ref)
	id, version, found := strings.Cut(ref, "@")
	if !found {
		return id, ""
	}
	return id, strings.TrimSpace(version)
}

// Registry resolves declarative workflows from three libraries: built-ins
// shipped with ΦBelix, user definitions (workspace) and project
// definitions. Files are re-read on each resolution so edits are picked up
// by new runs — created runs keep their own persisted snapshot (the
// immutable picture lives in the workflows table, not in these files).
type Registry struct {
	userDir    string
	projectDir string
}

// NewRegistry builds the resolver. Empty directories are skipped.
func NewRegistry(userDir, projectDir string) *Registry {
	return &Registry{userDir: userDir, projectDir: projectDir}
}

// Entry is one discovered workflow (or one invalid file you should know
// about).
type Entry struct {
	ID       string `json:"id"`
	Version  string `json:"version"`
	Name     string `json:"name"`
	Source   string `json:"source"`
	Steps    int    `json:"steps"`
	Composed bool   `json:"composed,omitempty"`
	Path     string `json:"-"`
	Err      error  `json:"-"`
	Decl     *Decl  `json:"-"`
}

// Discover lists every definition found in the enabled libraries. Invalid
// files are reported with a non-nil Err and are never executable; the
// listing is deterministic.
func (r *Registry) Discover() []Entry {
	var out []Entry
	out = append(out, builtinEntries()...)
	out = append(out, r.scanDir(SourceUser, r.userDir)...)
	out = append(out, r.scanDir(SourceProject, r.projectDir)...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].ID != out[j].ID {
			return out[i].ID < out[j].ID
		}
		return out[i].Source < out[j].Source
	})
	return out
}

// Resolve maps a reference — id, or id@version — and its compose
// references onto a compiled, validated definition ready for the engine.
// The same id pinned to the same version in several sources is ambiguous
// and refused.
func (r *Registry) Resolve(ref string) (*workflow.Definition, error) {
	return r.ResolveFrom(ref, "")
}

// MaxResolveCalls bounds the total number of definitions resolved for one
// top-level reference. Composition is fan-out (up to 8 blocks at depth 4),
// so a depth guard alone does not bound the work; the budget does.
const MaxResolveCalls = 512

// ResolveFrom resolves a workflow, optionally requiring a source library.
// Without a source, competing latest ID/version definitions are ambiguous.
func (r *Registry) ResolveFrom(ref, source string) (*workflow.Definition, error) {
	st := &resolveState{
		entries:  r.Discover(),
		memo:     map[string]*workflow.Definition{},
		visiting: map[string]bool{},
	}
	return r.resolve(st, strings.TrimSpace(ref), source, 0)
}

// Lookup selects the registry entry a reference designates, applying the
// same latest-version and ambiguity rules as ResolveFrom without compiling
// it. It lets inspection commands show exactly what a run would select.
func (r *Registry) Lookup(ref, source string) (*Entry, error) {
	id, version := SplitRef(strings.TrimSpace(ref))
	if id == "" {
		return nil, fmt.Errorf("%w: empty workflow reference", ErrNotFound)
	}
	return lookupEntry(r.Discover(), id, version, source)
}

// Resolver returns a Resolver for callers that already hold a parsed
// declaration and need its compose blocks expanded. Blocks resolve one level
// deep (never at depth 0), so upstream producers are checked on the fully
// assembled result by the caller, exactly as Registry.Resolve does. The
// discovery snapshot is taken once per resolver, not once per block.
func (r *Registry) Resolver() Resolver {
	var st *resolveState
	return func(id, version, source string) (*workflow.Definition, error) {
		if st == nil {
			st = &resolveState{
				entries:  r.Discover(),
				memo:     map[string]*workflow.Definition{},
				visiting: map[string]bool{},
			}
		}
		return r.resolve(st, id+versionSuffix(version), source, 1)
	}
}

// resolveState is one resolution session: a single discovery snapshot, a
// memo of compiled sub-workflows and the current composition path.
type resolveState struct {
	entries  []Entry
	memo     map[string]*workflow.Definition
	visiting map[string]bool
	calls    int
}

func (r *Registry) resolve(st *resolveState, ref, source string, depth int) (*workflow.Definition, error) {
	if depth > MaxComposeDepth {
		return nil, fmt.Errorf("composition depth exceeds %d", MaxComposeDepth)
	}
	st.calls++
	if st.calls > MaxResolveCalls {
		return nil, fmt.Errorf("composition exceeds the %d resolution budget", MaxResolveCalls)
	}
	id, version := SplitRef(ref)
	if id == "" {
		return nil, fmt.Errorf("%w: empty workflow reference", ErrNotFound)
	}

	entry, err := lookupEntry(st.entries, id, version, source)
	if err != nil {
		return nil, err
	}
	if entry.Err != nil {
		return nil, fmt.Errorf("workflow %q is invalid: %w", id, entry.Err)
	}
	if entry.Decl == nil {
		return nil, fmt.Errorf("%w: workflow %q declaration is unreadable", ErrNotFound, id)
	}

	key := entry.Source + "|" + entry.ID + "@" + entry.Version
	if depth > 0 {
		if def, ok := st.memo[key]; ok {
			return def, nil
		}
	}
	if st.visiting[key] {
		return nil, fmt.Errorf("composition cycle detected at workflow %q", id)
	}
	st.visiting[key] = true
	// The visiting set is the current resolution path, not every workflow
	// resolved so far: a sibling compose block may reference the same
	// workflow again (that is a duplicate-step error, not a cycle).
	defer delete(st.visiting, key)

	resolver := func(blockID, blockVersion, blockSource string) (*workflow.Definition, error) {
		return r.resolve(st, blockID+versionSuffix(blockVersion), blockSource, depth+1)
	}
	compiled, err := CompileComposed(entry.Decl, resolver)
	if err != nil {
		return nil, err
	}
	// Upstream references are checked against the fully assembled workflow:
	// a composed block legitimately consumes a deliverable produced by an
	// earlier block, so the check only makes sense at the top of the
	// resolution (depth 0), never on an isolated sub-block.
	if depth == 0 {
		if err := CheckUpstreamProducers(compiled); err != nil {
			return nil, err
		}
	}
	// Normalize provenance to the library name (Compile keeps d.Source,
	// which is the file path for file-sourced declarations).
	compiled.Source = entry.Source
	if entry.Source != SourceBuiltin {
		compiled.Untrusted = true
	}
	if depth > 0 {
		st.memo[key] = compiled
	}
	return compiled, nil
}

// lookupEntry selects one entry among a discovery snapshot. Invalid files
// are only selected when no valid definition matches, so an inspection can
// report the validation error while a run still refuses it.
func lookupEntry(entries []Entry, id, version, source string) (*Entry, error) {
	var matches []Entry
	for _, entry := range entries {
		if entry.ID != id || (source != "" && entry.Source != source) {
			continue
		}
		if version != "" && entry.Version != version {
			continue
		}
		matches = append(matches, entry)
	}
	if len(matches) == 0 {
		if version != "" {
			return nil, fmt.Errorf("%w: workflow %q version %q", ErrNotFound, id, version)
		}
		return nil, fmt.Errorf("%w: workflow %q", ErrNotFound, id)
	}

	var valid []Entry
	for _, m := range matches {
		if m.Err == nil && m.Decl != nil {
			valid = append(valid, m)
		}
	}
	if len(valid) == 0 {
		return &matches[0], nil
	}
	matches = valid

	// Unpinned reference: select the latest version deterministically, but
	// never silently across libraries. Two sources offering different
	// versions of the same id is an ambiguity: picking the highest would
	// let a project file shadow a built-in without warning.
	if version == "" {
		versions := map[string]bool{}
		sources := map[string]bool{}
		for _, m := range matches {
			versions[m.Version] = true
			sources[m.Source] = true
		}
		if len(versions) > 1 && len(sources) > 1 {
			var defs []string
			for _, m := range matches {
				defs = append(defs, m.Source+"@"+m.Version+" ("+m.Path+")")
			}
			return nil, fmt.Errorf("%w: workflow %q is defined in several sources with different versions: %s — pin a version or a source to disambiguate",
				ErrAmbiguous, id, strings.Join(defs, ", "))
		}
		latest := ""
		for _, m := range matches {
			if latest == "" || compareSemver(m.Version, latest) > 0 {
				latest = m.Version
			}
		}
		version = latest
	}

	// Never select silently among competing definitions of the same id
	// and version.
	var same []Entry
	for _, m := range matches {
		if m.Version == version {
			same = append(same, m)
		}
	}
	if len(same) > 1 {
		var defs []string
		for _, m := range same {
			defs = append(defs, m.Source+" ("+m.Path+")")
		}
		return nil, fmt.Errorf("%w: workflow %q version %q is defined in: %s — rename one of them to disambiguate",
			ErrAmbiguous, id, version, strings.Join(defs, ", "))
	}
	return &same[0], nil
}

// compareSemver orders two X.Y.Z versions; -1, 0 or 1. Components are
// compared as decimal strings so arbitrarily large values cannot overflow.
func compareSemver(a, b string) int {
	as := strings.Split(a, ".")
	bs := strings.Split(b, ".")
	for i := 0; i < 3; i++ {
		if c := compareVersionPart(partAt(as, i), partAt(bs, i)); c != 0 {
			return c
		}
	}
	return 0
}

func partAt(parts []string, i int) string {
	if i >= len(parts) {
		return "0"
	}
	return parts[i]
}

func compareVersionPart(a, b string) int {
	a = strings.TrimLeft(a, "0")
	if a == "" {
		a = "0"
	}
	b = strings.TrimLeft(b, "0")
	if b == "" {
		b = "0"
	}
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
	}
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// scanDir reads every *.yaml and *.yml file of one library directory.
func (r *Registry) scanDir(source, dir string) []Entry {
	if dir == "" {
		return nil
	}
	var files []string
	for _, pattern := range []string{"*.yaml", "*.yml"} {
		matched, err := filepath.Glob(filepath.Join(dir, pattern))
		if err == nil {
			files = append(files, matched...)
		}
	}
	if len(files) == 0 {
		return nil
	}
	sort.Strings(files)
	out := make([]Entry, 0, len(files))
	for _, path := range files {
		info, statErr := os.Lstat(path)
		if statErr != nil {
			out = append(out, Entry{Source: source, Path: path, Err: fmt.Errorf("%s: %w", path, statErr)})
			continue
		}
		if !info.Mode().IsRegular() {
			out = append(out, Entry{Source: source, Path: path, Err: fmt.Errorf("%s: workflow file must be a regular non-symlink file", path)})
			continue
		}
		if info.Mode().Perm()&0o002 != 0 {
			out = append(out, Entry{Source: source, Path: path, Err: fmt.Errorf("%s: workflow file must not be world-writable", path)})
			continue
		}
		decl, err := LoadFile(path)
		if err != nil {
			out = append(out, Entry{Source: source, Path: path, Err: err})
			continue
		}
		decl.Source = source
		if err := Validate(decl); err != nil {
			// Keep the parsed identity so `workflow inspect` can report the
			// invalid definition by id instead of a bare path.
			out = append(out, Entry{
				ID: decl.Metadata.ID, Version: decl.Metadata.Version,
				Name: decl.Metadata.Name, Source: source,
				Path:     path,
				Steps:    len(decl.Spec.Steps),
				Composed: len(decl.Spec.Compose) > 0,
				Decl:     decl,
				Err:      err,
			})
			continue
		}
		out = append(out, Entry{
			ID: decl.Metadata.ID, Version: decl.Metadata.Version,
			Name: decl.Metadata.Name, Source: source,
			Path:     path,
			Steps:    len(decl.Spec.Steps),
			Composed: len(decl.Spec.Compose) > 0,
			Decl:     decl,
		})
	}
	return out
}

// builtinEntries renders the embedded definitions as registry entries.
func builtinEntries() []Entry {
	var out []Entry
	for _, data := range builtins() {
		decl, err := Parse(data)
		if err != nil {
			out = append(out, Entry{Source: SourceBuiltin, Err: fmt.Errorf("embedded workflow: %w", err)})
			continue
		}
		if err := Validate(decl); err != nil {
			out = append(out, Entry{Source: SourceBuiltin, Err: err})
			continue
		}
		decl.Source = SourceBuiltin
		out = append(out, Entry{
			ID:       decl.Metadata.ID,
			Version:  decl.Metadata.Version,
			Name:     decl.Metadata.Name,
			Source:   SourceBuiltin,
			Steps:    len(decl.Spec.Steps),
			Composed: len(decl.Spec.Compose) > 0,
			Decl:     decl,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func versionSuffix(version string) string {
	if strings.TrimSpace(version) == "" {
		return ""
	}
	return "@" + strings.TrimSpace(version)
}
