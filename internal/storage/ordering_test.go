package storage

import (
	"testing"
	"time"

	"github.com/obelix-agency/obelix/internal/core"
)

// TestFormatTimeIsLexicographicallyChronological is the N-09 invariant: the
// canonical storage timestamp has a fixed-width fraction, so sorting the
// stored strings sorts the instants.
func TestFormatTimeIsLexicographicallyChronological(t *testing.T) {
	base := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	ordered := []time.Time{
		base,
		base.Add(time.Nanosecond),
		base.Add(10 * time.Microsecond),
		base.Add(100 * time.Microsecond),
		base.Add(500 * time.Microsecond),
		base.Add(time.Millisecond),
		base.Add(50 * time.Millisecond),
		base.Add(100 * time.Millisecond),
		base.Add(999 * time.Millisecond),
		base.Add(time.Second),
		base.Add(1500 * time.Millisecond),
	}
	var previous string
	for _, at := range ordered {
		got := core.FormatTime(at)
		if previous != "" && got <= previous {
			t.Fatalf("%s does not sort after %s", got, previous)
		}
		previous = got
	}
}

// TestListRunChangeSetsOrdersChronologically covers the SQL ordering: a
// variable-width fraction ("...00.1Z" vs "...00.05Z") is not chronological
// as a string, and equal timestamps need a deterministic tie-breaker.
func TestListRunChangeSetsOrdersChronologically(t *testing.T) {
	store, _ := openTestStore(t)
	// Inserted newest-first on purpose, with a lexicographically larger
	// timestamp that is chronologically earlier.
	for _, cs := range []ChangeSet{
		{ID: "chs_b", ProjectID: "prj_1", RunID: "run_1", Status: ChangeSetCaptured, CreatedAt: "2026-12-08T10:00:00.1Z"},
		{ID: "chs_a", ProjectID: "prj_1", RunID: "run_1", Status: ChangeSetCaptured, CreatedAt: "2026-12-08T10:00:00.05Z"},
		{ID: "chs_c", ProjectID: "prj_1", RunID: "run_1", Status: ChangeSetCaptured, CreatedAt: "2026-12-08T10:00:00.05Z"},
	} {
		if err := store.CreateChangeSet(cs, nil); err != nil {
			t.Fatal(err)
		}
	}
	list, err := store.ListRunChangeSets("run_1")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("got %d change sets", len(list))
	}
	if list[0].ID != "chs_a" || list[1].ID != "chs_c" || list[2].ID != "chs_b" {
		t.Fatalf("order = %s, %s, %s; want chs_a, chs_c, chs_b", list[0].ID, list[1].ID, list[2].ID)
	}
}

// TestListRunChangeSetsOrdersSubMillisecond is the N-09 regression: SQLite
// julianday() keeps only millisecond precision, so events 1ns apart with
// anti-correlated IDs must still come back in chronological order via the
// raw timestamp column (fixed-width FormatTime form).
func TestListRunChangeSetsOrdersSubMillisecond(t *testing.T) {
	store, _ := openTestStore(t)
	for _, cs := range []ChangeSet{
		{ID: "chs_a", ProjectID: "prj_1", RunID: "run_ns", Status: ChangeSetCaptured, CreatedAt: "2026-12-10T10:00:00.123000002Z"},
		{ID: "chs_z", ProjectID: "prj_1", RunID: "run_ns", Status: ChangeSetCaptured, CreatedAt: "2026-12-10T10:00:00.123000001Z"},
		{ID: "chs_m", ProjectID: "prj_1", RunID: "run_ns", Status: ChangeSetCaptured, CreatedAt: "2026-12-10T10:00:00.123500000Z"},
		{ID: "chs_b", ProjectID: "prj_1", RunID: "run_ns", Status: ChangeSetCaptured, CreatedAt: "2026-12-10T10:00:00.124000000Z"},
	} {
		if err := store.CreateChangeSet(cs, nil); err != nil {
			t.Fatal(err)
		}
	}
	list, err := store.ListRunChangeSets("run_ns")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"chs_z", "chs_a", "chs_m", "chs_b"}
	if len(list) != len(want) {
		t.Fatalf("got %d change sets", len(list))
	}
	for i, id := range want {
		if list[i].ID != id {
			t.Errorf("order[%d] = %s, want %s (full list: %+v)", i, list[i].ID, id, list)
		}
	}
}

