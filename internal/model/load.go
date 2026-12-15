package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"

	"circadian/schema"
)

// Severity of a Problem.
type Severity string

// Severities.
const (
	Error   Severity = "error"
	Warning Severity = "warning"
)

// Problem is one finding from validation, tied to a place in the file.
// Line is 1-based and 0 when unknown. Path looks like
// nodes.gpu-box.depends_on[1].
type Problem struct {
	Severity Severity `json:"severity"`
	Line     int      `json:"line,omitempty"`
	Path     string   `json:"path,omitempty"`
	Message  string   `json:"message"`
}

// Error makes a Problem usable as an error.
func (p Problem) Error() string { return p.String() }

func (p Problem) String() string {
	where := p.Path
	if where == "" {
		where = "(document)"
	}
	if p.Line > 0 {
		return fmt.Sprintf("line %d: %s: %s: %s", p.Line, p.Severity, where, p.Message)
	}
	return fmt.Sprintf("%s: %s: %s", p.Severity, where, p.Message)
}

// HasErrors reports whether any problem is an error.
func HasErrors(ps []Problem) bool {
	for _, p := range ps {
		if p.Severity == Error {
			return true
		}
	}
	return false
}

// LoadFile reads and validates a model file. See Parse.
func LoadFile(path string) (*Model, []Problem, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	return Parse(data)
}

// Parse validates data against the schema and the cross-reference rules.
//
// The error is non-nil only when the input cannot be judged at all. Findings
// about the content are returned as problems, sorted by line. The model is
// nil when any problem is an error.
func Parse(data []byte) (*Model, []Problem, error) {
	file, err := parser.ParseBytes(data, 0)
	if err != nil {
		return nil, []Problem{yamlProblem(err)}, nil
	}
	if len(file.Docs) == 0 || file.Docs[0].Body == nil {
		return nil, []Problem{{Severity: Error, Message: "the file is empty"}}, nil
	}
	root := file.Docs[0].Body

	var raw any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, []Problem{yamlProblem(err)}, nil
	}
	problems, err := checkSchema(root, raw)
	if err != nil {
		return nil, nil, err
	}
	if len(problems) > 0 {
		sortProblems(problems)
		return nil, problems, nil
	}

	var m Model
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, []Problem{yamlProblem(err)}, nil
	}
	problems = checkReferences(root, &m)
	sortProblems(problems)
	if HasErrors(problems) {
		return nil, problems, nil
	}
	return &m, problems, nil
}

func yamlProblem(err error) Problem {
	var ye yaml.Error
	if errors.As(err, &ye) {
		p := Problem{Severity: Error, Message: ye.GetMessage()}
		if tok := ye.GetToken(); tok != nil && tok.Position != nil {
			p.Line = tok.Position.Line
		}
		return p
	}
	return Problem{Severity: Error, Message: err.Error()}
}

var compiled = sync.OnceValues(func() (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schema.JSON))
	if err != nil {
		return nil, fmt.Errorf("embedded schema: %w", err)
	}
	const url = "circadian.schema.json"
	c := jsonschema.NewCompiler()
	if err := c.AddResource(url, doc); err != nil {
		return nil, fmt.Errorf("embedded schema: %w", err)
	}
	s, err := c.Compile(url)
	if err != nil {
		return nil, fmt.Errorf("embedded schema: %w", err)
	}
	return s, nil
})

func checkSchema(root ast.Node, raw any) ([]Problem, error) {
	sch, err := compiled()
	if err != nil {
		return nil, err
	}
	buf, err := json.Marshal(raw)
	if err != nil {
		return []Problem{{Severity: Error, Message: "not representable as JSON: " + err.Error()}}, nil
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(buf))
	if err != nil {
		return nil, err
	}
	out := checkNames(root)
	err = sch.Validate(inst)
	if err == nil {
		return out, nil
	}
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return nil, err
	}
	printer := message.NewPrinter(language.English)
	seen := map[string]bool{}
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if _, ok := e.ErrorKind.(*kind.PropertyNames); ok {
			return
		}
		if len(e.Causes) > 0 {
			for _, c := range e.Causes {
				walk(c)
			}
			return
		}
		p := Problem{
			Severity: Error,
			Line:     lineOf(root, e.InstanceLocation...),
			Path:     pathString(e.InstanceLocation),
			Message:  e.ErrorKind.LocalizedString(printer),
		}
		if key := p.String(); !seen[key] {
			seen[key] = true
			out = append(out, p)
		}
	}
	walk(ve)
	return out, nil
}

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

func checkNames(root ast.Node) []Problem {
	var out []Problem
	for _, section := range []string{"power_groups", "nodes", "devices"} {
		m, _ := child(root, section)
		for _, entry := range entries(m) {
			name := entry.Key.GetToken().Value
			if len(name) > 63 || !nameRE.MatchString(name) {
				out = append(out, Problem{
					Severity: Error,
					Line:     line(entry.Key),
					Path:     section,
					Message:  fmt.Sprintf("name %q must be at most 63 lower-case letters, digits and hyphens, starting with a letter or digit", name),
				})
			}
		}
	}
	return out
}

func lineOf(root ast.Node, path ...string) int {
	n, at := root, line(root)
	for _, seg := range path {
		next, nextLine := child(n, seg)
		if next == nil {
			break
		}
		n, at = next, nextLine
	}
	return at
}

func child(n ast.Node, seg string) (ast.Node, int) {
	if seq, ok := n.(*ast.SequenceNode); ok {
		if i, err := strconv.Atoi(seg); err == nil && i >= 0 && i < len(seq.Values) {
			return seq.Values[i], line(seq.Values[i])
		}
		return nil, 0
	}
	for _, entry := range entries(n) {
		if entry.Key.GetToken().Value == seg {
			return entry.Value, line(entry.Key)
		}
	}
	return nil, 0
}

func entries(n ast.Node) []*ast.MappingValueNode {
	switch m := n.(type) {
	case *ast.MappingNode:
		return m.Values
	case *ast.MappingValueNode:
		return []*ast.MappingValueNode{m}
	}
	return nil
}

func line(n ast.Node) int {
	if n == nil {
		return 0
	}
	if tok := n.GetToken(); tok != nil && tok.Position != nil {
		return tok.Position.Line
	}
	return 0
}

func pathString(path []string) string {
	var b strings.Builder
	for _, seg := range path {
		if _, err := strconv.Atoi(seg); err == nil {
			b.WriteString("[" + seg + "]")
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('.')
		}
		b.WriteString(seg)
	}
	return b.String()
}

func sortProblems(ps []Problem) {
	sort.SliceStable(ps, func(i, j int) bool { return ps[i].Line < ps[j].Line })
}
