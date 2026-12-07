package agent

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// envAllowlist lists the variables a child agent process may inherit from
// the ΦBelix environment. Everything else is dropped so that shell state,
// tokens and unrelated secrets are not leaked to external processes.
var envAllowlist = []string{
	"PATH",
	"HOME",
	"LANG",
	"LC_ALL",
	"TERM",
	"TMPDIR",
	"TZ",
	"USER",
	"SHELL",
	"PWD",
	"XDG_CONFIG_HOME",
	"XDG_DATA_HOME",
}

// reservedEnv lists the runtime-controlled variables. An agent
// specification may not declare them: values are inherited from the ΦBelix
// environment only, so a configuration cannot redirect PATH or HOME.
var reservedEnv = map[string]bool{
	"PATH": true, "HOME": true, "LANG": true, "LC_ALL": true,
	"TERM": true, "TMPDIR": true, "TZ": true, "USER": true,
	"SHELL": true, "PWD": true, "XDG_CONFIG_HOME": true,
	"XDG_DATA_HOME": true,
}

// sanitizedEnv builds the environment for a child process: the allowlisted
// parent variables followed by the explicit extra variables. Extra keys
// must be well-formed names and may not override the allowlist.
func sanitizedEnv(extra map[string]string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(envAllowlist)+len(extra))
	for _, k := range envAllowlist {
		if v, ok := os.LookupEnv(k); ok {
			out = append(out, k+"="+v)
			seen[k] = true
		}
	}
	keys := make([]string, 0, len(extra))
	for k := range extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if seen[k] || !validEnvKey(k) {
			continue
		}
		out = append(out, k+"="+extra[k])
	}
	return out
}

// ValidEnvName reports whether a name is a well-formed environment
// variable name.
func ValidEnvName(k string) bool { return validEnvKey(k) }

// ReservedEnvName reports whether a variable is controlled by the runtime
// and may not be declared by an agent configuration.
func ReservedEnvName(k string) bool { return reservedEnv[k] }

func validEnvKey(k string) bool {
	if k == "" || strings.ContainsAny(k, "=\n\r") {
		return false
	}
	for _, c := range k {
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '_':
		default:
			return false
		}
	}
	return true
}

func absPath(p string) (string, error) {
	if filepath.IsAbs(p) {
		return filepath.Clean(p), nil
	}
	return filepath.Abs(p)
}
