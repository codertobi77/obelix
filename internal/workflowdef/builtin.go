package workflowdef

import (
	"embed"
	"strings"
)

// The built-in workflows are shipped as declarative YAML: they are the
// reference both for the compiled engine runs (v0.4 slice) and as dogfood
// for the declaration format.
//
//go:embed builtin/*.yaml
var builtinFS embed.FS

// builtins returns the embedded definition files by file name.
func builtins() map[string][]byte {
	out := map[string][]byte{}
	entries, err := builtinFS.ReadDir("builtin")
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() || !isYAMLName(e.Name()) {
			continue
		}
		data, err := builtinFS.ReadFile("builtin/" + e.Name())
		if err != nil {
			continue
		}
		out[e.Name()] = data
	}
	return out
}

func isYAMLName(name string) bool {
	return strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml")
}
