package model

import (
	"bytes"
	"fmt"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/parser"
)

// Edit replaces the value at path in a model file and returns the new file.
// Comments, key order and blank lines elsewhere are kept. The path is a
// YAMLPath such as $.sequence.restore.settle_sec.
func Edit(data []byte, path string, value any) ([]byte, error) {
	file, err := parser.ParseBytes(data, parser.ParseComments)
	if err != nil {
		return nil, yamlProblem(err)
	}
	p, err := yaml.PathString(path)
	if err != nil {
		return nil, fmt.Errorf("path %s: %w", path, err)
	}
	if _, err := p.FilterFile(file); err != nil {
		return nil, fmt.Errorf("path %s: %w", path, err)
	}
	encoded, err := yaml.MarshalWithOptions(value, yaml.Flow(true))
	if err != nil {
		return nil, err
	}
	if err := p.ReplaceWithReader(file, bytes.NewReader(encoded)); err != nil {
		return nil, fmt.Errorf("path %s: %w", path, err)
	}
	return append(bytes.TrimRight([]byte(file.String()), "\n"), '\n'), nil
}
