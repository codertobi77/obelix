// Package skill defines the generic skill model of Obelix. Skills are
// instructions destined for a compatible external agent; they come from
// providers such as gstack and are never executed by Obelix itself.
package skill

import "context"

// Skill is one discovered capability: a name, a human description and the
// location of its instruction file.
type Skill struct {
	Name        string            `json:"name"`
	Version     string            `json:"version,omitempty"`
	Description string            `json:"description"`
	Path        string            `json:"path"`
	Provider    string            `json:"provider"`
	Metadata    map[string]string `json:"metadata,omitempty"`
}

// Issue describes a skill entry that could not be loaded. Discovery
// reports issues instead of failing so one broken file never hides the
// rest of an installation.
type Issue struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// Provider is a source of skills, such as a gstack installation.
type Provider interface {
	// Name returns the provider identifier, e.g. "gstack".
	Name() string
	// Discover lists the skills currently available from the provider.
	Discover(ctx context.Context) (skills []Skill, issues []Issue, err error)
}
