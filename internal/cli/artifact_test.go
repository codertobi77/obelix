package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type artifactListJSON struct {
	Artifacts []struct {
		ID         string `json:"id"`
		Kind       string `json:"kind"`
		Format     string `json:"format"`
		Path       string `json:"path"`
		Validation string `json:"validation"`
	} `json:"artifacts"`
}

func TestArtifactCommandsInspectAndExport(t *testing.T) {
	home := tempEnv(t)
	cfg := runFixtureConfig(t, home, fakeAgentScript)
	if code, out, errOut := runCLI(t, "--config", cfg, "init"); code != 0 {
		t.Fatalf("init exit = %d\n%s\n%s", code, out, errOut)
	}

	// Before any run, the list is explicit rather than an error.
	code, out, _ := runCLI(t, "--config", cfg, "artifact", "list")
	if code != 0 || !strings.Contains(out, "no artifact recorded") {
		t.Fatalf("empty artifact list = %d, %q", code, out)
	}
	if code, _, _ := runCLI(t, "--config", cfg, "artifact", "verify"); code == 0 {
		t.Fatal("artifact verify without a target must fail")
	}
	if code, _, _ := runCLI(t, "--config", cfg, "artifact", "export", "--all"); code == 0 {
		t.Fatal("artifact export without --to must fail")
	}

	run := startDiscovery(t, cfg)
	code, out, errOut := runCLI(t, "--config", cfg, "artifact", "list", "--run", run.ID, "--json")
	if code != 0 {
		t.Fatalf("artifact list exit = %d\n%s", code, errOut)
	}
	var list artifactListJSON
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatalf("invalid artifact list json: %v\n%s", err, out)
	}
	var id, path string
	for _, a := range list.Artifacts {
		if a.Kind == "brief" {
			id, path = a.ID, a.Path
			if a.Format != "markdown" || a.Validation == "" {
				t.Errorf("brief metadata = %+v", a)
			}
		}
	}
	if id == "" {
		t.Fatalf("no brief artifact recorded: %+v", list.Artifacts)
	}

	code, out, errOut = runCLI(t, "--config", cfg, "artifact", "show", id, "--content", "--json")
	if code != 0 {
		t.Fatalf("artifact show exit = %d\n%s", code, errOut)
	}
	var shown struct {
		Integrity string `json:"integrity"`
		Content   string `json:"content"`
	}
	if err := json.Unmarshal([]byte(out), &shown); err != nil {
		t.Fatalf("invalid artifact show json: %v\n%s", err, out)
	}
	if shown.Integrity != "ok" || !strings.Contains(shown.Content, "Opportunity brief") {
		t.Errorf("shown = %+v", shown)
	}

	code, out, errOut = runCLI(t, "--config", cfg, "artifact", "verify", id, "--json")
	if code != 0 {
		t.Fatalf("artifact verify exit = %d\n%s", code, errOut)
	}
	var verified struct {
		Results []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"results"`
		Failed int `json:"failed"`
	}
	if err := json.Unmarshal([]byte(out), &verified); err != nil {
		t.Fatalf("invalid verify json: %v\n%s", err, out)
	}
	if verified.Failed != 0 || len(verified.Results) != 1 || verified.Results[0].Status != "valid" {
		t.Fatalf("verify results = %+v", verified)
	}

	exportDir := filepath.Join(t.TempDir(), "export")
	code, out, errOut = runCLI(t, "--config", cfg, "artifact", "export", id, "--to", exportDir, "--json")
	if code != 0 {
		t.Fatalf("artifact export exit = %d\n%s", code, errOut)
	}
	var exported struct {
		Exported int    `json:"exported"`
		Manifest string `json:"manifest"`
	}
	if err := json.Unmarshal([]byte(out), &exported); err != nil {
		t.Fatalf("invalid export json: %v\n%s", err, out)
	}
	if exported.Exported != 1 {
		t.Errorf("exported = %d, want 1", exported.Exported)
	}
	data, err := os.ReadFile(exported.Manifest)
	if err != nil {
		t.Fatalf("read export manifest: %v", err)
	}
	if !strings.Contains(string(data), id) || !strings.Contains(string(data), "brief") {
		t.Errorf("export manifest does not record the artifact: %s", data)
	}
	if path == "" {
		t.Error("the artifact path must be recorded")
	}
}
