package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDetectFoundAndMissing(t *testing.T) {
	g := NewGeneric("test", "cat", nil, time.Minute)
	det, err := g.Detect(context.Background())
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if !det.Found {
		t.Fatalf("cat must be found: %+v", det)
	}

	missing := NewGeneric("test", "obelix-definitely-missing-binary", nil, time.Minute)
	det, err = missing.Detect(context.Background())
	if err != nil {
		t.Fatalf("Detect missing agent must not error: %v", err)
	}
	if det.Found {
		t.Errorf("missing agent must not be found: %+v", det)
	}
}

func TestExecuteCaptureStdoutStderrAndExitCode(t *testing.T) {
	g := NewGeneric("test", "cat", nil, time.Minute)
	res, err := g.Execute(context.Background(), Request{Instruction: "hello from obelix"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.ExitCode != 0 {
		t.Errorf("exit code = %d, want 0", res.ExitCode)
	}
	if res.Stdout != "hello from obelix" {
		t.Errorf("stdout = %q", res.Stdout)
	}
}

func TestExecuteNonZeroExitIsResultNotError(t *testing.T) {
	g := NewGeneric("test", "false", nil, time.Minute)
	res, err := g.Execute(context.Background(), Request{})
	if err != nil {
		t.Fatalf("non-zero exit must be a Result, got error: %v", err)
	}
	if res.ExitCode != 1 {
		t.Errorf("exit code = %d, want 1", res.ExitCode)
	}
}

func TestExecuteLaunchFailure(t *testing.T) {
	g := NewGeneric("test", "obelix-definitely-missing-binary", nil, time.Minute)
	_, err := g.Execute(context.Background(), Request{})
	if err == nil {
		t.Fatal("expected error when the executable cannot be launched")
	}
	if strings.Contains(err.Error(), "os/exec") && !strings.Contains(err.Error(), "obelix-definitely-missing-binary") {
		t.Errorf("error should mention the executable: %v", err)
	}
}

func TestExecuteTimeout(t *testing.T) {
	g := NewGeneric("test", "sleep", []string{"30"}, time.Minute)
	start := time.Now()
	res, err := g.Execute(context.Background(), Request{Timeout: 100 * time.Millisecond})
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if res == nil || !res.Timeout {
		t.Fatalf("result must be flagged as timeout, got %+v", res)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("timeout took too long: %s", elapsed)
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Errorf("error should mention timeout, got: %v", err)
	}
}

func TestExecuteTruncatesLargeOutput(t *testing.T) {
	dir := t.TempDir()
	big := filepath.Join(dir, "big.txt")
	payload := strings.Repeat("x", 1024) + "\n"
	if err := os.WriteFile(big, []byte(strings.Repeat(payload, 3*1024)), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	g := NewGeneric("test", "cat", []string{big}, time.Minute)
	res, err := g.Execute(context.Background(), Request{})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if int64(len(res.Stdout)) > DefaultOutLimit {
		t.Errorf("stdout length = %d, must be capped to %d", len(res.Stdout), DefaultOutLimit)
	}
	if !res.Truncated {
		t.Error("result must report truncation")
	}
}

func TestExecuteEnvAllowlist(t *testing.T) {
	t.Setenv("OBELIX_TEST_SECRET", "leaked-value")
	t.Setenv("OBELIX_TEST_OK", "fine")
	g := NewGeneric("test", "env", nil, time.Minute)
	res, err := g.Execute(context.Background(), Request{})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if strings.Contains(res.Stdout, "leaked-value") {
		t.Error("child process must not inherit non-allowlisted environment variables")
	}
	if strings.Contains(res.Stdout, "OBELIX_TEST_SECRET") {
		t.Error("child process must not see non-allowlisted variable names")
	}
}

func TestExecuteWorkingDirValidation(t *testing.T) {
	g := NewGeneric("test", "pwd", nil, time.Minute)
	_, err := g.Execute(context.Background(), Request{WorkingDir: filepath.Join(t.TempDir(), "missing")})
	if err == nil {
		t.Fatal("expected error for non-existent working directory")
	}
}

func TestExecuteInstructionPlaceholder(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "echo-arg")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf '%s\\n' \"$*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	g := NewGeneric("test", script, []string{"--task", "{instruction}"}, time.Minute)
	res, err := g.Execute(context.Background(), Request{Instruction: "do the thing"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Stdout != "--task do the thing\n" {
		t.Errorf("stdout = %q, want instruction as final argument", res.Stdout)
	}
}

func TestSanitizedEnvExtraKeys(t *testing.T) {
	env := sanitizedEnv(map[string]string{"OBELIX_EXTRA": "v", "BAD=KEY": "v", "OBÉLIX": "v"})
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "OBELIX_EXTRA=v") {
		t.Errorf("extra valid key must be forwarded, got: %s", joined)
	}
	if strings.Contains(joined, "BAD=KEY") {
		t.Error("malformed extra keys must be rejected")
	}
	for _, allowed := range []string{"PATH=", "HOME="} {
		if !strings.Contains(joined, allowed) {
			t.Errorf("allowlisted %q must be inherited", allowed[:len(allowed)-1])
		}
	}
}
