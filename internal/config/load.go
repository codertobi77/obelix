package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"

	"gopkg.in/yaml.v3"
)

// DefaultGlobalPath returns the default global configuration path for the
// given home directory: <home>/.obelix/config.yaml.
func DefaultGlobalPath(home string) string {
	return filepath.Join(home, ".obelix", "config.yaml")
}

// Load builds the effective configuration by layering, in increasing
// precedence:
//
//  1. built-in defaults
//  2. the global configuration file
//  3. the project configuration file (nearest .obelix marker walking up
//     from cwd, whose directory holds a config.yaml)
//
// When globalPath is empty the default global path is used and a missing
// file is not an error. When a path is given explicitly (the --config
// flag), a missing or unreadable file fails loudly. YAML files are decoded
// with known-fields checking so typos fail loudly, and the result is
// validated as a whole. The returned slice lists the sources applied.
func Load(home, cwd, globalPath string) (*Config, []string, error) {
	explicit := globalPath != ""
	if !explicit {
		globalPath = DefaultGlobalPath(home)
	}
	cfg := Default()
	sources := []string{"built-in defaults"}

	apply := func(path string) error {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		dec := yaml.NewDecoder(bytes.NewReader(data))
		dec.KnownFields(true)
		if err := dec.Decode(cfg); err != nil {
			// An empty or comment-only document carries no configuration.
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("%s: %w", path, err)
		}
		sources = append(sources, path)
		return nil
	}

	st, err := os.Stat(globalPath)
	switch {
	case err == nil && !st.IsDir():
		if err := apply(globalPath); err != nil {
			return nil, nil, err
		}
		cfg.markVerificationOrigins("global")
	case err == nil:
		return nil, nil, fmt.Errorf("configuration path %s is a directory", globalPath)
	case os.IsNotExist(err):
		if explicit {
			return nil, nil, fmt.Errorf("configuration file not found: %s", globalPath)
		}
	default:
		return nil, nil, fmt.Errorf("read configuration %s: %w", globalPath, err)
	}
	if projectPath, ok := FindProjectConfig(cwd, home); ok {
		before := map[string]VerificationCommand{}
		for _, cmd := range cfg.Verification.Commands {
			before[cmd.Name] = cmd
		}
		if err := apply(projectPath); err != nil {
			return nil, nil, err
		}
		if cfg.verificationOrigins == nil {
			cfg.verificationOrigins = map[string]string{}
		}
		for _, cmd := range cfg.Verification.Commands {
			old, existed := before[cmd.Name]
			if !existed || !reflect.DeepEqual(old, cmd) {
				cfg.verificationOrigins[cmd.Name] = "project"
			}
		}
	}

	if err := cfg.Validate(); err != nil {
		return nil, sources, err
	}
	cfg.ExpandHome(home)
	return cfg, sources, nil
}

// FindProjectConfig walks up from dir looking for the nearest project root
// (a directory containing a .obelix marker) and returns the path of its
// config.yaml when the marker holds one. The global workspace marker
// (<home>/.obelix) is never treated as a project, and the walk stops at
// the home directory boundary so the global configuration can never be
// re-applied as a project layer.
func FindProjectConfig(dir, home string) (string, bool) {
	globalMarker := ""
	if home != "" {
		globalMarker = filepath.Join(home, ".obelix")
	}
	dir = filepath.Clean(dir)
	for {
		marker := filepath.Join(dir, ".obelix")
		if st, err := os.Stat(marker); err == nil && st.IsDir() {
			if marker == globalMarker {
				return "", false
			}
			p := filepath.Join(marker, "config.yaml")
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p, true
			}
			// The nearest project root is authoritative even without a
			// project config file: ancestor configurations do not apply.
			return "", false
		}
		if home != "" && dir == filepath.Clean(home) {
			return "", false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}
