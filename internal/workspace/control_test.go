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
)

// TestControlPolicyProtectsObelixConfig is SUBQ-08 for a copy workspace:
// creating or editing `.obelix/config.yaml` is an integrity failure, while a
// normal file change is still captured.
func TestControlPolicyProtectsObelixConfig(t *testing.T) {
	proj := projectAt(t)
	write(t, filepath.Join(proj.RootPath, "a.txt"), "hello\n")
	m := New(filepath.Join(t.TempDir(), "worktrees"), core.SystemClock())
	ws, err := m.Prepare(context.Background(), proj, "run_1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ws.Path, ".obelix"), 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(ws.Path, ".obelix", "config.yaml")
	if err := os.WriteFile(configPath, []byte("verification:\n  trust_project_commands: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Capture(ws); !errors.Is(err, ErrControlPathChanged) {
		t.Fatalf("created .obelix/config.yaml must fail capture, got %v", err)
	}

	ws2, err := m.Prepare(context.Background(), proj, "run_1", 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws2.Path, "a.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Capture(ws2); err != nil {
		t.Fatalf("a normal file change must still be captured: %v", err)
	}
}

// TestControlPolicyProtectsGitControlFiles is SUBQ-08 for a linked
// worktree: the `.git` pointer and the Git HEAD it names cannot be rewritten
// without failing the attempt.
func TestControlPolicyProtectsGitControlFiles(t *testing.T) {
	proj := gitProject(t)
	if err := os.MkdirAll(filepath.Join(proj.RootPath, ".obelix"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(proj.RootPath, ".obelix", "config.yaml"), "agent:\n  provider: generic\n")
	gitRun(t, proj.RootPath, "add", ".")
	gitRun(t, proj.RootPath, "commit", "-q", "-m", "project config")
	m := New(filepath.Join(t.TempDir(), "worktrees"), core.SystemClock())

	ws, err := m.Prepare(context.Background(), proj, "run_git", 1)
	if err != nil {
		t.Fatal(err)
	}
	if ws.Mode != ModeGitWorktree {
		t.Fatalf("mode = %q, want %q", ws.Mode, ModeGitWorktree)
	}
	if err := os.WriteFile(filepath.Join(ws.Path, ".obelix", "config.yaml"), []byte("agent:\n  provider: generic\n  executable: /bin/echo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Capture(ws); !errors.Is(err, ErrControlPathChanged) {
		t.Fatalf("modified project config must fail capture, got %v", err)
	}

	ws2, err := m.Prepare(context.Background(), proj, "run_git", 2)
	if err != nil {
		t.Fatal(err)
	}
	gitFile := filepath.Join(ws2.Path, ".git")
	data, err := os.ReadFile(gitFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gitFile, append(data, []byte("\n# rewritten\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Capture(ws2); !errors.Is(err, ErrControlPathChanged) {
		t.Fatalf("rewritten .git pointer must fail capture, got %v", err)
	}

	ws3, err := m.Prepare(context.Background(), proj, "run_git", 3)
	if err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(filepath.Join(ws3.Path, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	gitDir := parseGitDir(string(data), ws3.Path)
	if gitDir == "" {
		t.Fatalf("worktree .git does not name a gitdir: %q", data)
	}
	head := filepath.Join(gitDir, "HEAD")
	if err := os.WriteFile(head, []byte("ref: refs/heads/rewritten\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Capture(ws3); !errors.Is(err, ErrControlPathChanged) {
		t.Fatalf("rewritten Git HEAD must fail capture, got %v", err)
	}
}

// TestControlPolicyProtectsGitHooks proves Git hooks are part of the
// integrity policy: they are executable code the user's Git will run, and a
// permission-only change is detected as well.
func TestControlPolicyProtectsGitHooks(t *testing.T) {
	proj := gitProject(t)
	m := New(filepath.Join(t.TempDir(), "worktrees"), core.SystemClock())
	ws, err := m.Prepare(context.Background(), proj, "run_hooks", 1)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(ws.Path, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	gitDir := parseGitDir(string(data), ws.Path)
	if gitDir == "" {
		t.Fatalf("worktree .git does not name a gitdir: %q", data)
	}
	common, err := readCommonDir(gitDir)
	if err != nil {
		t.Fatal(err)
	}
	if common == "" {
		common = gitDir
	}
	hooks := filepath.Join(common, "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(hooks, "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Capture(ws); !errors.Is(err, ErrControlPathChanged) {
		t.Fatalf("installed Git hook must fail capture, got %v", err)
	}

	ws2, err := m.Prepare(context.Background(), proj, "run_hooks", 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(hook, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Capture(ws2); !errors.Is(err, ErrControlPathChanged) {
		t.Fatalf("hook permission change must fail capture, got %v", err)
	}
}

// gitOutputUnderControlEnv runs Git with the same sanitized environment as
// the production resolver, so the comparison tests the path logic and not an
// ambient GIT_DIR/GIT_CONFIG_* override.
func gitOutputUnderControlEnv(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = gitControlEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// gitEffectiveHooksPath is the oracle: the path Git itself reports under the
// same sanitized environment ΦBelix uses.
func gitEffectiveHooksPath(t *testing.T, dir string) string {
	t.Helper()
	value := gitOutputUnderControlEnv(t, dir, "rev-parse", "--git-path", "hooks")
	if value == "" {
		t.Fatal("git rev-parse --git-path hooks returned an empty path")
	}
	if !filepath.IsAbs(value) {
		value = filepath.Join(dir, value)
	}
	return filepath.Clean(value)
}

// TestEffectiveGitHooksPathMatchesGit covers the A5-01 resolution matrix:
// default, local, global, include, includeIf, ~ expansion, spaces and
// linked worktrees. Every case compares ΦBelix with real Git rather than a
// mock or a second parser.
func TestEffectiveGitHooksPathMatchesGit(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		proj := gitProject(t)
		assertHooksPathMatchesGit(t, proj.RootPath)
	})

	t.Run("local relative", func(t *testing.T) {
		proj := gitProject(t)
		gitRun(t, proj.RootPath, "config", "core.hooksPath", ".githooks")
		assertHooksPathMatchesGit(t, proj.RootPath)
	})

	t.Run("local absolute", func(t *testing.T) {
		proj := gitProject(t)
		hooks := filepath.Join(t.TempDir(), "hooks dir")
		gitRun(t, proj.RootPath, "config", "core.hooksPath", hooks)
		assertHooksPathMatchesGit(t, proj.RootPath)
		if got, err := effectiveGitHooksPath(proj.RootPath); err != nil || got != filepath.Clean(hooks) {
			t.Fatalf("effectiveGitHooksPath = %q, %v; want %q", got, err, hooks)
		}
	})

	t.Run("global", func(t *testing.T) {
		proj := gitProject(t)
		home := os.Getenv("HOME")
		hooks := filepath.Join(home, "global-hooks")
		write(t, filepath.Join(home, ".gitconfig"), "[core]\n\thooksPath = "+hooks+"\n")
		assertHooksPathMatchesGit(t, proj.RootPath)
		if got, err := effectiveGitHooksPath(proj.RootPath); err != nil || got != filepath.Clean(hooks) {
			t.Fatalf("global hooksPath = %q, %v; want %q", got, err, hooks)
		}
	})

	t.Run("include", func(t *testing.T) {
		proj := gitProject(t)
		home := os.Getenv("HOME")
		included := filepath.Join(home, "included.config")
		hooks := filepath.Join(home, "included-hooks")
		write(t, included, "[core]\n\thooksPath = "+hooks+"\n")
		write(t, filepath.Join(home, ".gitconfig"), "[include]\n\tpath = "+included+"\n")
		assertHooksPathMatchesGit(t, proj.RootPath)
		if got, err := effectiveGitHooksPath(proj.RootPath); err != nil || got != filepath.Clean(hooks) {
			t.Fatalf("included hooksPath = %q, %v; want %q", got, err, hooks)
		}
	})

	t.Run("includeIf", func(t *testing.T) {
		proj := gitProject(t)
		home := os.Getenv("HOME")
		included := filepath.Join(home, "conditional.config")
		hooks := filepath.Join(home, "conditional-hooks")
		write(t, included, "[core]\n\thooksPath = "+hooks+"\n")
		pattern := "gitdir:" + filepath.ToSlash(proj.RootPath) + "/"
		write(t, filepath.Join(home, ".gitconfig"), "[includeIf \""+pattern+"\"]\n\tpath = "+included+"\n")
		assertHooksPathMatchesGit(t, proj.RootPath)
		if got, err := effectiveGitHooksPath(proj.RootPath); err != nil || got != filepath.Clean(hooks) {
			t.Fatalf("includeIf hooksPath = %q, %v; want %q", got, err, hooks)
		}
	})

	t.Run("tilde", func(t *testing.T) {
		proj := gitProject(t)
		gitRun(t, proj.RootPath, "config", "core.hooksPath", "~/tilde-hooks")
		assertHooksPathMatchesGit(t, proj.RootPath)
		want := filepath.Join(os.Getenv("HOME"), "tilde-hooks")
		if got, err := effectiveGitHooksPath(proj.RootPath); err != nil || got != filepath.Clean(want) {
			t.Fatalf("tilde hooksPath = %q, %v; want %q", got, err, want)
		}
	})

	t.Run("linked worktree", func(t *testing.T) {
		proj := gitProject(t)
		wt := filepath.Join(t.TempDir(), "linked")
		gitRun(t, proj.RootPath, "worktree", "add", "-q", "--detach", wt, "HEAD")
		gitRun(t, wt, "config", "core.hooksPath", ".worktree-hooks")
		assertHooksPathMatchesGit(t, wt)
	})

	t.Run("common beats gitdir", func(t *testing.T) {
		proj := gitProject(t)
		wt := filepath.Join(t.TempDir(), "linked-precedence")
		gitRun(t, proj.RootPath, "worktree", "add", "-q", "--detach", wt, "HEAD")
		commonHooks := filepath.Join(t.TempDir(), "common-hooks")
		gitDirHooks := filepath.Join(t.TempDir(), "gitdir-hooks")
		gitRun(t, proj.RootPath, "config", "core.hooksPath", commonHooks)
		data, err := os.ReadFile(filepath.Join(wt, ".git"))
		if err != nil {
			t.Fatal(err)
		}
		gitDir := parseGitDir(string(data), wt)
		if gitDir == "" {
			t.Fatalf("worktree .git does not name a gitdir: %q", data)
		}
		write(t, filepath.Join(gitDir, "config"), "[core]\n\thooksPath = "+gitDirHooks+"\n")
		if want := gitEffectiveHooksPath(t, wt); want != filepath.Clean(commonHooks) {
			t.Fatalf("Git oracle = %q, want the common config value %q", want, commonHooks)
		}
		got, err := effectiveGitHooksPath(wt)
		if err != nil {
			t.Fatal(err)
		}
		if got != gitEffectiveHooksPath(t, wt) {
			t.Fatalf("ΦBelix = %q, Git = %q", got, gitEffectiveHooksPath(t, wt))
		}
		if got == filepath.Clean(gitDirHooks) {
			t.Fatalf("ΦBelix used the lower-precedence gitdir config: %q", got)
		}
	})

	t.Run("not a repository", func(t *testing.T) {
		dir := t.TempDir()
		if _, err := effectiveGitHooksPath(dir); err == nil {
			t.Fatal("a non-repository must fail closed, not return a guessed path")
		}
	})
}

func assertHooksPathMatchesGit(t *testing.T, dir string) {
	t.Helper()
	got, err := effectiveGitHooksPath(dir)
	if err != nil {
		t.Fatalf("effectiveGitHooksPath(%s): %v", dir, err)
	}
	if want := gitEffectiveHooksPath(t, dir); got != want {
		t.Fatalf("effectiveGitHooksPath(%s) = %q, Git says %q", dir, got, want)
	}
}

// TestEffectiveGitHooksPathIgnoresAmbientOverrides is the hostile-environment
// case: variables that select another repository or inject configuration
// must not change the path ΦBelix fingerprints. A raw Git invocation with
// the same variables is shown to disagree, proving the sanitizer is active.
func TestEffectiveGitHooksPathIgnoresAmbientOverrides(t *testing.T) {
	proj := gitProject(t)
	home := os.Getenv("HOME")
	base := filepath.Join(home, "configured-hooks")
	override := filepath.Join(home, "override-hooks")
	gitRun(t, proj.RootPath, "config", "core.hooksPath", base)

	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.hooksPath")
	t.Setenv("GIT_CONFIG_VALUE_0", override)

	got, err := effectiveGitHooksPath(proj.RootPath)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Clean(base)
	if got != want {
		t.Fatalf("ΦBelix honored an ambient GIT_CONFIG_COUNT override: got %q, want %q", got, want)
	}

	cmd := exec.Command("git", "-C", proj.RootPath, "rev-parse", "--git-path", "hooks")
	cmd.Env = os.Environ()
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("raw git with ambient override: %v", err)
	}
	rawPath := strings.TrimSpace(string(raw))
	if !filepath.IsAbs(rawPath) {
		rawPath = filepath.Join(proj.RootPath, rawPath)
	}
	if filepath.Clean(rawPath) != filepath.Clean(override) {
		t.Fatalf("sanity check failed: raw Git did not honor the override (got %q)", rawPath)
	}

	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), "elsewhere"))
	got, err = effectiveGitHooksPath(proj.RootPath)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("ΦBelix honored an ambient GIT_DIR: got %q, want %q", got, want)
	}

	// GIT_CONFIG_GLOBAL and GIT_CONFIG_SYSTEM name config files directly.
	// They are stripped too: only the configuration Git discovers for this
	// repository may select the fingerprinted hooks directory.
	injected := filepath.Join(home, "injected.config")
	write(t, injected, "[core]\n\thooksPath = "+filepath.Join(home, "injected-hooks")+"\n")
	t.Setenv("GIT_CONFIG_GLOBAL", injected)
	t.Setenv("GIT_CONFIG_SYSTEM", injected)
	t.Setenv("GIT_CONFIG", injected)
	got, err = effectiveGitHooksPath(proj.RootPath)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("ΦBelix honored an ambient GIT_CONFIG_GLOBAL/SYSTEM/GIT_CONFIG: got %q, want %q", got, want)
	}
}

// TestControlPolicyTracksSymlinkedHooksDirectory covers a core.hooksPath that
// is a symlink: the link itself, its entries and its retargeting are all
// control state.
func TestControlPolicyTracksSymlinkedHooksDirectory(t *testing.T) {
	proj := gitProject(t)
	first := filepath.Join(t.TempDir(), "hooks-a")
	second := filepath.Join(t.TempDir(), "hooks-b")
	for _, dir := range []string{first, second} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(dir, "pre-commit"), "#!/bin/sh\nexit 0\n")
		if err := os.Chmod(filepath.Join(dir, "pre-commit"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(t.TempDir(), "hooks")
	if err := os.Symlink(first, link); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
	gitRun(t, proj.RootPath, "config", "core.hooksPath", link)

	m := New(filepath.Join(t.TempDir(), "worktrees"), core.SystemClock())
	ws, err := m.Prepare(context.Background(), proj, "run_symlink_hooks_dir", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(second, link); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Capture(ws); !errors.Is(err, ErrControlPathChanged) {
		t.Fatalf("retargeting a symlinked hooks directory must fail capture, got %v", err)
	}

	ws2, err := m.Prepare(context.Background(), proj, "run_symlink_hooks_dir", 2)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(second, "pre-push"), "#!/bin/sh\nexit 0\n")
	if err := os.Chmod(filepath.Join(second, "pre-push"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Capture(ws2); !errors.Is(err, ErrControlPathChanged) {
		t.Fatalf("adding a hook through a symlinked directory must fail capture, got %v", err)
	}
}

// TestControlPolicyDetectsGlobalHooksPathChange proves the fingerprint is
// taken on the directory Git actually uses when core.hooksPath comes from the
// user's global configuration, not on the repository's own hooks directory.
func TestControlPolicyDetectsGlobalHooksPathChange(t *testing.T) {
	proj := gitProject(t)
	home := os.Getenv("HOME")
	hooksDir := filepath.Join(home, "global-hooks")
	hook := filepath.Join(hooksDir, "pre-commit")
	write(t, hook, "#!/bin/sh\nexit 0\n")
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(home, ".gitconfig"), "[core]\n\thooksPath = "+hooksDir+"\n")

	m := New(filepath.Join(t.TempDir(), "worktrees"), core.SystemClock())
	ws, err := m.Prepare(context.Background(), proj, "run_global_hooks", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Capture(ws); !errors.Is(err, ErrControlPathChanged) {
		t.Fatalf("editing the global core.hooksPath hook must fail capture, got %v", err)
	}

	ws2, err := m.Prepare(context.Background(), proj, "run_global_hooks", 2)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(hooksDir, "pre-push"), "#!/bin/sh\nexit 0\n")
	if err := os.Chmod(filepath.Join(hooksDir, "pre-push"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Capture(ws2); !errors.Is(err, ErrControlPathChanged) {
		t.Fatalf("adding a hook under the global core.hooksPath must fail capture, got %v", err)
	}
}

// TestControlPolicyDetectsSymlinkedHookTargetChange proves a hook installed
// as a symlink is tracked through its resolved content and permissions, not
// only by the link string.
func TestControlPolicyDetectsSymlinkedHookTargetChange(t *testing.T) {
	proj := gitProject(t)
	hooksDir := filepath.Join(proj.RootPath, ".git", "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "hook-target.sh")
	write(t, target, "#!/bin/sh\nexit 0\n")
	if err := os.Chmod(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(hooksDir, "pre-commit")); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}

	m := New(filepath.Join(t.TempDir(), "worktrees"), core.SystemClock())
	ws, err := m.Prepare(context.Background(), proj, "run_symlink_hook", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Capture(ws); !errors.Is(err, ErrControlPathChanged) {
		t.Fatalf("editing a symlinked hook's target must fail capture, got %v", err)
	}

	ws2, err := m.Prepare(context.Background(), proj, "run_symlink_hook", 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Capture(ws2); !errors.Is(err, ErrControlPathChanged) {
		t.Fatalf("chmod-ing a symlinked hook's target must fail capture, got %v", err)
	}
}

// TestPrepareRefusesNonDirectoryHooksPath is the fail-closed path: a
// resolvable core.hooksPath that is a regular file is not silently ignored.
func TestPrepareRefusesNonDirectoryHooksPath(t *testing.T) {
	proj := gitProject(t)
	write(t, filepath.Join(proj.RootPath, "hooks-file"), "not a directory\n")
	gitRun(t, proj.RootPath, "config", "core.hooksPath", "hooks-file")
	gitRun(t, proj.RootPath, "add", ".")
	gitRun(t, proj.RootPath, "commit", "-q", "-m", "hooks file")

	m := New(filepath.Join(t.TempDir(), "worktrees"), core.SystemClock())
	if _, err := m.Prepare(context.Background(), proj, "run_bad_hooks", 1); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("a hooks path that is not a directory must fail closed, got %v", err)
	}
}

// TestControlStateFailsClosedWithoutGit proves a missing Git executable
// disables nothing silently: the control check returns an error.
func TestControlStateFailsClosedWithoutGit(t *testing.T) {
	proj := gitProject(t)
	t.Setenv("PATH", t.TempDir())
	if _, err := readControlState(proj.RootPath); err == nil {
		t.Fatal("readControlState must fail when Git cannot resolve the hooks path")
	}
}

// TestControlPolicyProtectsHooksPathTarget is NEW-06: when Git
// configuration redirects hooks outside the Git directory via
// core.hooksPath, the target directory is fingerprinted as well —
// editing, chmod-ing or extending a hook there fails capture.
func TestControlPolicyProtectsHooksPathTarget(t *testing.T) {
	proj := gitProject(t)
	hooksDir := filepath.Join(proj.RootPath, ".githooks")
	hook := filepath.Join(hooksDir, "pre-commit")
	write(t, hook, "#!/bin/sh\nexit 0\n")
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, proj.RootPath, "config", "core.hooksPath", ".githooks")
	gitRun(t, proj.RootPath, "add", ".")
	gitRun(t, proj.RootPath, "commit", "-q", "-m", "custom hooks")

	m := New(filepath.Join(t.TempDir(), "worktrees"), core.SystemClock())
	ws, err := m.Prepare(context.Background(), proj, "run_hp", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws.Path, ".githooks", "pre-commit"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Capture(ws); !errors.Is(err, ErrControlPathChanged) {
		t.Fatalf("editing the core.hooksPath target must fail capture, got %v", err)
	}

	ws2, err := m.Prepare(context.Background(), proj, "run_hp", 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(ws2.Path, ".githooks", "pre-commit"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Capture(ws2); !errors.Is(err, ErrControlPathChanged) {
		t.Fatalf("chmod of the core.hooksPath target must fail capture, got %v", err)
	}

	ws3, err := m.Prepare(context.Background(), proj, "run_hp", 3)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws3.Path, ".githooks", "pre-push"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Capture(ws3); !errors.Is(err, ErrControlPathChanged) {
		t.Fatalf("adding a hook in the core.hooksPath target must fail capture, got %v", err)
	}
}

// TestControlPolicyProtectsControlDirectories proves a directory swap is a
// control change even when the files it contains keep the same bytes: a
// symlinked `.obelix` could otherwise redirect a future run's configuration.
func TestControlPolicyProtectsControlDirectories(t *testing.T) {
	proj := gitProject(t)
	if err := os.MkdirAll(filepath.Join(proj.RootPath, ".obelix"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(proj.RootPath, ".obelix", "config.yaml"), "agent:\n  provider: generic\n")
	gitRun(t, proj.RootPath, "add", ".")
	gitRun(t, proj.RootPath, "commit", "-q", "-m", "project config")
	m := New(filepath.Join(t.TempDir(), "worktrees"), core.SystemClock())

	ws, err := m.Prepare(context.Background(), proj, "run_swap", 1)
	if err != nil {
		t.Fatal(err)
	}
	obelixDir := filepath.Join(ws.Path, ".obelix")
	moved := filepath.Join(ws.Path, ".obelix-content")
	if err := os.Rename(obelixDir, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, obelixDir); err != nil {
		t.Fatalf("symlinks unavailable: %v", err)
	}
	if _, err := m.Capture(ws); !errors.Is(err, ErrControlPathChanged) {
		t.Fatalf("symlinked .obelix must fail capture, got %v", err)
	}
}
