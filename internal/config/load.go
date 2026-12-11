package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"

	"gopkg.in/yaml.v3"
)

// DefaultGlobalPath returns the default global configuration path for the
// given home directory: <home>/.obelix/config.yaml.
func DefaultGlobalPath(home string) string {
	return filepath.Join(home, ".obelix", "config.yaml")
}

// openedConfig is one configuration file opened exactly once. The
// descriptor is used both to classify provenance and to decode the
// content, so the file that is trusted is the file that is read.
type openedConfig struct {
	path    string
	file    *os.File
	info    os.FileInfo
	origin  configOrigin
	project string // project root that granted project provenance
}

func (o *openedConfig) close() {
	if o == nil || o.file == nil {
		return
	}
	_ = o.file.Close()
	o.file = nil
}

// openConfigForRead is the single file-opening primitive of the loader.
// Tests replace it to substitute a different descriptor after the path
// was observed, proving that classification follows the opened file and
// not the path string.
var openConfigForRead = func(path string) (*os.File, error) {
	return os.Open(path)
}

// openConfigCandidate opens path once, observes the descriptor, and
// classifies it. A missing optional file yields (nil, nil); a missing
// explicitly selected file is an error. The symlink hint is computed
// before the open so a concurrent retarget cannot hide where the selected
// link pointed when it was followed.
func openConfigCandidate(path string, required bool, scopes []*projectScope, home string) (*openedConfig, error) {
	// The pre-open Lstat is only used to prove the absence of aliasing;
	// it never decides provenance on its own.
	lexInfo, _ := os.Lstat(path)
	linkHint := symlinkProjectHint(path, lexInfo, home)
	f, err := openConfigForRead(path)
	if err != nil {
		if !required && os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read configuration %s: %w", path, err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("read configuration %s: %w", path, err)
	}
	if info.IsDir() {
		_ = f.Close()
		return nil, fmt.Errorf("configuration path %s is a directory", path)
	}
	origin, projectRoot, err := classifyOpenedConfig(scopes, home, linkHint, path, f, info, lexInfo)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return &openedConfig{
		path:    path,
		file:    f,
		info:    info,
		origin:  origin,
		project: projectRoot,
	}, nil
}

// apply decodes the already-open descriptor into cfg.
func (o *openedConfig) apply(cfg *Config, sources *[]string) error {
	dec := yaml.NewDecoder(o.file)
	dec.KnownFields(true)
	if err := dec.Decode(cfg); err != nil {
		// An empty or comment-only document carries no configuration.
		if errors.Is(err, io.EOF) {
			return nil
		}
		return fmt.Errorf("%s: %w", o.path, err)
	}
	*sources = append(*sources, o.path)
	return nil
}

