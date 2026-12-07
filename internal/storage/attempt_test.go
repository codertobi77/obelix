package storage

import (
	"errors"
	"testing"
)

func TestExecutionAttemptRoundTrip(t *testing.T) {
	store, _ := openTestStore(t)

	attempt := ExecutionAttempt{
		ID: "att_1", ProjectID: "prj_1", RunID: "run_1", TaskID: "tsk_1",
		Step: "discovery", Attempt: 2, AgentID: "discovery-agent",
		Provider: "generic", Status: "failed", ExitCode: 4,
		TimedOut: true, Cancelled: false, DurationMS: 1234,
		StdoutPath: "/tmp/out", StderrPath: "/tmp/err", Error: "boom",
		Route:     `{"agent_id":"discovery-agent"}`,
		Detection: `{"found":true}`,
		StartedAt: "2026-01-01T00:00:00Z", FinishedAt: "2026-01-01T00:00:01Z",
		CreatedAt: "2026-01-01T00:00:01Z",
	}
	if err := store.CreateExecutionAttempt(attempt); err != nil {
		t.Fatalf("CreateExecutionAttempt: %v", err)
	}
	got, err := store.GetExecutionAttempt(attempt.ID)
	if err != nil {
		t.Fatalf("GetExecutionAttempt: %v", err)
	}
	if got != attempt {
		t.Errorf("round trip mismatch:\n got %+v\nwant %+v", got, attempt)
	}
}

func TestExecutionAttemptsListByRunAndTask(t *testing.T) {
	store, _ := openTestStore(t)

	rows := []ExecutionAttempt{
		{ID: "att_1", RunID: "run_1", TaskID: "tsk_1", Step: "discovery", Attempt: 1, Status: "succeeded", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "att_2", RunID: "run_1", TaskID: "tsk_2", Step: "discovery", Attempt: 2, Status: "failed", CreatedAt: "2026-01-01T00:00:01Z"},
		{ID: "att_3", RunID: "run_2", TaskID: "tsk_3", Step: "specification", Attempt: 1, Status: "succeeded", CreatedAt: "2026-01-01T00:00:02Z"},
	}
	for _, row := range rows {
		if err := store.CreateExecutionAttempt(row); err != nil {
			t.Fatalf("CreateExecutionAttempt %s: %v", row.ID, err)
		}
	}

	byRun, err := store.ListExecutionAttempts("run_1")
	if err != nil {
		t.Fatalf("ListExecutionAttempts: %v", err)
	}
	if len(byRun) != 2 || byRun[0].ID != "att_1" || byRun[1].ID != "att_2" {
		t.Errorf("run attempts = %+v", byRun)
	}

	byTask, err := store.ListTaskAttempts("tsk_2")
	if err != nil {
		t.Fatalf("ListTaskAttempts: %v", err)
	}
	if len(byTask) != 1 || byTask[0].ID != "att_2" {
		t.Errorf("task attempts = %+v", byTask)
	}
}

func TestExecutionAttemptNotFound(t *testing.T) {
	store, _ := openTestStore(t)
	if _, err := store.GetExecutionAttempt("att_missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}
