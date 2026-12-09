// Package secret resolves references to secrets kept outside the model
// file and keeps their values out of anything that is written down.
//
// A reference is a string of the form env://NAME or file://path.
package secret

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
)

// Lookup returns the value behind a reference. The second result is false
// when s is not a reference, and s is returned unchanged.
func Lookup(s string) (string, bool, error) {
	switch {
	case strings.HasPrefix(s, "env://"):
		name := strings.TrimPrefix(s, "env://")
		v, ok := os.LookupEnv(name)
		if !ok || v == "" {
			return "", true, fmt.Errorf("environment variable %s is not set", name)
		}
		return v, true, nil
	case strings.HasPrefix(s, "file://"):
		path := strings.TrimPrefix(s, "file://")
		data, err := os.ReadFile(path)
		if err != nil {
			return "", true, fmt.Errorf("secret file: %w", err)
		}
		v := strings.TrimRight(string(data), "\r\n")
		if v == "" {
			return "", true, fmt.Errorf("secret file %s is empty", path)
		}
		return v, true, nil
	}
	return s, false, nil
}

// Scrubber resolves references and remembers the values, so that they can
// be removed from text before it is logged or journaled. The zero value is
// ready to use and safe for concurrent use.
type Scrubber struct {
	mu     sync.Mutex
	values map[string]bool
}

// Resolve returns a copy of opts with every reference replaced by its value.
func (s *Scrubber) Resolve(opts map[string]any) (map[string]any, error) {
	out, err := s.resolve(opts)
	if err != nil {
		return nil, err
	}
	resolved, _ := out.(map[string]any)
	return resolved, nil
}

func (s *Scrubber) resolve(v any) (any, error) {
	switch v := v.(type) {
	case string:
		value, isRef, err := Lookup(v)
		if err != nil {
			return nil, err
		}
		if isRef {
			s.mu.Lock()
			if s.values == nil {
				s.values = map[string]bool{}
			}
			s.values[value] = true
			s.mu.Unlock()
		}
		return value, nil
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			r, err := s.resolve(item)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", k, err)
			}
			out[k] = r
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			r, err := s.resolve(item)
			if err != nil {
				return nil, err
			}
			out[i] = r
		}
		return out, nil
	}
	return v, nil
}

// Scrub replaces every resolved value found in text with ***.
func (s *Scrubber) Scrub(text string) string {
	s.mu.Lock()
	values := make([]string, 0, len(s.values))
	for v := range s.values {
		values = append(values, v)
	}
	s.mu.Unlock()
	sort.Slice(values, func(i, j int) bool { return len(values[i]) > len(values[j]) })
	for _, v := range values {
		text = strings.ReplaceAll(text, v, "***")
	}
	return text
}
