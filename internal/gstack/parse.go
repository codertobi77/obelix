package gstack

import (
	"fmt"
	"os"
	"strings"

	"github.com/obelix-agency/obelix/internal/skill"
	"gopkg.in/yaml.v3"
)

// reservedKeys are frontmatter keys captured by the typed struct and never
// duplicated into Metadata.
var reservedKeys = []string{"name", "version", "description", "allowed-tools", "triggers"}

type frontmatter struct {
	Name         string   `yaml:"name"`
	Version      string   `yaml:"version"`
	Description  string   `yaml:"description"`
	AllowedTools []string `yaml:"allowed-tools"`
	Triggers     []string `yaml:"triggers"`
}

// ParseSkillMD reads one SKILL.md file and extracts its metadata. The
// file must start with a YAML frontmatter block delimited by --- lines
// containing at least a name and a description. The instruction body is
// left untouched: Obelix reads instructions, it does not interpret them.
func ParseSkillMD(path string) (*skill.Skill, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	raw := string(data)
	if !strings.HasPrefix(raw, "---") {
		return nil, fmt.Errorf("%s: missing YAML frontmatter", path)
	}
	body, ok := cutFrontmatter(raw[3:])
	if !ok {
		return nil, fmt.Errorf("%s: unterminated YAML frontmatter", path)
	}
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(body), &root); err != nil {
		return nil, fmt.Errorf("%s: invalid frontmatter: %w", path, err)
	}
	var fm frontmatter
	if len(root.Content) > 0 {
		if err := root.Content[0].Decode(&fm); err != nil {
			return nil, fmt.Errorf("%s: invalid frontmatter: %w", path, err)
		}
	}
	if strings.TrimSpace(fm.Name) == "" {
		return nil, fmt.Errorf("%s: frontmatter has no name", path)
	}
	if strings.TrimSpace(fm.Description) == "" {
		return nil, fmt.Errorf("%s: frontmatter has no description", path)
	}
	s := &skill.Skill{
		Name:        strings.TrimSpace(fm.Name),
		Version:     strings.TrimSpace(fm.Version),
		Description: strings.TrimSpace(fm.Description),
		Path:        path,
		Metadata:    map[string]string{},
	}
	if len(fm.AllowedTools) > 0 {
		s.Metadata["allowed-tools"] = strings.Join(fm.AllowedTools, ", ")
	}
	if len(fm.Triggers) > 0 {
		s.Metadata["triggers"] = strings.Join(fm.Triggers, ", ")
	}
	if len(root.Content) > 0 {
		mapping := root.Content[0]
		for i := 0; i+1 < len(mapping.Content); i += 2 {
			key, value := mapping.Content[i], mapping.Content[i+1]
			if isReservedKey(key.Value) || value.Kind != yaml.ScalarNode || value.Value == "" {
				continue
			}
			s.Metadata[key.Value] = value.Value
		}
	}
	return s, nil
}

func isReservedKey(k string) bool {
	for _, r := range reservedKeys {
		if k == r {
			return true
		}
	}
	return false
}

// cutFrontmatter splits the content after the opening "---" into the YAML
// body and everything following the closing "---" line.
func cutFrontmatter(rest string) (yamlBody string, ok bool) {
	for _, line := range strings.Split(rest, "\n") {
		trimmed := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if trimmed == "---" {
			return yamlBody, true
		}
		yamlBody += line + "\n"
	}
	return "", false
}
