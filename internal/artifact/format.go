package artifact

import (
	"bytes"
	"encoding/json"
	"path"
	"strings"
)

// Format is the physical representation of an artifact. The historical
// Markdown default is preserved; JSON, text, diffs and binary blobs are
// recorded with their own extension and MIME type.
type Format string

// Supported artifact formats.
const (
	Markdown Format = "markdown"
	JSON     Format = "json"
	Text     Format = "text"
	Diff     Format = "diff"
	Binary   Format = "binary"
)

// DefaultFormat is used for artifacts saved by the historical API.
const DefaultFormat = Markdown

// ParseFormat normalizes a declared format. An unknown or empty value falls
// back to Markdown so historical declarations keep working.
func ParseFormat(value string) Format {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case string(JSON):
		return JSON
	case string(Text), "plain", "txt":
		return Text
	case string(Diff), "patch":
		return Diff
	case string(Binary), "bin":
		return Binary
	default:
		return Markdown
	}
}

// Extension is the file extension, including the dot.
func (f Format) Extension() string {
	switch f {
	case JSON:
		return ".json"
	case Text:
		return ".txt"
	case Diff:
		return ".diff"
	case Binary:
		return ".bin"
	default:
		return ".md"
	}
}

// MIME returns the media type recorded with the artifact.
func (f Format) MIME() string {
	switch f {
	case JSON:
		return "application/json"
	case Text:
		return "text/plain; charset=utf-8"
	case Diff:
		return "text/x-diff; charset=utf-8"
	case Binary:
		return "application/octet-stream"
	default:
		return "text/markdown; charset=utf-8"
	}
}

// DetectFormat inspects content when no format is declared: JSON is
// recognized only when it actually parses, and a content with NUL bytes is
// binary. A confident detection is never guessed from a single brace.
func DetectFormat(content []byte, declared Format) Format {
	if declared != "" && declared != DefaultFormat {
		return declared
	}
	if bytes.IndexByte(content, 0) >= 0 {
		return Binary
	}
	trimmed := bytes.TrimSpace(content)
	if len(trimmed) > 1 && (trimmed[0] == '{' || trimmed[0] == '[') {
		var probe any
		if json.Unmarshal(trimmed, &probe) == nil {
			return JSON
		}
	}
	if declared != "" {
		return declared
	}
	return DefaultFormat
}

// baseName returns the file base name for a kind, refusing anything that
// could traverse a directory.
func baseName(kind string) (string, bool) {
	if kind == "" || kind != path.Base(kind) || strings.Contains(kind, "..") || strings.ContainsAny(kind, `/\`) {
		return "", false
	}
	return kind, true
}
