package department

import "testing"

func TestAllReturnsSixDepartments(t *testing.T) {
	d := All()
	if len(d) != 6 {
		t.Fatalf("got %d departments, want 6", len(d))
	}
	ids := map[string]bool{}
	for _, dep := range d {
		if dep.ID == "" || dep.Name == "" || dep.Summary == "" {
			t.Errorf("department %+v misses ID, name or summary", dep)
		}
		ids[dep.ID] = true
	}
	for _, want := range []string{"executive", "product", "design", "engineering", "quality", "operations"} {
		if !ids[want] {
			t.Errorf("department %q is missing", want)
		}
	}
}

func TestGet(t *testing.T) {
	if d, ok := Get("engineering"); !ok || d.Name != "Engineering" {
		t.Errorf("Get(engineering) = %+v, %v", d, ok)
	}
	if _, ok := Get("nope"); ok {
		t.Error("unknown ID must not be found")
	}
}
