package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGenericDetectProbesInTempDir(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-agent")
	body := "#!/bin/sh\necho marker > version-marker.txt\necho fake 1.0\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	t.Chdir(work)
	g := NewGeneric("fake", script, nil, time.Second)
	det, err := g.Detect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !det.Found || det.Version != "fake 1.0" {
		t.Fatalf("detection = %+v", det)
	}
	if _, err := os.Stat(filepath.Join(work, "version-marker.txt")); !os.IsNotExist(err) {
		t.Fatalf("version probe must not write into the caller directory (stat err=%v)", err)
	}
}