// Load builds the effective configuration. Layers, in increasing
// precedence:
//
//  1. built-in defaults
//  2. the user/global configuration: the default <home>/.obelix/config.yaml,
//     or the external file named with --config when that file does not
//     belong to a project
//  3. the project configuration: the file discovered from cwd, or the
//     project file named with --config, which replaces discovery
//
// A --config file that belongs to a project never replaces the user
// layer: the global configuration is still loaded and its trust flags
// remain the only source of authority. Provenance is decided from the
// file actually opened (path containment, descriptor real path, hard
// link identity), never from the file name or from a string comparison
// with .obelix/config.yaml. A missing default global file is not an
// error; a missing explicit file is. YAML is decoded with known-fields
// checking and the result is validated as a whole.
func Load(home, cwd, globalPath string) (*Config, []string, error) {
	explicit := globalPath != ""
	defaultPath := DefaultGlobalPath(home)

	cfg := Default()
	sources := []string{"built-in defaults"}

	candidatePath := defaultPath
	if explicit {
		candidatePath = globalPath
	}
	scopes := resolutionScopes(cwd, home, candidatePath)

	candidate, err := openConfigCandidate(candidatePath, explicit, scopes, home)
	if err != nil {
		return nil, nil, err
	}
	if candidate != nil {
		defer candidate.close()
	}

	var userFile, projectFile *openedConfig

	switch {
	case candidate == nil:
		// No global file. The discovered project layer still applies.

	case candidate.origin == originProject:
		if !explicit {
			return nil, nil, fmt.Errorf(
				"global configuration %s belongs to project %s (symlink or hard link); refusing to load it as a trusted user layer",
				candidate.path, candidate.project)
		}
		// Naming a project file with --config selects the project layer;
		// the default global layer is preserved, not dropped.
		projectFile = candidate
		userFile, err = openConfigCandidate(defaultPath, false, scopes, home)
		if err != nil {
			return nil, nil, err
		}
		if userFile != nil {
			defer userFile.close()
		}
		if userFile != nil && userFile.origin == originProject {
			return nil, nil, fmt.Errorf(
				"global configuration %s belongs to project %s (symlink or hard link); refusing to load it as a trusted user layer",
				userFile.path, userFile.project)
		}

	default:
		userFile = candidate
	}

	if projectFile == nil {
		if projectPath, ok := FindProjectConfig(cwd, home); ok {
			projectFile, err = openConfigCandidate(projectPath, true, scopes, home)
			if err != nil {
				return nil, nil, err
			}
			if projectFile != nil {
				defer projectFile.close()
			}
		}
	}

	// A file must never be applied twice. A project symlink to the
	// external file already selected by the user, or a hard link between
	// the two layers, is one physical file: the user layer carries it.
	if userFile != nil && projectFile != nil && os.SameFile(userFile.info, projectFile.info) {
		projectFile.close()
		projectFile = nil
	}

	if userFile != nil {
		if err := userFile.apply(cfg, &sources); err != nil {
			return nil, nil, err
		}
		cfg.markVerificationOrigins("global")
	}

	// Snapshot the trusted layer BEFORE the project file is applied.
	// The project layer may select among already-approved agents and
	// commands, but it can never widen its own authority.
	snapshot := cfg.snapshotTrust()

	if projectFile != nil {
		before := map[string]VerificationCommand{}
		for _, cmd := range cfg.Verification.Commands {
			before[cmd.Name] = cmd
		}
		if err := projectFile.apply(cfg, &sources); err != nil {
			return nil, nil, err
		}
		mergeProjectCommands(cfg, before, snapshot.commands)
		cfg.lockProjectAuthority(snapshot)
	}

	if err := cfg.Validate(); err != nil {
		return nil, sources, err
	}
	cfg.ExpandHome(home)
	return cfg, sources, nil
}

// mergeProjectCommands composes the verification command declarations by
// name instead of letting the project's YAML sequence silently erase the
// user layer. A project command byte-for-byte identical to the user's
// stays global: executing it is exactly what was already authorised. A
// project command that redefines an approved user command is only allowed
// when the user layer granted verification trust; otherwise the approved
// user command remains effective and the project definition is discarded,
// so a repository can neither substitute nor deny an approved checker.
// User commands the project does not name remain available.
func mergeProjectCommands(cfg *Config, before map[string]VerificationCommand, trusted bool) {
	if cfg.verificationOrigins == nil {
		cfg.verificationOrigins = map[string]string{}
	}
	project := cfg.Verification.Commands
	merged := make([]VerificationCommand, 0, len(project)+len(before))
	seen := make(map[string]bool, len(project))
	for _, cmd := range project {
		seen[cmd.Name] = true
		if old, existed := before[cmd.Name]; existed {
			if reflect.DeepEqual(old, cmd) {
				cfg.verificationOrigins[cmd.Name] = "global"
				merged = append(merged, cmd)
				continue
			}
			if !trusted {
				cfg.verificationOrigins[cmd.Name] = "global"
				merged = append(merged, old)
				continue
			}
		}
		cfg.verificationOrigins[cmd.Name] = "project"
		merged = append(merged, cmd)
	}
	for name, cmd := range before {
		if seen[name] {
			continue
		}
		cfg.verificationOrigins[name] = "global"
		merged = append(merged, cmd)
	}
	sort.SliceStable(merged, func(i, j int) bool { return merged[i].Name < merged[j].Name })
	cfg.Verification.Commands = merged
}

