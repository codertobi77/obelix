package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveWithinAllowsInsidePaths(t *testing.T) {
	root := t.TempDir()
	got, err := ResolveWithin(root, filepath.Join("a", "b", "c.txt"))
	if err != nil {
		t.Fatalf("ResolveWithin: %v", err)
	}
	if !stringsHasPrefixDir(got, root) {
		t.Errorf("resolved path %q must stay under %q", got, root)
	}
}

func TestResolveWithinRefusesTraversal(t *testing.T) {
	root := t.TempDir()
	if _, err := ResolveWithin(root, "../../etc/passwd"); err == nil {
		t.Fatal("traversal must be refused")
	}
}

func TestResolveWithinRefusesSymlinkPointingOutside(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "evil")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveWithin(root, filepath.Join("evil", "file.txt")); err == nil {
		t.Fatal("a symlink escaping the root must be refused")
	}
}

func TestResolveWithinAllowsInsideSymlink(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveWithin(root, filepath.Join("link", "file.txt"))
	if err != nil {
		t.Fatalf("inside symlink must be allowed: %v", err)
	}
	if !stringsHasPrefixDir(got, root) {
		t.Errorf("resolved path %q must stay under %q", got, root)
	}
}

func stringsHasPrefixDir(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !filepath.IsAbs(rel)
}