// TestListRunChangeSetsOrdersMixedTimestampFormats is the A5-03 regression:
// legacy RFC3339Nano values (variable-width fraction, possibly no fraction),
// canonical nine-digit values, and offset-bearing values representing the
// same instant must all interleave in exact chronological order, with id as
// the tie-breaker. julianday() alone cannot do this (millisecond bucket) and
// raw text cannot do it across widths.
func TestListRunChangeSetsOrdersMixedTimestampFormats(t *testing.T) {
	store, _ := openTestStore(t)
	rows := []ChangeSet{
		// Same instant expressed three ways: zero-padded, offset, space.
		{ID: "chs_space", ProjectID: "prj_1", RunID: "run_mixed", Status: ChangeSetCaptured, CreatedAt: "2026-12-10 10:00:00.123Z"},
		{ID: "chs_b", ProjectID: "prj_1", RunID: "run_mixed", Status: ChangeSetCaptured, CreatedAt: "2026-12-10T10:00:00.124000000Z"},
		{ID: "chs_offset", ProjectID: "prj_1", RunID: "run_mixed", Status: ChangeSetCaptured, CreatedAt: "2026-12-10T11:00:00.123+01:00"},
		{ID: "chs_legacy_ns", ProjectID: "prj_1", RunID: "run_mixed", Status: ChangeSetCaptured, CreatedAt: "2026-12-10T10:00:00.100000001Z"},
		{ID: "chs_ms", ProjectID: "prj_1", RunID: "run_mixed", Status: ChangeSetCaptured, CreatedAt: "2026-12-10T10:00:00.123Z"},
		{ID: "chs_before", ProjectID: "prj_1", RunID: "run_mixed", Status: ChangeSetCaptured, CreatedAt: "2026-12-10T10:00:00.122999999Z"},
		{ID: "chs_legacy", ProjectID: "prj_1", RunID: "run_mixed", Status: ChangeSetCaptured, CreatedAt: "2026-12-10T10:00:00.1Z"},
		{ID: "chs_a", ProjectID: "prj_1", RunID: "run_mixed", Status: ChangeSetCaptured, CreatedAt: "2026-12-10T10:00:00.123000001Z"},
		{ID: "chs_legacy_tie", ProjectID: "prj_1", RunID: "run_mixed", Status: ChangeSetCaptured, CreatedAt: "2026-12-10T10:00:00.100000000Z"},
		{ID: "chs_m", ProjectID: "prj_1", RunID: "run_mixed", Status: ChangeSetCaptured, CreatedAt: "2026-12-10T10:00:00.123500000Z"},
	}
	for _, cs := range rows {
		if err := store.CreateChangeSet(cs, nil); err != nil {
			t.Fatal(err)
		}
	}
	list, err := store.ListRunChangeSets("run_mixed")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"chs_legacy", "chs_legacy_tie", "chs_legacy_ns", "chs_before",
		"chs_ms", "chs_offset", "chs_space", "chs_a", "chs_m", "chs_b",
	}
	if len(list) != len(want) {
		t.Fatalf("got %d change sets, want %d", len(list), len(want))
	}
	for i, id := range want {
		if list[i].ID != id {
			t.Fatalf("order[%d] = %s, want %s (full list: %+v)", i, list[i].ID, id, list)
		}
	}
}

// TestListRunsOrdersMixedTimestampFormatsDescending covers the DESC variant
// used by run listings: offsets are normalized, the fraction is exact, and
// equal instants are ordered deterministically by id DESC.
func TestListRunsOrdersMixedTimestampFormatsDescending(t *testing.T) {
	store, _ := openTestStore(t)
	if err := store.CreateProject(Project{ID: "prj_1", Name: "alpha", RootPath: "/tmp/alpha", CreatedAt: "t", UpdatedAt: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateWorkflow(Workflow{ID: "wf", ProjectID: "prj_1", Name: "standard", CreatedAt: "t"}); err != nil {
		t.Fatal(err)
	}
	runs := []WorkflowRun{
		{ID: "run_ms", WorkflowID: "wf", ProjectID: "prj_1", StartedAt: "2026-12-10T10:00:00.123Z"},
		{ID: "run_ns", WorkflowID: "wf", ProjectID: "prj_1", StartedAt: "2026-12-10T10:00:00.123000001Z"},
		{ID: "run_off", WorkflowID: "wf", ProjectID: "prj_1", StartedAt: "2026-12-10T11:00:00.123+01:00"},
		{ID: "run_legacy", WorkflowID: "wf", ProjectID: "prj_1", StartedAt: "2026-12-10T10:00:00.1Z"},
	}
	for _, r := range runs {
		if err := store.CreateRun(r); err != nil {
			t.Fatal(err)
		}
	}
	list, err := store.ListRuns("prj_1")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"run_ns", "run_off", "run_ms", "run_legacy"}
	if len(list) != len(want) {
		t.Fatalf("got %d runs, want %d", len(list), len(want))
	}
	for i, id := range want {
		if list[i].ID != id {
			t.Fatalf("order[%d] = %s, want %s (full list: %+v)", i, list[i].ID, id, list)
		}
	}
}

// TestListRunsOrdersStartedAtSubMillisecond covers the DESC started_at
// ordering, where the raw column must break the millisecond tie before
// the id does (an id minted earlier can carry a later started_at).
func TestListRunsOrdersStartedAtSubMillisecond(t *testing.T) {
	store, _ := openTestStore(t)
	if err := store.CreateProject(Project{ID: "prj_1", Name: "alpha", RootPath: "/tmp/alpha", CreatedAt: "t", UpdatedAt: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateWorkflow(Workflow{ID: "wf", ProjectID: "prj_1", Name: "standard", CreatedAt: "t"}); err != nil {
		t.Fatal(err)
	}
	runs := []WorkflowRun{
		{ID: "run_1", WorkflowID: "wf", ProjectID: "prj_1", StartedAt: "2026-12-10T10:00:00.123000002Z"},
		{ID: "run_2", WorkflowID: "wf", ProjectID: "prj_1", StartedAt: "2026-12-10T10:00:00.123000001Z"},
	}
	for _, r := range runs {
		if err := store.CreateRun(r); err != nil {
			t.Fatal(err)
		}
	}
	list, err := store.ListRuns("prj_1")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("got %d runs", len(list))
	}
	if list[0].ID != "run_1" || list[1].ID != "run_2" {
		t.Fatalf("newest-first order = %s, %s; want run_1 (later started_at) first", list[0].ID, list[1].ID)
	}
}
