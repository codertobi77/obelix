package agent

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

type stubAgent struct {
	name string
	caps Capabilities
}

func (s *stubAgent) Name() string               { return s.name }
func (s *stubAgent) Capabilities() Capabilities { return s.caps }
func (s *stubAgent) Detect(context.Context) (Detection, error) {
	return Detection{Found: true}, nil
}
func (s *stubAgent) Execute(context.Context, Request) (*Result, error) {
	return &Result{}, nil
}

func genericSpec(id string) Spec {
	return Spec{ID: id, Name: id, Provider: "generic", Executable: "cat"}
}

func TestRegistryAddResolveAndList(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Add(genericSpec("alpha")); err != nil {
		t.Fatalf("Add alpha: %v", err)
	}
	if err := reg.Add(genericSpec("beta")); err != nil {
		t.Fatalf("Add beta: %v", err)
	}
	ag, spec, err := reg.Resolve("beta")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if ag.Name() != "beta" || spec.ID != "beta" {
		t.Fatalf("resolved %q / %q", ag.Name(), spec.ID)
	}
	entries := reg.List()
	if len(entries) != 2 || entries[0].ID != "alpha" || entries[1].ID != "beta" {
		t.Fatalf("List = %+v", entries)
	}
	if entries[0].Capabilities.Communication != "oneshot-stdio" {
		t.Fatalf("capabilities = %+v", entries[0].Capabilities)
	}
}

func TestRegistryRefusesDuplicatesAndUnknownProviders(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Add(genericSpec("alpha")); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := reg.Add(genericSpec("alpha")); err == nil {
		t.Fatal("duplicate id must be refused")
	}
	bad := genericSpec("beta")
	bad.Provider = "does-not-exist"
	if err := reg.Add(bad); !errors.Is(err, ErrUnknownProvider) {
		t.Fatalf("unknown provider error = %v", err)
	}
}

func TestRegistryRefusesTwoGlobalDefaults(t *testing.T) {
	reg := NewRegistry()
	first := genericSpec("alpha")
	first.Default = true
	second := genericSpec("beta")
	second.Default = true
	if err := reg.Add(first); err != nil {
		t.Fatalf("Add first: %v", err)
	}
	if err := reg.Add(second); err == nil {
		t.Fatal("two global defaults must be refused")
	}
}

func TestRegistryValidatesFallbackAndCycles(t *testing.T) {
	reg := NewRegistry()
	a := genericSpec("alpha")
	a.FallbackID = "beta"
	b := genericSpec("beta")
	b.FallbackID = "alpha"
	if err := reg.Add(a); err != nil {
		t.Fatal(err)
	}
	if err := reg.Add(b); err != nil {
		t.Fatal(err)
	}
	if err := reg.Validate(); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("Validate = %v, want cycle error", err)
	}

	missing := NewRegistry()
	m := genericSpec("alpha")
	m.FallbackID = "ghost"
	if err := missing.Add(m); err != nil {
		t.Fatal(err)
	}
	if err := missing.Validate(); err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("Validate = %v, want missing fallback", err)
	}
}

func TestRegistryValidatesDepartmentDefaults(t *testing.T) {
	reg := NewRegistry()
	a := genericSpec("alpha")
	a.Departments = []string{"engineering"}
	a.DepartmentDefault = true
	b := genericSpec("beta")
	b.Departments = []string{"engineering"}
	b.DepartmentDefault = true
	if err := reg.Add(a); err != nil {
		t.Fatal(err)
	}
	if err := reg.Add(b); err != nil {
		t.Fatal(err)
	}
	if err := reg.Validate(); err == nil || !strings.Contains(err.Error(), "several default agents") {
		t.Fatalf("Validate = %v", err)
	}
}

func TestSpecValidation(t *testing.T) {
	cases := []struct {
		name string
		spec Spec
		want string
	}{
		{"empty id", Spec{Provider: "generic", Executable: "cat"}, "id must not be empty"},
		{"invalid id", Spec{ID: "Bad_ID", Provider: "generic", Executable: "cat"}, "must match"},
		{"missing provider", Spec{ID: "alpha", Executable: "cat"}, "provider"},
		{"missing executable", Spec{ID: "alpha", Provider: "generic"}, "executable"},
		{"unknown department", Spec{ID: "alpha", Provider: "generic", Executable: "cat", Departments: []string{"marketing"}}, "department"},
		{"reserved env", Spec{ID: "alpha", Provider: "generic", Executable: "cat", Env: []string{"PATH"}}, "reserved"},
		{"invalid env", Spec{ID: "alpha", Provider: "generic", Executable: "cat", Env: []string{"BAD-NAME"}}, "valid environment"},
		{"self fallback", Spec{ID: "alpha", Provider: "generic", Executable: "cat", FallbackID: "alpha"}, "another agent"},
		{"unknown capability", Spec{ID: "alpha", Provider: "generic", Executable: "cat", Capabilities: &Capabilities{Features: []string{"telepathy"}}}, "known capability"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.spec.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestEffectiveCapabilitiesCanOnlyRestrict(t *testing.T) {
	adapter := Capabilities{
		Communication: "oneshot-stdio",
		Streaming:     true,
		Features:      []string{"vision"},
	}
	declared := &Capabilities{
		Communication: "oneshot-stdio",
		Streaming:     false,
		Features:      []string{"vision", "telepathy"},
	}
	eff := EffectiveCapabilities(adapter, declared)
	if eff.Streaming {
		t.Fatal("declaration must be able to disable streaming")
	}
	if !eff.Supports("vision") {
		t.Fatal("declared feature implemented by the adapter must survive")
	}
	if eff.Supports("telepathy") {
		t.Fatal("declaration must not add a feature the adapter lacks")
	}
	unrestricted := EffectiveCapabilities(adapter, nil)
	if !unrestricted.Supports("streaming") || !unrestricted.Supports("vision") {
		t.Fatalf("nil declaration = %+v", unrestricted)
	}
	if _, ok := reflect.TypeOf(adapter).FieldByName("Streaming"); !ok {
		t.Fatal("Streaming field missing")
	}
}

func TestRegistryResolveWithCapabilities(t *testing.T) {
	reg := NewRegistry()
	reg.Register("stub", func(spec Spec) (Agent, error) {
		return &stubAgent{name: spec.ID, caps: Capabilities{Communication: "oneshot-stdio", Streaming: true}}, nil
	})
	spec := genericSpec("alpha")
	spec.Provider = "stub"
	if err := reg.Add(spec); err != nil {
		t.Fatal(err)
	}
	if _, _, err := reg.ResolveWithCapabilities("alpha", []string{CapabilityStreaming}); err != nil {
		t.Fatalf("streaming capability: %v", err)
	}
	if _, _, err := reg.ResolveWithCapabilities("alpha", []string{"telepathy"}); err == nil {
		t.Fatal("unsupported capability must fail")
	}
	restricted := genericSpec("beta")
	restricted.Provider = "stub"
	restricted.Capabilities = &Capabilities{Communication: "oneshot-stdio"}
	if err := reg.Add(restricted); err != nil {
		t.Fatal(err)
	}
	if _, _, err := reg.ResolveWithCapabilities("beta", []string{CapabilityStreaming}); err == nil {
		t.Fatal("restricted capability must fail")
	}
}

func TestGenericTimeoutStillCarriesResult(t *testing.T) {
	g := NewGeneric("slow", "sleep", []string{"5"}, 50*time.Millisecond)
	res, err := g.Execute(context.Background(), Request{})
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("error = %v", err)
	}
	if res == nil || !res.Timeout {
		t.Fatalf("result = %+v", res)
	}
}
