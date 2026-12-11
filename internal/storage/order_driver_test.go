package storage

// AUD-A503-1: exercise timeOrder against the SQLite driver ΦBelix actually
// embeds, with an independent Go oracle (RFC 3339 parsing), including the
// boundaries that differ across SQLite builds.

import (
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"
)

func orderProbeStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "order.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if _, err := s.db.Exec(`create table probe (id text primary key, ts text not null)`); err != nil {
		t.Fatal(err)
	}
	var version string
	if err := s.db.QueryRow(`select sqlite_version()`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	t.Logf("embedded SQLite version: %s", version)
	return s
}

func orderProbeRows(t *testing.T, s *Store, rows map[string]string) map[string]time.Time {
	t.Helper()
	oracle := make(map[string]time.Time, len(rows))
	for id, ts := range rows {
		parsed, err := time.Parse(time.RFC3339Nano, ts)
		if err != nil {
			t.Fatalf("oracle cannot parse %q: %v", ts, err)
		}
		oracle[id] = parsed
		if _, err := s.db.Exec(`insert into probe(id, ts) values (?, ?)`, id, ts); err != nil {
			t.Fatal(err)
		}
	}
	return oracle
}

func orderProbeQuery(t *testing.T, s *Store, descending bool) []string {
	t.Helper()
	q := `select id from probe order by ` + timeOrder("ts", descending, "id")
	rows, err := s.db.Query(q)
	if err != nil {
		t.Fatalf("query %q: %v", q, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func orderProbeExpected(oracle map[string]time.Time, descending bool) []string {
	ids := make([]string, 0, len(oracle))
	for id := range oracle {
		ids = append(ids, id)
	}
	sort.SliceStable(ids, func(i, j int) bool {
		a, b := oracle[ids[i]], oracle[ids[j]]
		if !a.Equal(b) {
			if descending {
				return a.After(b)
			}
			return a.Before(b)
		}
		if descending {
			return ids[i] > ids[j]
		}
		return ids[i] < ids[j]
	})
	return ids
}

func TestTimeOrderAgainstEmbeddedSQLiteBoundaries(t *testing.T) {
	s := orderProbeStore(t)
	// Insertion order is deliberately unrelated to the chronological order.
	rows := map[string]string{
		"year_next":   "2027-01-01T00:00:00Z",
		"year_last":   "2026-12-31T23:59:59.999999999Z",
		"off_plus14":  "2026-12-11T14:00:00.123456789+14:00",
		"off_plus1":   "2026-12-11T01:00:00.123456788+01:00",
		"off_minus5":  "2026-12-10T19:00:00.123456789-05:00",
		"sec_next":    "2026-12-11T00:01:00Z",
		"sec_last":    "2026-12-11T00:00:59.999999999Z",
		"wide_short":  "2026-12-11T00:00:00.1Z",
		"wide_long":   "2026-12-11T00:00:00.100000001Z",
		"legacy_123":  "2026-12-11T00:00:00.123Z",
		"current_123": "2026-12-11T00:00:00.123000001Z",
		"whole":       "2026-12-11T00:00:00Z",
	}
	oracle := orderProbeRows(t, s, rows)

	gotAsc := orderProbeQuery(t, s, false)
	wantAsc := orderProbeExpected(oracle, false)
	if !reflect.DeepEqual(gotAsc, wantAsc) {
		t.Fatalf("ascending order with embedded driver:\n got  %v\n want %v\n(oracle: RFC 3339 parse, no SQL expression)", gotAsc, wantAsc)
	}

	gotDesc := orderProbeQuery(t, s, true)
	wantDesc := orderProbeExpected(oracle, true)
	if !reflect.DeepEqual(gotDesc, wantDesc) {
		t.Fatalf("descending order with embedded driver:\n got  %v\n want %v", gotDesc, wantDesc)
	}
	reverse := make([]string, 0, len(wantAsc))
	for i := len(wantAsc) - 1; i >= 0; i-- {
		reverse = append(reverse, wantAsc[i])
	}
	if !reflect.DeepEqual(gotDesc, reverse) {
		t.Fatalf("descending order is not the exact reverse of ascending:\n got  %v\n want %v", gotDesc, reverse)
	}
}
