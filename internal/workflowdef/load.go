package workflowdef

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"gopkg.in/yaml.v3"
)

// LoadFile reads one definition file. Definitions are untrusted data: the
// file size is bounded, unknown fields are rejected (strict decoding), and
// errors always name the file. The file is opened without following a
// symlink and re-checked on the open descriptor, so a path swapped between
// discovery and read cannot redirect the parser to another file.
func LoadFile(path string) (*Decl, error) {
	f, err := openNoFollow(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: workflow file must be a regular non-symlink file", path)
	}
	if info.Size() > MaxFileSize {
		return nil, fmt.Errorf("%s: file size %d exceeds the %d byte budget", path, info.Size(), MaxFileSize)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileSize+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	if len(data) > MaxFileSize {
		return nil, fmt.Errorf("%s: file exceeds the %d byte budget", path, MaxFileSize)
	}
	decl, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	decl.Source = path
	decl.Path = path
	return decl, nil
}

// Parse decodes a definition from raw bytes. Unknown fields are rejected
// (strict, documented policy: a typo must fail loudly, never silently
// reconfigure the agency).
func Parse(data []byte) (*Decl, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var d Decl
	if err := dec.Decode(&d); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("empty workflow file")
		}
		return nil, err
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, errors.New("multiple YAML documents are not supported")
		}
		return nil, err
	}
	return &d, nil
}
