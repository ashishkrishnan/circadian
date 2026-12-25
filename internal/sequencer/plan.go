// Package sequencer turns a model into a shutdown or restore plan and runs
// it tier by tier.
package sequencer

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"circadian/internal/model"
)

// Kind is the direction of a run.
type Kind string

// Kinds.
const (
	Shutdown Kind = "shutdown"
	Restore  Kind = "restore"
)

// Plan is what a run will do. Tiers run in order; nodes inside a tier run
// in parallel. CutGroups are the power groups told to cut their outlets
// after a shutdown; a drill never has any. Settle is the wait before a
// restore starts; a drill does not wait, since mains never left.
type Plan struct {
	Kind      Kind          `json:"kind"`
	Tiers     [][]string    `json:"tiers"`
	CutGroups []string      `json:"cut_groups,omitempty"`
	Settle    time.Duration `json:"settle,omitempty"`
	Drill     bool          `json:"drill,omitempty"`
}

// Nodes returns every node of the plan, in tier order.
func (p Plan) Nodes() []string {
	var nodes []string
	for _, tier := range p.Tiers {
		nodes = append(nodes, tier...)
	}
	return nodes
}

// BuildOptions narrow a plan. Only limits it to the named nodes. Drill
// marks it as a drill, which removes the outlet cut.
type BuildOptions struct {
	Only  []string
	Drill bool
}

// Build derives a plan from a validated model.
func Build(m *model.Model, kind Kind, o BuildOptions) (Plan, error) {
	only, err := selection(m, kind, o.Only)
	if err != nil {
		return Plan{}, err
	}
	p := Plan{Kind: kind, Drill: o.Drill}
	switch kind {
	case Shutdown:
		p.Tiers = filter(m.Sequence.Shutdown.Order, only)
		if m.Sequence.Shutdown.Then == "cut_outlets" && !o.Drill {
			p.CutGroups = cutGroups(m, p.Tiers)
		}
	case Restore:
		if r := m.Sequence.Restore; r.Order.FromDependsOn {
			p.Tiers = filter(layers(m), only)
		} else {
			p.Tiers = filter(r.Order.Tiers, only)
		}
		if !o.Drill {
			p.Settle = time.Duration(m.Sequence.Restore.SettleSec) * time.Second
		}
	default:
		return Plan{}, fmt.Errorf("unknown plan kind %q", kind)
	}
	return p, nil
}

func selection(m *model.Model, kind Kind, only []string) (map[string]bool, error) {
	if len(only) == 0 {
		return nil, nil
	}
	set := map[string]bool{}
	for _, name := range only {
		if _, ok := m.Nodes[name]; !ok {
			return nil, fmt.Errorf("node %q is not defined", name)
		}
		set[name] = true
	}
	if kind != Shutdown {
		return set, nil
	}
	var left []string
	for _, name := range sortedNodes(m) {
		if set[name] {
			continue
		}
		for _, dep := range m.Nodes[name].DependsOn {
			if set[dep] {
				left = append(left, fmt.Sprintf("%s depends on %s", name, dep))
			}
		}
	}
	if len(left) > 0 {
		return nil, fmt.Errorf("shutting down only %s would pull a dependency from under a running node: %s",
			strings.Join(only, ", "), strings.Join(left, "; "))
	}
	return set, nil
}

func filter(tiers [][]string, only map[string]bool) [][]string {
	var out [][]string
	for _, tier := range tiers {
		var kept []string
		for _, name := range tier {
			if only == nil || only[name] {
				kept = append(kept, name)
			}
		}
		if len(kept) > 0 {
			out = append(out, kept)
		}
	}
	return out
}

func layers(m *model.Model) [][]string {
	depth := map[string]int{}
	var visit func(name string) int
	visit = func(name string) int {
		if d, ok := depth[name]; ok {
			return d
		}
		depth[name] = 0
		d := 0
		for _, dep := range m.Nodes[name].DependsOn {
			d = max(d, visit(dep)+1)
		}
		depth[name] = d
		return d
	}
	var out [][]string
	for _, name := range sortedNodes(m) {
		d := visit(name)
		for len(out) <= d {
			out = append(out, nil)
		}
		out[d] = append(out[d], name)
	}
	return out
}

func cutGroups(m *model.Model, tiers [][]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, tier := range tiers {
		for _, name := range tier {
			g := m.Nodes[name].PowerGroup
			if group, ok := m.PowerGroups[g]; ok && group.CanCutOutlets && !seen[g] {
				seen[g] = true
				out = append(out, g)
			}
		}
	}
	sort.Strings(out)
	return out
}

func sortedNodes(m *model.Model) []string {
	names := make([]string, 0, len(m.Nodes))
	for name := range m.Nodes {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
