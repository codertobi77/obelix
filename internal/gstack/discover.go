package gstack

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/obelix-agency/obelix/internal/skill"
)

const maxScanDepth = 4

// skipDirs are directories that never contain skills; skipping them keeps
// discovery fast on large trees such as node_modules.
var skipDirs = map[string]bool{
	"node_modules": true,
	".git":         true,
	"bin":          true,
	"dist":         true,
	"build":        true,
	"target":       true,
	"coverage":     true,
}

// Provider discovers skills from one gstack installation.
type Provider struct {
	inst *Installation
}

// NewProvider returns a skill provider backed by the given installation.
func NewProvider(inst *Installation) *Provider { return &Provider{inst: inst} }

// Name implements skill.Provider.
func (p *Provider) Name() string { return "gstack" }

// Discover walks the installation tree (bounded depth), parses every
// SKILL.md found and reports unreadable files as issues instead of failing.
// Duplicate names across layouts (e.g. generated copies next to canonical
// sources) are deduplicated: the shallowest file wins and the others are
// kept as "variants" metadata.
func (p *Provider) Discover(_ context.Context) ([]skill.Skill, []skill.Issue, error) {
	if p.inst == nil {
		return nil, nil, fmt.Errorf("gstack provider has no installation")
	}
	paths := collectSkillFiles(p.inst.Root, 0, nil)
	byName := map[string]*skill.Skill{}
	variants := map[string][]string{}
	var skills []skill.Skill
	var issues []skill.Issue

	for _, path := range paths {
		s, err := ParseSkillMD(path)
		if err != nil {
			issues = append(issues, skill.Issue{Path: path, Reason: err.Error()})
			continue
		}
		s.Provider = p.Name()
		if existing, ok := byName[s.Name]; ok {
			if depthOf(path) < depthOf(existing.Path) {
				variants[s.Name] = append(variants[s.Name], existing.Path)
				byName[s.Name] = s
			} else {
				variants[s.Name] = append(variants[s.Name], s.Path)
			}
			continue
		}
		byName[s.Name] = s
	}

	for _, s := range byName {
		if v := variants[s.Name]; len(v) > 0 {
			s.Metadata["variants"] = strings.Join(v, ", ")
		}
		skills = append(skills, *s)
	}
	sort.Slice(skills, func(i, j int) bool { return skills[i].Name < skills[j].Name })
	sort.Slice(issues, func(i, j int) bool { return issues[i].Path < issues[j].Path })
	return skills, issues, nil
}

// collectSkillFiles lists SKILL.md paths under root up to maxScanDepth
// directory levels, in deterministic order.
func collectSkillFiles(root string, depth int, out []string) []string {
	entries := listDir(root)
	for _, e := range entries {
		if e.IsDir() {
			if skipDirs[e.Name()] || depth >= maxScanDepth {
				continue
			}
			out = collectSkillFiles(filepath.Join(root, e.Name()), depth+1, out)
			continue
		}
		if e.Name() == "SKILL.md" {
			out = append(out, filepath.Join(root, e.Name()))
		}
	}
	return out
}

func depthOf(path string) int { return strings.Count(filepath.Clean(path), string(filepath.Separator)) }
