package gstack

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/obelix-agency/obelix/internal/skill"
	"gopkg.in/yaml.v3"
)

// ErrMissingSkill is returned when a requested skill file does not exist.
var ErrMissingSkill = errors.New("skill file not found")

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
// left untouched: ΦBelix reads instructions, it does not interpret them.
func ParseSkillMD(path string) (*skill.Skill, error) {
	s, _, err := parseSkillFile(path)
	return s, err
}

// LoadSkill loads one skill by its SKILL.md path: the parsed metadata and
// the full instruction body (everything after the frontmatter). The body
// is what a compatible agent should receive as the skill's working method;
// ΦBelix transmits it, it never interprets or executes it. A missing file
// maps to ErrMissingSkill.
func LoadSkill(path string) (*skill.Skill, string, error) {
	if st, err := os.Stat(path); err != nil || st.IsDir() {
		return nil, "", fmt.Errorf("%w: %s", ErrMissingSkill, path)
	}
	return parseSkillFile(path)
}

// parseSkillFile splits the file into frontmatter and instruction body,
// decodes the metadata and returns both. The body is trimmed of leading
// and trailing blank lines only.
func parseSkillFile(path string) (*skill.Skill, string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("read %s: %w", path, err)
	}
	raw := string(data)
	if !strings.HasPrefix(raw, "---") {
		return nil, "", fmt.Errorf("%s: missing YAML frontmatter", path)
	}

	lines := strings.Split(raw[3:], "\n")
	var yamlLines, bodyLines []string
	closed := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if i > 0 && trimmed == "---" {
			bodyLines = lines[i+1:]
			closed = true
			break
		}
		yamlLines = append(yamlLines, line)
	}
	if !closed {
		return nil, "", fmt.Errorf("%s: unterminated YAML frontmatter", path)
	}

	var fm frontmatter
	if err := yaml.Unmarshal([]byte(strings.Join(yamlLines, "\n")), &fm); err != nil {
		return nil, "", fmt.Errorf("%s: invalid frontmatter: %w", path, err)
	}
	if strings.TrimSpace(fm.Name) == "" {
		return nil, "", fmt.Errorf("%s: frontmatter has no name", path)
	}
	if strings.TrimSpace(fm.Description) == "" {
		return nil, "", fmt.Errorf("%s: frontmatter has no description", path)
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

	// Scalar extra keys become metadata (rendered as raw YAML text, so
	// numbers and booleans keep their literal form).
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(strings.Join(yamlLines, "\n")), &root); err == nil && len(root.Content) > 0 {
		mapping := root.Content[0]
		for i := 0; i+1 < len(mapping.Content); i += 2 {
			key, value := mapping.Content[i], mapping.Content[i+1]
			if isReservedKey(key.Value) || value.Kind != yaml.ScalarNode || value.Value == "" {
				continue
			}
			s.Metadata[key.Value] = value.Value
		}
	}

	body := strings.TrimSpace(strings.Join(bodyLines, "\n"))
	return s, body, nil
}

func isReservedKey(k string) bool {
	for _, r := range reservedKeys {
		if k == r {
			return true
		}
	}
	return false
}