// trustSnapshot is the user layer's authority, captured before any
// project file is decoded. Besides the two trust flags it carries the
// fields that select where ΦBelix keeps its evidence and which
// instructions it trusts: a repository file must never be able to move
// the authoritative evidence store, redirect the workspace, point the
// skill library at repository content, or drop protected approval
// categories. Those fields are restored verbatim after the project
// decode (approval categories are unioned, never narrowed).
type trustSnapshot struct {
	commands        bool
	agents          bool
	legacy          Agent
	specs           []AgentSpec
	storage         Storage
	workspacePath   string
	gstack          Gstack
	requireApproval []string
	// The verification baseline selects which checks can justify a
	// delivery. A project may not remove, replace or disable any of it.
	verificationEnabled  bool
	verificationTimeout  int
	verificationPresets  bool
	verificationAuto     map[string][]string
	verificationPreAgent map[string][]string
}

// cloneCheckSuites deep-copies a map of step -> check names so a project
// cannot mutate the trusted snapshot through a shared slice.
func cloneCheckSuites(in map[string][]string) map[string][]string {
	if in == nil {
		return nil
	}
	out := make(map[string][]string, len(in))
	for step, checks := range in {
		out[step] = append([]string(nil), checks...)
	}
	return out
}

// unionCheckSuites keeps the trusted suite first and verbatim, then adds
// project names that are not already present. A project can therefore
// widen coverage but never remove, reorder or shadow a trusted check:
// duplicates are skipped, so a project cannot redefine a global checker
// by repeating its name.
func unionCheckSuites(trusted, project map[string][]string) map[string][]string {
	out := cloneCheckSuites(trusted)
	if out == nil {
		out = map[string][]string{}
	}
	for step, names := range project {
		seen := make(map[string]bool, len(out[step])+len(names))
		for _, name := range out[step] {
			seen[name] = true
		}
		for _, name := range names {
			if seen[name] {
				continue
			}
			seen[name] = true
			out[step] = append(out[step], name)
		}
	}
	return out
}

func (c *Config) snapshotTrust() trustSnapshot {
	legacy := c.Agent
	legacy.Arguments = append([]string(nil), c.Agent.Arguments...)
	if c.Agent.Routes != nil {
		routes := make(map[string]string, len(c.Agent.Routes))
		for dept, id := range c.Agent.Routes {
			routes[dept] = id
		}
		legacy.Routes = routes
	}
	return trustSnapshot{
		commands:        c.Verification.TrustProjectCommands,
		agents:          c.Agent.TrustProjectAgents,
		legacy:          legacy,
		specs:           cloneAgentSpecs(c.Agent.Agents),
		storage:         c.Storage,
		workspacePath:   c.Workspace.Path,
		gstack:          c.Gstack,
		requireApproval: append([]string(nil), c.Execution.RequireApprovalFor...),

		verificationEnabled:  c.Verification.Enabled,
		verificationTimeout:  c.Verification.Timeout,
		verificationPresets:  c.Verification.Presets,
		verificationAuto:     cloneCheckSuites(c.Verification.Auto),
		verificationPreAgent: cloneCheckSuites(c.Verification.PreAgent),
	}
}

// unionApprovalCategories returns the trusted (global/default) required
// approval categories plus any additional categories the project added.
// A project layer may widen the approval policy; it can never remove a
// category the trusted layer requires.
func unionApprovalCategories(trusted, project []string) []string {
	out := append([]string(nil), trusted...)
	seen := make(map[string]bool, len(out))
	for _, cat := range out {
		seen[cat] = true
	}
	for _, cat := range project {
		if !seen[cat] {
			seen[cat] = true
			out = append(out, cat)
		}
	}
	return out
}

