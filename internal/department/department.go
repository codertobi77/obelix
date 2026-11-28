// Package department defines the six logical departments of the ΦBelix
// agency. Departments structure the work: tasks, workflows, skills and
// agents all reference a department. Business logic per department is
// deliberately out of scope for v0.1.
package department

// Department is one specialized part of the agency.
type Department struct {
	// ID is the stable machine identifier, e.g. "executive".
	ID string `json:"id"`
	// Name is the human-readable department name.
	Name string `json:"name"`
	// Summary lists the department's responsibilities.
	Summary string `json:"summary"`
	// Skills lists suggested gstack skill names. They are references
	// resolved dynamically against discovered skills, never a hardcoded
	// catalog: a missing skill is reported as such.
	Skills []string `json:"skills,omitempty"`
}

// All returns the six departments in their canonical order.
func All() []Department {
	return []Department{
		{
			ID:   "executive",
			Name: "Executive / Strategy",
			Summary: "Opportunity analysis, idea challenge, priority setting " +
				"and strategic arbitration.",
			Skills: []string{"office-hours", "spec"},
		},
		{
			ID:   "product",
			Name: "Product",
			Summary: "Specifications, user stories, acceptance criteria " +
				"and backlog management.",
			Skills: []string{"spec"},
		},
		{
			ID:   "design",
			Name: "Design",
			Summary: "UX/UI direction, design consultation " +
				"and interface review.",
			Skills: []string{"design-consultation", "design-review"},
		},
		{
			ID:   "engineering",
			Name: "Engineering",
			Summary: "Architecture, development, code review " +
				"and debugging.",
			Skills: []string{"investigate", "review"},
		},
		{
			ID:   "quality",
			Name: "Quality & Security",
			Summary: "QA, testing, security analysis " +
				"and quality gate verification.",
			Skills: []string{"qa", "cso", "health"},
		},
		{
			ID:   "operations",
			Name: "Operations & Delivery",
			Summary: "Release preparation, documentation, deployment " +
				"and retrospectives.",
			Skills: []string{"ship", "document-release", "retro"},
		},
	}
}

// Get returns the department with the given ID.
func Get(id string) (Department, bool) {
	for _, d := range All() {
		if d.ID == id {
			return d, true
		}
	}
	return Department{}, false
}
