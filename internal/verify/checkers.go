package verify

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
		return Result{Status: Skipped, Summary: "no isolated workspace captured for this step"}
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
	if in.ChangeSet == nil && len(in.Files) == 0 {
		return Result{Status: Skipped, Summary: "no changed files to scan"}
	}
	base := baseDir(in)
	if base == "" {
		return Result{Status: Blocked, Summary: "no project or workspace directory"}
	}
	var details []string
	scanned := 0
	for _, file := range in.Files {
		switch file.Status {
		case storage.ChangeDeleted:
			continue
		}
		if file.Binary || file.Size > 1<<20 {
			continue
		}
		full, err := resolveWithin(base, file.Path)
		if err != nil {
			details = append(details, err.Error())
			continue
		}
		data, err := os.ReadFile(full)
		if err != nil {
			details = append(details, fmt.Sprintf("%s: unreadable: %v", file.Path, err))
			continue
		}
		scanned++
		for lineNo, line := range strings.Split(string(data), "\n") {
			for _, pattern := range secretPatterns {
				if pattern.re.MatchString(line) {
					// The matched value is never included: only its
					// location and the pattern name.
					details = append(details, fmt.Sprintf("%s:%d: %s", file.Path, lineNo+1, pattern.name))
				}
			}
		}
	}
	if len(details) > 0 {
		return Result{Status: Failed, Summary: fmt.Sprintf("%d possible secret(s) in changed files", len(details)), Details: details}
	}
	return Result{Status: Passed, Summary: fmt.Sprintf("no secret pattern found in %d changed text file(s)", scanned)}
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
	if in.Store == nil || in.Project == nil {
		return Result{Status: Blocked, Summary: "artifact check requires a database"}
	}
	artifacts, err := in.Store.ListArtifacts(in.Project.ID)
	if err != nil {
		return Result{Status: Errored, Summary: "cannot list artifacts", Error: err.Error()}
	}
	var latest *storage.Artifact
	for i := range artifacts {
		if artifacts[i].Kind == kind && (in.RunID == "" || artifacts[i].RunID == in.RunID) {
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
		return Result{Status: Skipped, Summary: "not a git working tree"}
	}
	if !paramBool(params, "clean", true) {
		return Result{Status: Passed, Summary: "git status not required to be clean"}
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
	if strings.HasPrefix(name, "go-") {
		if _, err := os.Stat(filepath.Join(in.ProjectRoot, "go.mod")); err != nil {
			return Result{Status: Skipped, Summary: fmt.Sprintf("command %q does not apply: no go.mod", name)}
		}
	}
	cmd, ok := in.Cfg.VerificationCommand(in.ProjectRoot, name)
	if !ok {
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
	return result
}

// ---------- dependencies ----------

var manifestLocks = []struct {
	manifest string
	locks    []string
}{
	{"package.json", []string{"bun.lock", "bun.lockb", "package-lock.json", "yarn.lock", "pnpm-lock.yaml"}},
	{"Cargo.toml", []string{"Cargo.lock"}},
	{"go.mod", []string{"go.sum"}},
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
	var details []string
	checked := 0
	for _, pair := range manifestLocks {
		if _, err := os.Stat(filepath.Join(base, pair.manifest)); err != nil {
			continue
		}
		checked++
		found := false
		for _, lock := range pair.locks {
			if _, err := os.Stat(filepath.Join(base, lock)); err == nil {
				found = true
				break
			}
		}
		if !found {
			details = append(details, fmt.Sprintf("%s has no lockfile (%s)", pair.manifest, strings.Join(pair.locks, ", ")))
		}
	}
	if len(details) > 0 {
		return Result{Status: Failed, Summary: "dependency manifests without a lockfile", Details: details}
	}
	if checked == 0 {
		// No dependency manifest means there is no declared dependency to
		// verify: the check is vacuously satisfied, not an unknown. A
		// project that later adds a manifest is checked normally.
		return Result{Status: Passed, Summary: "no recognized dependency manifest to check"}
	}
	return Result{Status: Passed, Summary: fmt.Sprintf("%d dependency manifest(s) have a lockfile", checked)}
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
		if finding.Severity == workspace.SeverityBlocking {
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
		return Result{Status: Skipped, Summary: "no earlier step named"}
	}
	if in.Store == nil || in.RunID == "" {
		return Result{Status: Blocked, Summary: "prior checks require a persisted run"}
	}
	runs, err := in.Store.ListRunVerifications(in.RunID)
	if err != nil {
		return Result{Status: Errored, Summary: "cannot list earlier verifications", Error: err.Error()}
	}
	passed := map[string]bool{}
	for _, run := range runs {
		if run.Status == storage.VerificationPassed {
			passed[run.Step] = true
		}
	}
	var missing []string
	for _, step := range steps {
		if !passed[step] {
			missing = append(missing, step)
		}
	}
	if len(missing) > 0 {
		return Result{Status: Failed, Summary: "earlier steps have no passing verification", Details: missing}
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