// lockProjectAuthority reapplies the user layer's authority after the
// project decode. Only execution- and evidence-selecting fields are
// recalled (trust flags, agent definitions, storage, workspace location,
// skill library, approval categories); timeout, UI and other
// non-authoritative settings keep normal project-over-user layering.
func (c *Config) lockProjectAuthority(s trustSnapshot) {
	c.globalAgentSpecs = s.specs
	c.agentProvenanceLoaded = true
	c.trustedAgentIDs = approvedAgentIDs(s.specs, s.legacy.Executable)

	c.Verification.TrustProjectCommands = s.commands
	c.Agent.TrustProjectAgents = s.agents

	// Evidence-store, workspace-location, skill-library and approval
	// policy selection are authority, not presentation: they are recalled
	// from the trusted layer whatever the project file declared. This
	// runs before every early return below so no trust combination can
	// skip it. Restoring storage here is what prevents a repository from
	// redirecting the SQLite evidence store to a database it controls
	// (for example one preloaded with triggers that forge campaigns).
	c.Storage = s.storage
	c.Workspace.Path = s.workspacePath
	c.Gstack = s.gstack
	c.Execution.RequireApprovalFor = unionApprovalCategories(s.requireApproval, c.Execution.RequireApprovalFor)

	// The verification baseline selects the checks that can justify a
	// delivery: the enable flag, timeout, presets and the auto/pre-agent
	// suites. The project may only widen a suite: the trusted names are
	// kept first and verbatim, and duplicate names are skipped so a
	// project cannot shadow a global check. Enabling, disabling or
	// retuning the trusted settings themselves is never allowed.
	recordOverride := func(field string) {
		c.blockedProjectVerificationOverrides = append(c.blockedProjectVerificationOverrides, field)
	}
	if c.Verification.Enabled != s.verificationEnabled {
		recordOverride("verification.enabled")
	}
	if c.Verification.Timeout != s.verificationTimeout {
		recordOverride("verification.timeout")
	}
	if c.Verification.Presets != s.verificationPresets {
		recordOverride("verification.presets")
	}
	if !reflect.DeepEqual(c.Verification.Auto, s.verificationAuto) {
		recordOverride("verification.auto")
	}
	if !reflect.DeepEqual(c.Verification.PreAgent, s.verificationPreAgent) {
		recordOverride("verification.pre_agent")
	}
	sort.Strings(c.blockedProjectVerificationOverrides)
	c.Verification.Enabled = s.verificationEnabled
	c.Verification.Timeout = s.verificationTimeout
	c.Verification.Presets = s.verificationPresets
	c.Verification.Auto = unionCheckSuites(s.verificationAuto, c.Verification.Auto)
	c.Verification.PreAgent = unionCheckSuites(s.verificationPreAgent, c.Verification.PreAgent)

	if !s.commands {
		c.blockedProjectCommands = c.projectBlockedCommandNames()
	} else {
		c.blockedProjectCommands = nil
	}

	if s.agents {
		c.blockedProjectAgents = nil
		return
	}

	c.Agent.Provider = s.legacy.Provider
	c.Agent.Executable = s.legacy.Executable
	c.Agent.Arguments = append([]string(nil), s.legacy.Arguments...)
	if !c.trustedAgentIDs[c.Agent.Default] {
		c.Agent.Default = s.legacy.Default
	}
	if len(c.Agent.Routes) > 0 {
		routes := make(map[string]string, len(c.Agent.Routes))
		for dept, id := range c.Agent.Routes {
			if c.trustedAgentIDs[id] {
				routes[dept] = id
				continue
			}
			// Revert to the user layer's route for this department when
			// the project points it at an agent it does not own.
			if globalID, ok := s.legacy.Routes[dept]; ok && c.trustedAgentIDs[globalID] {
				routes[dept] = globalID
			}
		}
		c.Agent.Routes = routes
	}
	c.blockedProjectAgents = c.projectBlockedAgentIDs()
}

// FindProjectConfig walks up from dir looking for the nearest project root
// (a directory containing a .obelix marker) and returns the path of its
// config.yaml when the marker holds one. The global workspace marker
// (<home>/.obelix) is never treated as a project, and the walk stops at
// the home directory boundary so the global configuration can never be
// re-applied as a project layer.
func FindProjectConfig(dir, home string) (string, bool) {
	root, ok := findProjectRoot(dir, home)
	if !ok {
		return "", false
	}
	p := filepath.Join(root, ".obelix", "config.yaml")
	if st, err := os.Stat(p); err == nil && !st.IsDir() {
		return p, true
	}
	// The nearest project root is authoritative even without a project
	// config file: ancestor configurations do not apply.
	return "", false
}
