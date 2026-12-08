package workflowdef

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obelix-agency/obelix/internal/workflow"
)

// validSingle is a minimal, valid single-step workflow declaration.
const validSingle = `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: product-discovery
  name: Product Discovery
  version: 1.0.0
spec:
  inputs:
    - name: goal
      type: string
      required: true
  steps:
    - id: discovery
      name: Discovery
      department: executive
      skill:
        name: office-hours
        required: false
      deliverable:
        kind: brief
        format: markdown
      approval:
        required: true
      exitCriteria:
        - opportunity brief captured
      checks:
        - type: markdown_sections
          criterion: opportunity brief captured
          required:
            - Opportunity brief
`

const validSecond = `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: product-design
  name: Product Design
  version: 1.0.0
spec:
  steps:
    - id: design
      name: Design
      department: design
      deliverable:
        kind: design-direction
        format: markdown
      approval:
        required: true
      upstream:
        - brief
      exitCriteria:
        - design direction documented
      checks:
        - type: artifact_exists
          criterion: design direction documented
`

func writeWorkflow(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadAndCompileValid(t *testing.T) {
	dir := t.TempDir()
	path := writeWorkflow(t, dir, "discovery.yaml", validSingle)
	decl, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	if err := Validate(decl); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	def, err := Compile(decl, nil)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if def.ID != "product-discovery" || def.Version != "1.0.0" {
		t.Fatalf("identity = %q@%q", def.ID, def.Version)
	}
	if !def.RequiresGoal {
		t.Error("RequiresGoal must be true when a required goal input is declared")
	}
	if len(def.Steps) != 1 || def.Steps[0].Skill != "office-hours" {
		t.Fatalf("steps = %+v", def.Steps)
	}
	if !def.Steps[0].SkillOptional {
		t.Error("required: false must mark the skill optional")
	}
	if got := def.Steps[0].Checks[0].Contains; len(got) != 1 || got[0] != "## Opportunity brief" {
		t.Errorf("compiled check contains = %v", got)
	}
}

func TestUnknownFieldsRejected(t *testing.T) {
	dir := t.TempDir()
	path := writeWorkflow(t, dir, "bad.yaml", strings.Replace(validSingle, "version: 1.0.0", "version: 1.0.0\n  oops: 1", 1))
	if _, err := LoadFile(path); err == nil {
		t.Fatal("unknown field must be rejected")
	}
}

func TestDuplicateStepIDRejected(t *testing.T) {
	dir := t.TempDir()
	body := validSingle + `
    - id: discovery
      name: Again
      department: product
      deliverable:
        kind: brief
        format: markdown
      approval:
        required: true
      exitCriteria:
        - done
`
	path := writeWorkflow(t, dir, "dup.yaml", body)
	decl, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	if err := Validate(decl); err == nil || !strings.Contains(err.Error(), "duplicate step id") {
		t.Fatalf("duplicate step id must be refused, got %v", err)
	}
}

func TestUnknownDependencyRejected(t *testing.T) {
	dir := t.TempDir()
	body := validSingle + `
    - id: design
      name: Design
      department: design
      dependsOn: [ghost]
      deliverable:
        kind: design-direction
        format: markdown
      approval:
        required: true
      exitCriteria:
        - design done
`
	path := writeWorkflow(t, dir, "dep.yaml", body)
	decl, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	if err := Validate(decl); err == nil || !strings.Contains(err.Error(), "unknown or later step") {
		t.Fatalf("unknown dependency must be refused, got %v", err)
	}
}

func TestUpstreamWithoutProducerRejected(t *testing.T) {
	dir := t.TempDir()
	body := validSingle + `
    - id: design
      name: Design
      department: design
      deliverable:
        kind: design-direction
        format: markdown
      approval:
        required: true
      upstream: [specification]
      exitCriteria:
        - design done
`
	writeWorkflow(t, dir, "upstream.yaml", body)
	// Upstream producers are verified on the fully assembled workflow, not
	// per file (a composed block may consume an earlier block's output).
	reg := NewRegistry("", dir)
	if _, err := reg.Resolve("product-discovery"); err == nil || !strings.Contains(err.Error(), "no earlier producer") {
		t.Fatalf("upstream without producer must be refused, got %v", err)
	}
}

func TestTooManyStepsRejected(t *testing.T) {
	dir := t.TempDir()
	var b strings.Builder
	b.WriteString("apiVersion: fbelix.dev/v1\nkind: Workflow\nmetadata:\n  id: big\n  name: Big\n  version: 1.0.0\nspec:\n  steps:\n")
	for i := 0; i < MaxSteps+1; i++ {
		b.WriteString("    - id: step-")
		b.WriteString(string(rune('a' + i%26)))
		b.WriteString("\n      name: S\n      department: product\n      deliverable:\n        kind: brief\n        format: markdown\n      approval:\n        required: true\n      exitCriteria:\n        - done\n")
	}
	path := writeWorkflow(t, dir, "big.yaml", b.String())
	decl, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	if err := Validate(decl); err == nil || !strings.Contains(err.Error(), "max") {
		t.Fatalf("too many steps must be refused, got %v", err)
	}
}

func TestFileTooLargeRejected(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "huge.yaml")
	big := make([]byte, MaxFileSize+1)
	for i := range big {
		big[i] = 'a'
	}
	if err := os.WriteFile(path, big, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(path); err == nil || !strings.Contains(err.Error(), "budget") {
		t.Fatalf("oversized file must be refused, got %v", err)
	}
}

func TestSymlinkDefinitionRejected(t *testing.T) {
	dir := t.TempDir()
	target := writeWorkflow(t, dir, "real.yaml", validSingle)
	link := filepath.Join(dir, "link.yaml")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	reg := NewRegistry("", dir)
	for _, e := range reg.Discover() {
		if e.Path == link {
			if e.Err == nil {
				t.Fatal("a symlinked definition must be reported invalid")
			}
			return
		}
	}
	t.Fatal("the symlinked definition was not discovered")
}

func TestComposeOrderAndConflict(t *testing.T) {
	dir := t.TempDir()
	writeWorkflow(t, dir, "a.yaml", validSingle)
	writeWorkflow(t, dir, "b.yaml", validSecond)
	composed := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: lifecycle
  name: Lifecycle
  version: 1.0.0
spec:
  compose:
    - workflow: product-discovery
      version: 1.0.0
    - workflow: product-design
      version: 1.0.0
`
	writeWorkflow(t, dir, "lifecycle.yaml", composed)
	reg := NewRegistry("", dir)

	def, err := reg.Resolve("lifecycle")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(def.Steps) != 2 || def.Steps[0].State != "discovery" || def.Steps[1].State != "design" {
		t.Fatalf("composed steps = %+v", def.Steps)
	}
	// The first step of the second block depends on the last step of the
	// first block: declaration order is preserved.
	if got := def.Steps[1].DependsOn; len(got) != 1 || got[0] != "discovery" {
		t.Errorf("compose dependency linking = %v", got)
	}

	// A conflicting composed workflow (same step id) is refused.
	conflict := strings.Replace(composed, "id: lifecycle", "id: conflict", 1)
	conflict = strings.Replace(conflict, "workflow: product-design", "workflow: product-discovery", 1)
	writeWorkflow(t, dir, "conflict.yaml", conflict)
	if _, err := reg.Resolve("conflict"); err == nil || !strings.Contains(err.Error(), "duplicate step id") {
		t.Fatalf("conflicting composition must be refused, got %v", err)
	}
}

// TestComposeNamespaceAllowsSharedStepIDs proves two blocks that both declare
// the same step id can be composed side by side when one block is namespaced.
func TestComposeNamespaceAllowsSharedStepIDs(t *testing.T) {
	dir := t.TempDir()
	// Both blocks declare a "research" step; without a namespace that is a
	// collision. With a namespace on the second block they compose.
	researchA := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: block-a
  name: Block A
  version: 1.0.0
spec:
  steps:
    - id: research
      name: Research A
      department: product
      deliverable:
        kind: brief-a
        format: markdown
      approval:
        required: true
      exitCriteria:
        - a done
`
	researchB := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: block-b
  name: Block B
  version: 1.0.0
spec:
  steps:
    - id: research
      name: Research B
      department: design
      deliverable:
        kind: brief-b
        format: markdown
      approval:
        required: true
      exitCriteria:
        - b done
`
	writeWorkflow(t, dir, "a.yaml", researchA)
	writeWorkflow(t, dir, "b.yaml", researchB)

	plain := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: plain
  name: Plain
  version: 1.0.0
spec:
  compose:
    - workflow: block-a
    - workflow: block-b
`
	writeWorkflow(t, dir, "plain.yaml", plain)
	reg := NewRegistry("", dir)
	if _, err := reg.Resolve("plain"); err == nil || !strings.Contains(err.Error(), "duplicate step id") {
		t.Fatalf("shared step id without a namespace must be refused, got %v", err)
	}

	namespaced := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: namespaced
  name: Namespaced
  version: 1.0.0
spec:
  compose:
    - workflow: block-a
    - workflow: block-b
      namespace: design
`
	writeWorkflow(t, dir, "namespaced.yaml", namespaced)
	def, err := reg.Resolve("namespaced")
	if err != nil {
		t.Fatalf("namespaced composition must resolve, got %v", err)
	}
	if len(def.Steps) != 2 || def.Steps[0].State != "research" || def.Steps[1].State != "design-research" {
		t.Fatalf("namespaced steps = %+v", def.Steps)
	}
	// The chaining dependency must reference the namespaced id.
	if got := def.Steps[1].DependsOn; len(got) != 1 || got[0] != "research" {
		t.Errorf("compose dependency linking = %v", got)
	}
}

// TestComposeNamespaceRewritesInternalDependencies proves a namespaced block
// keeps its own multi-step ordering: intra-block DependsOn is rewritten.
func TestComposeNamespaceRewritesInternalDependencies(t *testing.T) {
	dir := t.TempDir()
	twoSteps := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: two-step
  name: Two Step
  version: 1.0.0
spec:
  steps:
    - id: first
      name: First
      department: product
      deliverable:
        kind: brief
        format: markdown
      exitCriteria:
        - first done
    - id: second
      name: Second
      department: design
      deliverable:
        kind: design
        format: markdown
      dependsOn: [first]
      exitCriteria:
        - second done
`
	writeWorkflow(t, dir, "two.yaml", twoSteps)
	composed := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: composed-two
  name: Composed Two
  version: 1.0.0
spec:
  compose:
    - workflow: two-step
      namespace: alpha
`
	writeWorkflow(t, dir, "composed.yaml", composed)
	reg := NewRegistry("", dir)
	def, err := reg.Resolve("composed-two")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(def.Steps) != 2 || def.Steps[0].State != "alpha-first" || def.Steps[1].State != "alpha-second" {
		t.Fatalf("steps = %+v", def.Steps)
	}
	if got := def.Steps[1].DependsOn; len(got) != 1 || got[0] != "alpha-first" {
		t.Errorf("intra-block dependency must be namespaced, got %v", got)
	}
}

// TestComposePreservesBlockGate proves a gate declared inside a composed
// block survives composition: the assembling workflow cannot drop it.
func TestComposePreservesBlockGate(t *testing.T) {
	dir := t.TempDir()
	gated := strings.Replace(validSingle, "id: product-discovery", "id: gated-block", 1)
	writeWorkflow(t, dir, "gated.yaml", gated)
	plain := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: plain-block
  name: Plain Block
  version: 1.0.0
spec:
  steps:
    - id: plain
      name: Plain
      department: operations
      deliverable:
        kind: notes
        format: markdown
      exitCriteria:
        - notes captured
`
	writeWorkflow(t, dir, "plain.yaml", plain)
	composed := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: composed-gates
  name: Composed Gates
  version: 1.0.0
spec:
  compose:
    - workflow: gated-block
    - workflow: plain-block
`
	writeWorkflow(t, dir, "composed.yaml", composed)
	def, err := NewRegistry("", dir).Resolve("composed-gates")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(def.Steps) != 2 {
		t.Fatalf("steps = %+v", def.Steps)
	}
	if !def.Steps[0].RequireApproval {
		t.Errorf("the block's human gate must survive composition")
	}
	if def.Steps[1].RequireApproval {
		t.Errorf("the plain block must stay ungated")
	}
}

// TestComposeInvalidNamespaceRefused proves a namespace that could produce
// an invalid step id is rejected by validation.
func TestComposeInvalidNamespaceRefused(t *testing.T) {
	body := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: bad-namespace
  name: Bad Namespace
  version: 1.0.0
spec:
  compose:
    - workflow: product-discovery
      namespace: Bad_NS
`
	decl, err := Parse([]byte(body))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := Validate(decl); err == nil || !strings.Contains(err.Error(), "namespace") {
		t.Fatalf("invalid namespace must be refused, got %v", err)
	}
}

// TestYmlExtensionDiscovered proves .yml files belong to the library too.
func TestYmlExtensionDiscovered(t *testing.T) {
	dir := t.TempDir()
	writeWorkflow(t, dir, "short.yml", validSingle)
	reg := NewRegistry("", dir)
	def, err := reg.Resolve("product-discovery")
	if err != nil {
		t.Fatalf("a .yml definition must be discovered: %v", err)
	}
	if def.Source != SourceProject {
		t.Fatalf("source = %q", def.Source)
	}
}

// TestDuplicateIDVersionInOneDirRefused proves two files in the same library
// that declare the same id and version are ambiguous, never picked silently.
func TestDuplicateIDVersionInOneDirRefused(t *testing.T) {
	dir := t.TempDir()
	writeWorkflow(t, dir, "one.yaml", validSingle)
	writeWorkflow(t, dir, "two.yaml", validSingle)
	reg := NewRegistry("", dir)
	if _, err := reg.Resolve("product-discovery"); err == nil || !strings.Contains(err.Error(), "multiple sources") {
		t.Fatalf("duplicate id+version in one library must be refused, got %v", err)
	}
}

// TestDifferentVersionsAcrossSourcesRefused proves an unpinned reference never
// silently lets one library shadow another with a different version.
func TestDifferentVersionsAcrossSourcesRefused(t *testing.T) {
	userDir := t.TempDir()
	projDir := t.TempDir()
	writeWorkflow(t, userDir, "u.yaml", strings.Replace(validSingle, "version: 1.0.0", "version: 1.0.0", 1))
	writeWorkflow(t, projDir, "p.yaml", strings.Replace(validSingle, "version: 1.0.0", "version: 2.0.0", 1))
	reg := NewRegistry(userDir, projDir)
	if _, err := reg.Resolve("product-discovery"); err == nil || !strings.Contains(err.Error(), "different versions") {
		t.Fatalf("different versions across sources must be refused, got %v", err)
	}
	// Pinning a version resolves deterministically.
	def, err := reg.Resolve("product-discovery@2.0.0")
	if err != nil {
		t.Fatalf("pinned version must resolve: %v", err)
	}
	if def.Version != "2.0.0" || def.Source != SourceProject {
		t.Fatalf("resolved %s@%s", def.Source, def.Version)
	}
}

// TestCompileDeclarationChecksUpstream proves the file-validation path used by
// `workflow validate` rejects unproduced upstream references.
func TestCompileDeclarationChecksUpstream(t *testing.T) {
	body := validSingle + `
    - id: design
      name: Design
      department: design
      deliverable:
        kind: design-direction
        format: markdown
      approval:
        required: true
      upstream: [specification]
      exitCriteria:
        - design done
`
	decl, err := Parse([]byte(body))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := Validate(decl); err != nil {
		t.Fatalf("schema must be valid: %v", err)
	}
	if _, err := CompileDeclaration(decl, nil); err == nil || !strings.Contains(err.Error(), "no earlier producer") {
		t.Fatalf("CompileDeclaration must check upstream producers, got %v", err)
	}
}

func TestComposeCycleRejected(t *testing.T) {
	dir := t.TempDir()
	self := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: loop
  name: Loop
  version: 1.0.0
spec:
  compose:
    - workflow: loop
      version: 1.0.0
`
	writeWorkflow(t, dir, "loop.yaml", self)
	reg := NewRegistry("", dir)
	if _, err := reg.Resolve("loop"); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("composition cycle must be refused, got %v", err)
	}
}

func TestAmbiguousSourceRefused(t *testing.T) {
	userDir := t.TempDir()
	projDir := t.TempDir()
	writeWorkflow(t, userDir, "a.yaml", validSingle)
	writeWorkflow(t, projDir, "a.yaml", validSingle)
	reg := NewRegistry(userDir, projDir)
	if _, err := reg.Resolve("product-discovery"); err == nil || !strings.Contains(err.Error(), "multiple sources") {
		t.Fatalf("ambiguous definitions must be refused, got %v", err)
	}
	// An explicit source disambiguates deterministically.
	def, err := reg.ResolveFrom("product-discovery", SourceProject)
	if err != nil {
		t.Fatalf("ResolveFrom(project): %v", err)
	}
	if def.Source != SourceProject {
		t.Fatalf("source = %q", def.Source)
	}
}

func TestLatestVersionSelected(t *testing.T) {
	dir := t.TempDir()
	older := strings.Replace(validSingle, "version: 1.0.0", "version: 1.1.0", 1)
	newer := strings.Replace(validSingle, "version: 1.0.0", "version: 1.10.0", 1)
	writeWorkflow(t, dir, "old.yaml", older)
	writeWorkflow(t, dir, "new.yaml", newer)
	reg := NewRegistry("", dir)
	def, err := reg.Resolve("product-discovery")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if def.Version != "1.10.0" {
		t.Fatalf("latest version = %q, want 1.10.0", def.Version)
	}
}

func TestBuiltinWorkflowDiscovered(t *testing.T) {
	reg := NewRegistry("", "")
	def, err := reg.Resolve("discovery-to-architecture")
	if err != nil {
		t.Fatalf("Resolve builtin: %v", err)
	}
	if def.Source != SourceBuiltin {
		t.Fatalf("source = %q", def.Source)
	}
	if len(def.Steps) != 4 {
		t.Fatalf("builtin steps = %d, want 4", len(def.Steps))
	}
	// The declarative builtin must match the historical Go slice so new
	// runs are byte-compatible with v0.4 behavior.
	want := workflow.DiscoveryToArchitecture()
	if len(want.Steps) != len(def.Steps) {
		t.Fatalf("step count mismatch: %d vs %d", len(want.Steps), len(def.Steps))
	}
	for i := range want.Steps {
		w := want.Steps[i]
		g := def.Steps[i]
		if w.State != g.State || w.Department != g.Department || w.Deliverable != g.Deliverable ||
			w.Skill != g.Skill || w.RequireApproval != g.RequireApproval {
			t.Errorf("step %d differs from the Go adapter: %+v vs %+v", i, g, w)
		}
		if strings.Join(w.Upstream, ",") != strings.Join(g.Upstream, ",") {
			t.Errorf("step %d upstream = %v, want %v", i, g.Upstream, w.Upstream)
		}
	}
}

func TestApprovalCategoryValidatedAndPreserved(t *testing.T) {
	body := `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: shipment
  name: Shipment
  version: 1.0.0
spec:
  steps:
    - id: ship-it
      name: Ship It
      department: engineering
      deliverable:
        kind: release-notes
        format: markdown
      approval:
        required: false
        category: deployment
      exitCriteria:
        - release notes captured
      checks:
        - type: artifact_exists
          criterion: release notes captured
`
	dir := t.TempDir()
	path := writeWorkflow(t, dir, "shipment.yaml", body)
	decl, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	def, err := Compile(decl, nil)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if got := def.Steps[0].ApprovalCategory; got != "deployment" {
		t.Fatalf("approval category = %q, want deployment", got)
	}

	bad := strings.Replace(body, "category: deployment", "category: deploy", 1)
	invalid, err := Parse([]byte(bad))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := Validate(invalid); err == nil || !strings.Contains(err.Error(), "approval.category") {
		t.Fatalf("an unknown approval category must be refused, got %v", err)
	}

	// The explicit category follows a composed block when it is
	// namespaced, so composition cannot drop the protected action.
	writeWorkflow(t, dir, "wrapper.yaml", `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: wrapper
  name: Wrapper
  version: 1.0.0
spec:
  compose:
    - workflow: shipment
      namespace: prod
`)
	reg := NewRegistry("", dir)
	composed, err := reg.Resolve("wrapper")
	if err != nil {
		t.Fatalf("Resolve composed: %v", err)
	}
	if got := composed.Steps[0].ApprovalCategory; got != "deployment" {
		t.Fatalf("namespaced approval category = %q, want deployment", got)
	}
}

func TestComposeInheritsGoalRequirement(t *testing.T) {
	dir := t.TempDir()
	writeWorkflow(t, dir, "goal-block.yaml", `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: goal-block
  name: Goal Block
  version: 1.0.0
spec:
  inputs:
    - name: goal
      type: string
      required: true
  steps:
    - id: work
      name: Work
      department: executive
      deliverable:
        kind: brief
        format: markdown
      exitCriteria:
        - brief captured
      checks:
        - type: artifact_exists
          criterion: brief captured
`)
	writeWorkflow(t, dir, "goal-wrapper.yaml", `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: goal-wrapper
  name: Goal Wrapper
  version: 1.0.0
spec:
  compose:
    - workflow: goal-block
`)
	reg := NewRegistry("", dir)
	def, err := reg.Resolve("goal-wrapper")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !def.RequiresGoal {
		t.Fatal("a composed workflow must inherit the goal requirement of its block")
	}
}

func TestSemverComparisonDoesNotOverflow(t *testing.T) {
	if got := compareSemver("999999999.0.0", "2.0.0"); got <= 0 {
		t.Fatalf("compareSemver = %d, want > 0", got)
	}
	if got := compareSemver("000000001.0.0", "1.0.0"); got != 0 {
		t.Fatalf("compareSemver with leading zeros = %d, want 0", got)
	}
	huge := strings.Repeat("9", 200) + ".0.0"
	if got := compareSemver(huge, "9.0.0"); got <= 0 {
		t.Fatalf("compareSemver with a huge component = %d, want > 0", got)
	}
}

func TestFieldBoundsRejected(t *testing.T) {
	long := strings.Repeat("x", MaxNameLength+1)
	body := strings.Replace(validSingle, "name: Discovery", "name: "+long, 1)
	decl, err := Parse([]byte(body))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := Validate(decl); err == nil || !strings.Contains(err.Error(), "name exceeds") {
		t.Fatalf("an oversized step name must be refused, got %v", err)
	}

	longCriterion := strings.Repeat("y", MaxCriterionLength+1)
	body = strings.Replace(validSingle, "opportunity brief captured", longCriterion, 1)
	body = strings.Replace(body, "criterion: opportunity brief captured", "criterion: "+longCriterion, 1)
	decl, err = Parse([]byte(body))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := Validate(decl); err == nil || !strings.Contains(err.Error(), "exit criterion exceeds") {
		t.Fatalf("an oversized exit criterion must be refused, got %v", err)
	}
}

func TestComposeReferenceMustBeAPlainID(t *testing.T) {
	dir := t.TempDir()
	writeWorkflow(t, dir, "evil.yaml", `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: evil-wrapper
  name: Evil Wrapper
  version: 1.0.0
spec:
  compose:
    - workflow: ../../etc/passwd
`)
	reg := NewRegistry("", dir)
	if _, err := reg.Resolve("evil-wrapper"); err == nil || !strings.Contains(err.Error(), "must match") {
		t.Fatalf("a path-like compose reference must be refused, got %v", err)
	}
}

func TestComposePropagatesUntrusted(t *testing.T) {
	userDir := t.TempDir()
	projDir := t.TempDir()
	writeWorkflow(t, userDir, "block.yaml", validSingle)
	writeWorkflow(t, projDir, "wrapper.yaml", `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: wrapper
  name: Wrapper
  version: 1.0.0
spec:
  compose:
    - workflow: product-discovery
      source: user
`)
	reg := NewRegistry(userDir, projDir)
	def, err := reg.Resolve("wrapper")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !def.Untrusted {
		t.Fatal("a project wrapper composing a user block must stay untrusted")
	}

	builtin, err := NewRegistry("", "").Resolve("discovery-to-architecture")
	if err != nil {
		t.Fatalf("Resolve builtin: %v", err)
	}
	if builtin.Untrusted {
		t.Fatal("a fully built-in definition must not be untrusted")
	}
}

func TestWorldWritableDefinitionRefused(t *testing.T) {
	dir := t.TempDir()
	path := writeWorkflow(t, dir, "loose.yaml", validSingle)
	if err := os.Chmod(path, 0o666); err != nil {
		t.Skipf("cannot change file mode: %v", err)
	}
	entries := NewRegistry("", dir).Discover()
	want := len(NewRegistry("", "").Discover()) + 1 // the embedded built-ins plus the one project file
	if len(entries) != want {
		t.Fatalf("entries = %d, want %d", len(entries), want)
	}
	var loose *Entry
	for i := range entries {
		if entries[i].Source == SourceProject {
			loose = &entries[i]
		}
	}
	if loose == nil {
		t.Fatal("the project definition was not discovered")
	}
	if loose.Err == nil || !strings.Contains(loose.Err.Error(), "world-writable") {
		t.Fatalf("a world-writable definition must be refused, got %v", loose.Err)
	}
	// The file is still refused when addressed directly by Lookup, so the
	// check is not a list-only filter.
	if _, err := NewRegistry("", dir).Lookup("product-discovery", ""); err == nil {
		t.Fatal("Lookup must refuse a world-writable definition")
	}
}

func TestResolutionIsMemoizedAndDeterministic(t *testing.T) {
	dir := t.TempDir()
	writeWorkflow(t, dir, "block.yaml", validSingle)
	writeWorkflow(t, dir, "wrap.yaml", `apiVersion: fbelix.dev/v1
kind: Workflow
metadata:
  id: wrapper
  name: Wrapper
  version: 1.0.0
spec:
  compose:
    - workflow: product-discovery
      namespace: one
    - workflow: product-discovery
      namespace: two
`)
	reg := NewRegistry("", dir)
	first, err := reg.Resolve("wrapper")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	second, err := reg.Resolve("wrapper")
	if err != nil {
		t.Fatalf("Resolve again: %v", err)
	}
	if len(first.Steps) != len(second.Steps) {
		t.Fatalf("resolutions disagree: %d vs %d steps", len(first.Steps), len(second.Steps))
	}
	for i := range first.Steps {
		if first.Steps[i].State != second.Steps[i].State {
			t.Fatalf("step %d differs across resolutions: %q vs %q", i, first.Steps[i].State, second.Steps[i].State)
		}
	}
	// A shared block composed twice is namespaced per block, not merged.
	if len(first.Steps) != 2 || first.Steps[0].State == first.Steps[1].State {
		t.Fatalf("memoized composition produced %v", first.Steps)
	}
}
