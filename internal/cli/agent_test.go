package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentCommandsWithLegacyConfig(t *testing.T) {
	tempEnv(t)
	cfg := writeConfig(t, filepath.Join(t.TempDir(), "config.yaml"),
		"agent:\n  provider: generic\n  executable: cat\n  timeout: 30\n")

	code, out, errOut := runCLI(t, "--config", cfg, "agent", "list", "--json")
	if code != 0 {
		t.Fatalf("agent list exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	var listing struct {
		Agents []struct {
			ID      string `json:"id"`
			Default bool   `json:"default"`
		} `json:"agents"`
		Default string `json:"default"`
	}
	if err := json.Unmarshal([]byte(out), &listing); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out)
	}
	if listing.Default != "default" || len(listing.Agents) != 1 || listing.Agents[0].ID != "default" {
		t.Fatalf("unexpected listing: %+v", listing)
	}

	code, out, errOut = runCLI(t, "--config", cfg, "agent", "show", "default", "--json")
	if code != 0 {
		t.Fatalf("agent show exit = %d\nstderr:\n%s", code, errOut)
	}
	var shown struct {
		Spec struct {
			ID         string `json:"ID"`
			Executable string `json:"Executable"`
		} `json:"spec"`
	}
	if err := json.Unmarshal([]byte(out), &shown); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out)
	}
	if shown.Spec.Executable != "cat" {
		t.Errorf("show payload = %+v", shown)
	}

	code, out, errOut = runCLI(t, "--config", cfg, "agent", "capabilities", "default", "--json")
	if code != 0 {
		t.Fatalf("agent capabilities exit = %d\nstderr:\n%s", code, errOut)
	}
	var caps struct {
		Names []string `json:"names"`
	}
	if err := json.Unmarshal([]byte(out), &caps); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out)
	}
	joined := strings.Join(caps.Names, ",")
	for _, want := range []string{"execute", "detect", "stdin"} {
		if !strings.Contains(joined, want) {
			t.Errorf("capabilities %q missing %q", joined, want)
		}
	}

	code, out, errOut = runCLI(t, "--config", cfg, "agent", "detect", "--json")
	if code != 0 {
		t.Fatalf("agent detect exit = %d\nstderr:\n%s", code, errOut)
	}
	var detected struct {
		Agents []struct {
			ID        string `json:"id"`
			Detection struct {
				Found bool `json:"found"`
			} `json:"detection"`
		} `json:"agents"`
	}
	if err := json.Unmarshal([]byte(out), &detected); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out)
	}
	if len(detected.Agents) != 1 || !detected.Agents[0].Detection.Found {
		t.Errorf("detection = %+v", detected)
	}

	code, out, errOut = runCLI(t, "--config", cfg, "agent", "test", "default", "--instruction", "hello runtime", "--json")
	if code != 0 {
		t.Fatalf("agent test exit = %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	var result struct {
		Outcome string `json:"outcome"`
		Stdout  string `json:"stdout"`
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("agent test --json must emit a single JSON document: %v\n%s", err, out)
	}
	if result.Outcome != "succeeded" || !strings.Contains(result.Stdout, "hello runtime") {
		t.Errorf("agent test result = %+v", result)
	}
}

func TestAgentCommandsRejectUnknownID(t *testing.T) {
	tempEnv(t)
	cfg := writeConfig(t, filepath.Join(t.TempDir(), "config.yaml"),
		"agent:\n  provider: generic\n  executable: cat\n  timeout: 30\n")
	code, _, errOut := runCLI(t, "--config", cfg, "agent", "show", "ghost")
	if code != 1 || !strings.Contains(errOut, "ghost") {
		t.Fatalf("unknown agent id must fail clearly: exit=%d stderr=%s", code, errOut)
	}
}
