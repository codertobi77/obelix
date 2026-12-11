package verify

import (
	"bytes"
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
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/obelix-agency/obelix/internal/process"
	"github.com/obelix-agency/obelix/internal/storage"
	"github.com/obelix-agency/obelix/internal/workspace"
)

// ---------- small parameter helpers ----------

func paramString(params map[string]any, key, fallback string) string {
	if value, ok := params[key]; ok {
		if s, ok := value.(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return fallback
}

func paramStrings(params map[string]any, key string) []string {
	value, ok := params[key]
	if !ok {
		return nil
	}
	switch typed := value.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		if typed == "" {
			return nil
		}
		return []string{typed}
	}
	return nil
}

func paramBool(params map[string]any, key string, fallback bool) bool {
	if value, ok := params[key]; ok {
		if b, ok := value.(bool); ok {
			return b
		}
	}
	return fallback
}

func baseDir(in Input) string {
	if in.WorkspacePath != "" {
		return in.WorkspacePath
	}
	return in.ProjectRoot
}

// resolveWithin confines a relative path to a base directory.
func resolveWithin(base, rel string) (string, error) {
	if strings.TrimSpace(base) == "" {
		return "", errors.New("no base directory")
	}
	if strings.TrimSpace(rel) == "" || filepath.IsAbs(rel) {
		return "", fmt.Errorf("path %q must be relative", rel)
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes the base directory", rel)
	}
	return filepath.Join(base, clean), nil
}

func hashHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ---------- integrity ----------

type integrityChecker struct{}

func (integrityChecker) Type() string { return "integrity" }
func (integrityChecker) Description() string {
	return "verify the change set against the workspace and its patch hash"
}
func (integrityChecker) Check(_ context.Context, in Input, _ map[string]any) Result {
	if in.ChangeSet == nil || in.WorkspacePath == "" {
		return Result{Status: Blocked, Summary: "no isolated workspace captured for this step"}
	}
	if err := workspace.New("", in.Clock).Verify(in.WorkspacePath, in.Files); err != nil {
		return Result{Status: Failed, Summary: "workspace no longer matches the captured change set", Details: []string{err.Error()}}
	}
	if in.ChangeSet.PatchSHA256 != "" && hashHex([]byte(in.ChangeSet.Patch)) != in.ChangeSet.PatchSHA256 {
		return Result{Status: Failed, Summary: "change set patch hash does not match its content"}
	}
	return Result{Status: Passed, Summary: fmt.Sprintf("%d changed files match the captured hashes", len(in.Files))}
}

// ---------- secrets ----------

var secretPatterns = []struct {
	name string
	re   *regexp.Regexp
}{
	{"private-key", regexp.MustCompile(`-----BEGIN (RSA |EC |OPENSSH |DSA )?PRIVATE KEY-----`)},
	{"aws-access-key", regexp.MustCompile(`AKIA[0-9A-Z]{16}`)},
	{"github-token", regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{36}`)},
	{"openai-key", regexp.MustCompile(`sk-[A-Za-z0-9]{20,}`)},
	{"slack-token", regexp.MustCompile(`xox[baprs]-[A-Za-z0-9-]{10,}`)},
	{"assigned-secret", regexp.MustCompile(`(?i)(api[_-]?key|secret|token|password)\s*[:=]\s*["'][^"']{8,}["']`)},
}

type secretsChecker struct{}

func (secretsChecker) Type() string { return "secrets" }
func (secretsChecker) Description() string {
	return "scan changed text files for high-confidence secret patterns"
}

func (secretsChecker) Check(_ context.Context, in Input, _ map[string]any) Result {
	if len(in.Files) == 0 {
		return Result{Status: Blocked, Summary: "no changed files to scan"}
	}
	base := baseDir(in)
	if base == "" {
		return Result{Status: Blocked, Summary: "no project or workspace directory"}
	}
	var found []string
	var unscannable []string
	scanned := 0
	for _, file := range in.Files {
		if file.Status == storage.ChangeDeleted {
			continue
		}
		full, err := resolveWithin(base, file.Path)
		if err != nil {
			unscannable = append(unscannable, err.Error())
			continue
		}
		details, bad, scanErr := scanFileSecrets(full, file.Path)
		found = append(found, details...)
		if scanErr != nil {
			unscannable = append(unscannable, fmt.Sprintf("%s: unreadable: %v", file.Path, scanErr))
			continue
		}
		if bad != "" {
			unscannable = append(unscannable, bad)
			continue
		}
		scanned++
	}
	if len(found) > 0 {
		return Result{Status: Failed, Summary: fmt.Sprintf("%d possible secret(s) in changed files", len(found)), Details: found}
	}
	if len(unscannable) > 0 {
		return Result{Status: Blocked, Summary: fmt.Sprintf("%d changed file(s) could not be scanned for secrets", len(unscannable)), Details: unscannable}
	}
	return Result{Status: Passed, Summary: fmt.Sprintf("no secret pattern found in %d changed text file(s)", scanned)}
}

// scanFileSecrets streams one regular file looking for secret patterns.
// The matched value is never included in a detail: only its location and
// pattern name. Binary content, non-regular files and files beyond the
// scan budget are reported as unscannable rather than silently clean.
func scanFileSecrets(full, rel string) (details []string, unscannable string, err error) {
	info, err := os.Lstat(full)
	if err != nil {
		return nil, "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, fmt.Sprintf("%s: not a regular file", rel), nil
	}
	f, err := os.Open(full)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	const maxScanBytes = 32 << 20
	const overlap = 1024
	buf := make([]byte, 32<<10)
	var tail []byte
	tailLines := 0
	total := 0
	binary := false
	for {
		n, rerr := f.Read(buf)
		if n > 0 {
			total += n
			if total > maxScanBytes {
				return details, fmt.Sprintf("%s: exceeds secret scan budget", rel), nil
			}
			chunk := buf[:n]
			if bytes.IndexByte(chunk, 0) >= 0 {
				binary = true
			}
			data := make([]byte, 0, len(tail)+len(chunk))
			data = append(data, tail...)
			data = append(data, chunk...)
			for _, pattern := range secretPatterns {
				for _, loc := range pattern.re.FindAllIndex(data, -1) {
					line := tailLines + bytes.Count(data[:loc[0]], []byte{'\n'}) + 1
					details = append(details, fmt.Sprintf("%s:%d: %s", rel, line, pattern.name))
				}
			}
			keep := overlap
			if len(data) < keep {
				keep = len(data)
			}
			tailLines += bytes.Count(data[:len(data)-keep], []byte{'\n'})
			tail = append([]byte{}, data[len(data)-keep:]...)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return details, "", rerr
		}
	}
	if binary {
		return details, fmt.Sprintf("%s: binary content cannot be certified secret-free by pattern scan", rel), nil
	}
	return details, "", nil
}

// ---------- artifacts ----------

type artifactsChecker struct{}

func (artifactsChecker) Type() string { return "artifacts" }
func (artifactsChecker) Description() string {
	return "verify that an artifact kind exists for the run and contains required sections"
}

func (artifactsChecker) Check(_ context.Context, in Input, params map[string]any) Result {
	kind := paramString(params, "kind", "")
	if kind == "" {
		return Result{Status: Blocked, Summary: "artifacts checker requires a kind"}
	}
	if in.RunID == "" {
		return Result{Status: Blocked, Summary: "artifacts checker requires a run binding"}
	}
	if in.Store == nil || in.Project == nil {
		return Result{Status: Blocked, Summary: "artifact check requires a database"}
	}
	artifacts, err := in.Store.ListArtifacts(in.Project.ID)
	if err != nil {
		return Result{Status: Errored, Summary: "cannot list artifacts", Error: err.Error()}
	}
	var latest *storage.Artifact
	for i := range artifacts {
		if artifacts[i].Kind == kind && artifacts[i].RunID == in.RunID {
			latest = &artifacts[i]
		}
	}
	if latest == nil {
		return Result{Status: Failed, Summary: fmt.Sprintf("no artifact %q produced by this run", kind)}
	}
	full, err := resolveWithin(in.Project.RootPath, latest.Path)
	if err != nil {
		return Result{Status: Failed, Summary: fmt.Sprintf("artifact %q has an unsafe path", kind), Error: err.Error()}
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return Result{Status: Failed, Summary: fmt.Sprintf("artifact %q is unreadable", kind), Error: err.Error()}
	}
	var missing []string
	for _, want := range paramStrings(params, "contains") {
		if !strings.Contains(string(data), want) {
			missing = append(missing, want)
		}
	}
	if len(missing) > 0 {
		return Result{Status: Failed, Summary: fmt.Sprintf("artifact %q is missing required content", kind), Details: missing}
	}
	return Result{Status: Passed, Summary: fmt.Sprintf("artifact %q present (%d bytes)", kind, len(data))}
}

// ---------- files ----------

type filesChecker struct{}

func (filesChecker) Type() string { return "files" }
func (filesChecker) Description() string {
	return "verify that paths exist or are absent in the project or workspace"
}

func (filesChecker) Check(_ context.Context, in Input, params map[string]any) Result {
	if len(paramStrings(params, "exist")) == 0 && len(paramStrings(params, "absent")) == 0 {
		return Result{Status: Blocked, Summary: "files checker requires exist or absent expectations"}
	}
	base := baseDir(in)
	if base == "" {
		return Result{Status: Blocked, Summary: "no project or workspace directory"}
	}
	var details []string
	for _, rel := range paramStrings(params, "exist") {
		full, err := resolveWithin(base, rel)
		if err != nil {
			details = append(details, err.Error())
			continue
		}
		info, err := os.Stat(full)
		if err != nil || info.IsDir() {
			details = append(details, fmt.Sprintf("missing: %s", rel))
		}
	}
	for _, rel := range paramStrings(params, "absent") {
		full, err := resolveWithin(base, rel)
		if err != nil {
			details = append(details, err.Error())
			continue
		}
		if _, err := os.Stat(full); err == nil {
			details = append(details, fmt.Sprintf("must not exist: %s", rel))
		}
	}
	if len(details) > 0 {
		return Result{Status: Failed, Summary: "file expectations are not met", Details: details}
	}
	return Result{Status: Passed, Summary: "file expectations are met"}
}

// ---------- git ----------

type gitChecker struct{}

func (gitChecker) Type() string { return "git" }
func (gitChecker) Description() string {
	return "verify the workspace git status (clean by default)"
}

func (gitChecker) Check(ctx context.Context, in Input, params map[string]any) Result {
	base := baseDir(in)
	if base == "" {
		return Result{Status: Blocked, Summary: "no project or workspace directory"}
	}
	if _, err := os.Stat(filepath.Join(base, ".git")); err != nil {
		return Result{Status: NotApplicable, Summary: "not a git working tree"}
	}
	if !paramBool(params, "clean", true) {
		return Result{Status: NotApplicable, Summary: "git status not required to be clean"}
	}
	out, err := gitStatus(ctx, base)
	if err != nil {
		return Result{Status: Blocked, Summary: "git is not available", Error: err.Error()}
	}
	if strings.TrimSpace(out) != "" {
		return Result{Status: Failed, Summary: "git working tree is dirty", Details: detailLines(out, 20)}
	}
	return Result{Status: Passed, Summary: "git working tree is clean"}
}

func gitStatus(ctx context.Context, dir string) (string, error) {
	path, err := exec.LookPath("git")
	if err != nil {
		return "", err
	}
	capOut := process.NewCapWriter(64 << 10)
	_, err = process.Run(ctx, process.Spec{
		Name:    "git status",
		Path:    path,
		Args:    []string{"-C", dir, "status", "--porcelain"},
		Dir:     dir,
		Env:     minimalEnv(nil),
		Timeout: 30 * time.Second,
		Stdout:  capOut,
		Stderr:  capOut,
	})
	if err != nil && !errors.Is(err, process.ErrTimeout) && !errors.Is(err, process.ErrCancelled) {
		return "", err
	}
	return capOut.String(), nil
}

func detailLines(text string, limit int) []string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) > limit {
		lines = append(lines[:limit], fmt.Sprintf("... (%d more lines)", len(lines)-limit))
	}
	return lines
}

// ---------- command ----------

type commandChecker struct{}

func (commandChecker) Type() string { return "command" }
func (commandChecker) Description() string {
	return "run one named, configured command with a separate argv"
}

func (commandChecker) Check(ctx context.Context, in Input, params map[string]any) Result {
	name := paramString(params, "name", "")
	if name == "" {
		return Result{Status: Blocked, Summary: "command checker requires a named command"}
	}
	if in.Cfg == nil {
		return Result{Status: Blocked, Summary: "command checker requires a configuration"}
	}
	if strings.HasPrefix(name, "go-") && !declaredCommand(in.Cfg, name) {
		if _, err := os.Stat(filepath.Join(baseDir(in), "go.mod")); err != nil {
			return Result{Status: NotApplicable, Summary: fmt.Sprintf("command %q does not apply: no go.mod", name)}
		}
	}
	cmd, ok := in.Cfg.VerificationCommand(in.ProjectRoot, name)
	if !ok {
		if in.Cfg.ProjectCommandBlocked(name) {
			return Result{Status: Blocked, Summary: fmt.Sprintf("command %q comes from the project configuration and is not authorized: set verification.trust_project_commands: true in the global user configuration to allow it", name)}
		}
		return Result{Status: Blocked, Summary: fmt.Sprintf("command %q is not declared in verification.commands", name)}
	}
	dir := in.ProjectRoot
	switch cmd.WorkingDirectory {
	case "project":
		dir = in.ProjectRoot
	case "workspace":
		if in.WorkspacePath == "" {
			return Result{Status: Blocked, Summary: fmt.Sprintf("command %q requires a workspace, none was captured", name)}
		}
		dir = in.WorkspacePath
	default:
		if in.WorkspacePath != "" {
			dir = in.WorkspacePath
		}
	}
	env, err := minimalEnvChecked(cmd.Env)
	if err != nil {
		return Result{Status: Blocked, Summary: fmt.Sprintf("command %q has an unresolved environment variable", name), Error: err.Error()}
	}
	timeout := time.Duration(cmd.Timeout) * time.Second
	if timeout <= 0 {
		timeout = time.Duration(in.Cfg.Verification.Timeout) * time.Second
	}
	if timeout <= 0 {
		timeout = 300 * time.Second
	}
	if timeout > 30*time.Minute {
		timeout = 30 * time.Minute
	}
	stdout := process.NewCapWriter(256 << 10)
	stderr := process.NewCapWriter(256 << 10)
	label := strings.Join(append([]string{cmd.Executable}, cmd.Arguments...), " ")
	res, runErr := process.Run(ctx, process.Spec{
		Name:    "verify " + name,
		Path:    cmd.Executable,
		Args:    cmd.Arguments,
		Dir:     dir,
		Env:     env,
		Timeout: timeout,
		Stdout:  stdout,
		Stderr:  stderr,
	})
	result := Result{
		Command: label,
		Output:  stdout.String() + stderr.String(),
	}
	if stdout.Truncated() || stderr.Truncated() {
		result.Truncated = true
	}
	if res != nil {
		result.ExitCode = res.ExitCode
		result.Duration = res.Duration
	}
	switch {
	case runErr != nil && errors.Is(runErr, process.ErrTimeout):
		result.Status = Failed
		result.Summary = fmt.Sprintf("command %q timed out after %s", name, timeout)
		result.Error = runErr.Error()
	case runErr != nil && errors.Is(runErr, process.ErrCancelled):
		result.Status = Blocked
		result.Summary = fmt.Sprintf("command %q was cancelled", name)
		result.Error = runErr.Error()
	case runErr != nil:
		result.Status = Blocked
		result.Summary = fmt.Sprintf("command %q could not start; the tool may be absent", name)
		result.Error = runErr.Error()
	case res != nil && res.ExitCode != 0:
		result.Status = Failed
		result.Summary = fmt.Sprintf("command %q exited with code %d", name, res.ExitCode)
	case res != nil && (res.TimedOut || res.Cancelled):
		result.Status = Failed
		result.Summary = fmt.Sprintf("command %q did not complete", name)
	default:
		result.Status = Passed
		result.Summary = fmt.Sprintf("command %q passed", name)
	}
	for _, envName := range cmd.Env {
		if value := os.Getenv(envName); len(value) >= 4 {
			result.Output = strings.ReplaceAll(result.Output, value, "***")
			result.Error = strings.ReplaceAll(result.Error, value, "***")
		}
	}
	return result
}

// ---------- dependencies ----------

type manifestLock struct {
	manifest string
	locks    []string
}

var manifestLocks = []manifestLock{
	{"package.json", []string{"bun.lock", "bun.lockb", "package-lock.json", "yarn.lock", "pnpm-lock.yaml"}},
	{"Cargo.toml", []string{"Cargo.lock"}},
	{"go.mod", []string{"go.sum"}},
	{"go.work", []string{"go.work.sum"}},
}

// unsupportedManifests are recognized dependency declarations for
// which this checker has no lockfile-consistency rule. Their presence
// is blocked, never mistaken for "no dependencies".
var unsupportedManifests = map[string]bool{
	"requirements.txt": true, "Pipfile": true, "pyproject.toml": true,
	"pom.xml": true, "build.gradle": true, "build.gradle.kts": true,
	"Gemfile": true, "composer.json": true, "packages.config": true,
}

type dependenciesChecker struct{}

func (dependenciesChecker) Type() string { return "dependencies" }
func (dependenciesChecker) Description() string {
	return "verify a dependency lockfile accompanies each declared manifest"
}

func (dependenciesChecker) Check(_ context.Context, in Input, _ map[string]any) Result {
	base := baseDir(in)
	if base == "" {
		return Result{Status: Blocked, Summary: "no project or workspace directory"}
	}
	type foundManifest struct {
		dir      string
		manifest string
		pair     *manifestLock
	}
	var recognized []foundManifest
	var unsupported []string
	count := 0
	walkErr := filepath.WalkDir(base, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", ".obelix", "node_modules", "vendor":
				if path != base {
					return filepath.SkipDir
				}
			}
			return nil
		}
		count++
		if count > 20000 {
			return fmt.Errorf("dependency scan budget exceeded")
		}
		name := entry.Name()
		dir := filepath.Dir(path)
		rel, _ := filepath.Rel(base, path)
		for i := range manifestLocks {
			if manifestLocks[i].manifest == name {
				pair := manifestLocks[i]
				recognized = append(recognized, foundManifest{dir: dir, manifest: filepath.ToSlash(rel), pair: &pair})
				return nil
			}
		}
		if unsupportedManifests[name] {
			unsupported = append(unsupported, filepath.ToSlash(rel))
		}
		return nil
	})
	if walkErr != nil {
		return Result{Status: Blocked, Summary: "cannot scan dependency manifests", Error: walkErr.Error()}
	}
	if len(unsupported) > 0 {
		sort.Strings(unsupported)
		return Result{Status: Blocked, Summary: "unsupported dependency manifest format(s) present", Details: unsupported}
	}
	if len(recognized) == 0 {
		return Result{Status: NotApplicable, Summary: "no dependency manifest found"}
	}
	var details []string
	for _, found := range recognized {
		var present string
		empty := ""
		for _, lock := range found.pair.locks {
			info, err := os.Stat(filepath.Join(found.dir, lock))
			if err != nil || info.IsDir() {
				continue
			}
			present = lock
			if info.Size() == 0 {
				empty = lock
			}
			break
		}
		if present == "" {
			details = append(details, fmt.Sprintf("%s has no lockfile (%s)", found.manifest, strings.Join(found.pair.locks, ", ")))
			continue
		}
		if empty != "" && !emptyGoSumOK(found.dir, found.pair.manifest) {
			details = append(details, fmt.Sprintf("%s lockfile %s is empty", found.manifest, empty))
		}
	}
	if len(details) > 0 {
		return Result{Status: Failed, Summary: "dependency manifests without a valid lockfile", Details: details}
	}
	return Result{Status: Passed, Summary: fmt.Sprintf("%d dependency manifest(s) have a lockfile (presence only; no vulnerability scan)", len(recognized))}
}

// emptyGoSumOK reports whether an empty go.sum is legitimate: go.mod
// declares no external requirements.
func emptyGoSumOK(dir, manifest string) bool {
	if filepath.Base(manifest) != "go.mod" {
		return false
	}
	data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return false
	}
	return !strings.Contains(string(data), "require")
}

// ---------- delivery ----------

type deliveryChecker struct{}

func (deliveryChecker) Type() string { return "delivery" }
func (deliveryChecker) Description() string {
	return "verify the change set is deliverable and has no blocking finding"
}

func (deliveryChecker) Check(_ context.Context, in Input, _ map[string]any) Result {
	if in.ChangeSet == nil {
		// A non-development step has no change set; what makes it
		// deliverable is the release manifest the engine generated for
		// this run. Its absence is a failure, never a silent pass.
		if in.Store != nil && in.Project != nil && in.RunID != "" {
			artifacts, err := in.Store.ListRunArtifacts(in.RunID)
			if err != nil {
				return Result{Status: Errored, Summary: "cannot list run artifacts", Error: err.Error()}
			}
			for i := range artifacts {
				if artifacts[i].Kind == "release-manifest" {
					return Result{Status: Passed, Summary: "release manifest present for this run"}
				}
			}
		}
		return Result{Status: Failed, Summary: "no release manifest produced for this run"}
	}
	added, modified, deleted, renamed := in.ChangeSet.Counts()
	var blocking []string
	for _, finding := range in.ChangeSet.Findings {
		if finding.IsBlocking() {
			blocking = append(blocking, finding.Message)
		}
	}
	if len(blocking) > 0 {
		return Result{Status: Failed, Summary: "change set has blocking findings", Details: blocking}
	}
	return Result{Status: Passed, Summary: fmt.Sprintf("change set is deliverable: +%d ~%d -%d >%d", added, modified, deleted, renamed)}
}

// ---------- prior checks ----------

type priorChecksChecker struct{}

func (priorChecksChecker) Type() string { return "prior_checks" }
func (priorChecksChecker) Description() string {
	return "verify that named earlier steps passed their required checks"
}

func (priorChecksChecker) Check(_ context.Context, in Input, params map[string]any) Result {
	steps := paramStrings(params, "steps")
	if len(steps) == 0 {
		return Result{Status: Blocked, Summary: "no earlier step named"}
	}
	if in.Store == nil || in.RunID == "" {
		return Result{Status: Blocked, Summary: "prior checks require a persisted run"}
	}
	if in.ChangeSetID == "" {
		return Result{Status: Blocked, Summary: "prior checks require a change-set binding"}
	}
	runs, err := in.Store.ListRunVerifications(in.RunID)
	if err != nil {
		return Result{Status: Errored, Summary: "cannot list earlier verifications", Error: err.Error()}
	}
	// Only the latest post-agent campaign of each step counts, and only
	// when it is bound to the very change set being verified now. A
	// later failure therefore supersedes an earlier pass.
	latest := map[string]*storage.VerificationRun{}
	for i := range runs {
		if runs[i].Phase == storage.VerificationPhasePostAgent {
			v := runs[i]
			latest[v.Step] = &v
		}
	}
	var missing []string
	for _, step := range steps {
		v, ok := latest[step]
		if !ok || v.Status != storage.VerificationPassed || v.ChangeSetID != in.ChangeSetID ||
			(in.ChangeSetHash != "" && v.ChangeSetHash != in.ChangeSetHash) {
			missing = append(missing, step)
		}
	}
	if len(missing) > 0 {
		return Result{Status: Failed, Summary: "earlier steps have no passing verification bound to this change set", Details: missing}
	}
	return Result{Status: Passed, Summary: fmt.Sprintf("%d earlier step(s) verified", len(steps))}
}

// ---------- environment ----------

// minimalEnv builds a filtered child environment: a small inherited base
// plus the explicitly declared variables. Secret values are never inherited
// implicitly.
func minimalEnv(names []string) []string {
	env, err := minimalEnvChecked(names)
	if err != nil {
		return []string{"PATH=" + os.Getenv("PATH")}
	}
	return env
}

func minimalEnvChecked(names []string) ([]string, error) {
	var env []string
	for _, key := range []string{"PATH", "HOME", "TMPDIR", "LANG", "LC_ALL"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	for _, name := range names {
		value, ok := os.LookupEnv(name)
		if !ok {
			return nil, fmt.Errorf("declared environment variable %s is not set", name)
		}
		env = append(env, name+"="+value)
	}
	return env, nil
}
