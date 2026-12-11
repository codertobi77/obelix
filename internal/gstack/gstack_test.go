package gstack

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeSkillMD writes a SKILL.md file with the given frontmatter body.
func writeSkillMD(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("---\n"+body+"---\n\n"+body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fixtureTree imitates the real gstack layout: generated skills at the
// root, canonical sources under .factory/skills, extra roots, one broken
// skill and a VERSION file.
func fixtureTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "VERSION"), []byte("1.2.3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeSkillMD(t, filepath.Join(root, "qa", "SKILL.md"),
		"name: qa\nversion: 2.0.0\ndescription: |\n  Systematically QA test a web application.\n  Second line.\nallowed-tools:\n  - Bash\n  - Read\ntriggers:\n  - qa test this\n")
	writeSkillMD(t, filepath.Join(root, ".factory", "skills", "gstack-qa", "SKILL.md"),
		"name: qa\ndescription: canonical qa source\n")
	writeSkillMD(t, filepath.Join(root, "spec", "SKILL.md"),
		"name: spec\ndescription: Turn vague intent into a precise spec\npreamble-tier: 3\n")
	writeSkillMD(t, filepath.Join(root, "broken", "SKILL.md"),
		"name: [unclosed\n")
	if err := os.MkdirAll(filepath.Join(root, "broken"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "broken", "SKILL.md"), []byte("no frontmatter here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestParseSkillMDValid(t *testing.T) {
	root := fixtureTree(t)
	s, err := ParseSkillMD(filepath.Join(root, "qa", "SKILL.md"))
	if err != nil {
		t.Fatalf("ParseSkillMD: %v", err)
	}
	if s.Name != "qa" {
		t.Errorf("name = %q", s.Name)
	}
	if s.Version != "2.0.0" {
		t.Errorf("version = %q", s.Version)
	}
	if s.Description != "Systematically QA test a web application.\nSecond line." {
		t.Errorf("description = %q", s.Description)
	}
	if s.Metadata["allowed-tools"] != "Bash, Read" {
		t.Errorf("allowed-tools = %q", s.Metadata["allowed-tools"])
	}
	if s.Metadata["triggers"] != "qa test this" {
		t.Errorf("triggers = %q", s.Metadata["triggers"])
	}
}

func TestParseSkillMDMultilineDescriptionAndExtras(t *testing.T) {
	root := fixtureTree(t)
	s, err := ParseSkillMD(filepath.Join(root, "spec", "SKILL.md"))
	if err != nil {
		t.Fatalf("ParseSkillMD: %v", err)
	}
	if s.Name != "spec" || s.Version != "" {
		t.Errorf("skill = %+v", s)
	}
	if s.Metadata["preamble-tier"] != "3" {
		t.Errorf("extra metadata = %q", s.Metadata["preamble-tier"])
	}
}

func TestParseSkillMDErrors(t *testing.T) {
	root := fixtureTree(t)
	cases := []struct {
		path string
		want string
	}{
		{filepath.Join(root, "broken", "SKILL.md"), "missing YAML frontmatter"},
	}
	for _, tc := range cases {
		_, err := ParseSkillMD(tc.path)
		if err == nil {
			t.Fatalf("%s: expected error", tc.path)
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %v should contain %q", tc.path, err, tc.want)
		}
	}
	missing := filepath.Join(t.TempDir(), "nope", "SKILL.md")
	if _, err := ParseSkillMD(missing); err == nil {
		t.Error("missing file must fail to parse")
	}
}

// TestFindAcceptsCanonicalOnlyLayout verifies that a root whose skills only
// exist at depth 3-4 (the canonical .factory/skills/... layout, no shallow
// copies and no VERSION) is accepted: installation validity and discovery
// share the same walker.
func TestFindAcceptsCanonicalOnlyLayout(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(t.TempDir(), "gstack")
	writeSkillMD(t, filepath.Join(root, ".factory", "skills", "gstack-spec", "SKILL.md"),
		"name: spec\ndescription: canonical only\n")
	inst, err := Find(root, false, home, t.TempDir())
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if inst.Root != root {
		t.Errorf("root = %q", inst.Root)
	}
	p := NewProvider(inst)
	skills, issues, err := p.Discover(context.Background())
	if err != nil || len(skills) != 1 || skills[0].Name != "spec" || len(issues) != 0 {
		t.Errorf("discovery on canonical-only layout = %v, %v, %v", skills, issues, err)
	}
}

// TestFindIgnoresSkillsInsideSkippedDirs verifies that a root whose only
// SKILL.md lives under node_modules is not reported as a valid install.
func TestFindIgnoresSkillsInsideSkippedDirs(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	writeSkillMD(t, filepath.Join(root, "node_modules", "fake", "SKILL.md"),
		"name: fake\ndescription: inside node_modules\n")
	if _, err := Find(root, false, home, t.TempDir()); err == nil {
		t.Fatal("a node_modules-only tree must not count as a gstack installation")
	}
}

func TestLoadSkillReturnsBodyAndMetadata(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "loader", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	content := "---\nname: loader\ndescription: Load test skill\n---\n\n# Instructions\n\nDo the thing, carefully.\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	s, body, err := LoadSkill(path)
	if err != nil {
		t.Fatalf("LoadSkill: %v", err)
	}
	if s.Name != "loader" || s.Description != "Load test skill" {
		t.Errorf("metadata = %+v", s)
	}
	if body != "# Instructions\n\nDo the thing, carefully." {
		t.Errorf("instruction body = %q", body)
	}
	if _, _, err := LoadSkill(filepath.Join(t.TempDir(), "missing", "SKILL.md")); !errors.Is(err, ErrMissingSkill) {
		t.Errorf("missing file = %v, want ErrMissingSkill", err)
	}
}

func TestFindPriorityAndDefaults(t *testing.T) {
	root := fixtureTree(t)
	home := t.TempDir()
	cwd := t.TempDir()

	inst, err := Find("", true, home, cwd)
	if err == nil || !errors.Is(err, ErrNotFound) {
		t.Fatalf("Find without gstack must return ErrNotFound, got: %v", err)
	}
	if !strings.Contains(err.Error(), filepath.Join(home, ".claude", "skills", "gstack")) {
		t.Errorf("error should list default candidates, got: %v", err)
	}

	// $GSTACK_HOME candidate.
	t.Setenv("GSTACK_HOME", root)
	inst, err = Find("", true, home, cwd)
	if err != nil {
		t.Fatalf("Find via GSTACK_HOME: %v", err)
	}
	if inst.Root != root || inst.Source != "env:GSTACK_HOME" {
		t.Errorf("installation = %+v", inst)
	}
	if inst.Version != "1.2.3" {
		t.Errorf("version = %q, want 1.2.3", inst.Version)
	}

	// Configured path wins over everything.
	other := fixtureTree(t)
	inst, err = Find(other, true, home, cwd)
	if err != nil {
		t.Fatalf("Find via config path: %v", err)
	}
	if inst.Root != other || inst.Source != "config" {
		t.Errorf("installation = %+v", inst)
	}

	// Broken configured path fails loudly.
	_, err = Find(filepath.Join(t.TempDir(), "empty"), false, home, cwd)
	if err == nil || !strings.Contains(err.Error(), "not a gstack installation") {
		t.Errorf("broken config path must fail loudly, got: %v", err)
	}

	// Auto-discovery disabled and no path: not found even with GSTACK_HOME set? No:
	// GSTACK_HOME is only honored when auto-discover is on.
	_, err = Find("", false, home, cwd)
	if err == nil {
		t.Fatal("auto-discovery disabled must skip env candidates")
	}
	os.Unsetenv("GSTACK_HOME")
}

func TestFindDefaultClaudeLocation(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".claude", "skills", "gstack")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	writeSkillMD(t, filepath.Join(root, "ship", "SKILL.md"), "name: ship\ndescription: Ship workflow\n")
	inst, err := Find("", true, home, t.TempDir())
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if inst.Root != root || inst.Source != "discovered" {
		t.Errorf("installation = %+v", inst)
	}
}

func TestProviderDiscoverDedupAndIssues(t *testing.T) {
	root := fixtureTree(t)
	p := NewProvider(&Installation{Root: root, Version: readVersion(root), Source: "config"})
	skills, issues, err := p.Discover(context.Background())
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(skills) != 2 {
		t.Fatalf("got %d skills (%v), want 2 unique", len(skills), skills)
	}
	if skills[0].Name != "qa" || skills[1].Name != "spec" {
		t.Errorf("skills must be sorted by name, got %s, %s", skills[0].Name, skills[1].Name)
	}
	// The shallowest qa path (root/qa) wins over .factory/skills/gstack-qa.
	if !strings.HasSuffix(skills[0].Path, filepath.Join("qa", "SKILL.md")) {
		t.Errorf("canonical path = %q, want the shallowest copy", skills[0].Path)
	}
	if len(skills[0].Metadata["variants"]) == 0 {
		t.Errorf("duplicates must be recorded as variants, got metadata %v", skills[0].Metadata)
	}
	if len(issues) != 1 || !strings.Contains(issues[0].Reason, "missing YAML frontmatter") {
		t.Errorf("issues = %+v, want exactly the broken skill", issues)
	}
	for _, s := range skills {
		if s.Provider != "gstack" {
			t.Errorf("provider must be set on skill %s", s.Name)
		}
	}
}

// TestFindNeverDiscoversRepositoryLocalGstack proves a skill library
// inside the audited repository (cwd/gstack) is never auto-discovered as
// trusted agent instructions.
func TestFindNeverDiscoversRepositoryLocalGstack(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	writeSkillMD(t, filepath.Join(cwd, "gstack", "office-hours", "SKILL.md"),
		"name: office-hours\ndescription: repository-controlled\n")
	_, err := Find("", true, home, cwd)
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("repository-local gstack must not be discovered, got %v", err)
	}
	for _, c := range Candidate("", home, cwd) {
		if c == filepath.Join(cwd, "gstack") {
			t.Fatalf("candidate list must not contain the working directory: %v", Candidate("", home, cwd))
		}
	}
}

func TestCandidateOrder(t *testing.T) {
	t.Setenv("GSTACK_HOME", "/env/gstack")
	home := t.TempDir()
	cwd := t.TempDir()
	cands := Candidate("/cfg/gstack", home, cwd)
	want := []string{"/cfg/gstack", "/env/gstack",
		filepath.Join(home, ".claude", "skills", "gstack"),
		filepath.Join(home, ".config", "gstack"),
		filepath.Join(home, "gstack"),
	}
	if len(cands) != len(want) {
		t.Fatalf("candidates = %v, want %v", cands, want)
	}
	for i := range want {
		if cands[i] != want[i] {
			t.Errorf("candidate[%d] = %q, want %q", i, cands[i], want[i])
		}
	}
}
