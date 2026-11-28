// Package configs embeds the default configuration shipped with Obelix.
package configs

import _ "embed"

// Default is the default YAML configuration written by `obelix init`.
//
//go:embed default.yaml
var Default []byte
