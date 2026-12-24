package model

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml/ast"
)

func checkReferences(root ast.Node, m *Model) []Problem {
	c := &checker{root: root, m: m}

	for _, name := range sortedKeys(m.Nodes) {
		node := m.Nodes[name]
		if node.PowerGroup != "" {
			if _, ok := m.PowerGroups[node.PowerGroup]; !ok {
				c.errorf([]string{"nodes", name, "power_group"}, "power group %q is not defined", node.PowerGroup)
			}
		}
		for i, dep := range node.DependsOn {
			path := []string{"nodes", name, "depends_on", strconv.Itoa(i)}
			switch _, ok := m.Nodes[dep]; {
			case dep == name:
				c.errorf(path, "a node cannot depend on itself")
			case !ok:
				c.errorf(path, "node %q is not defined", dep)
			}
		}
		if node.Shutdown != nil {
			c.device([]string{"nodes", name, "shutdown"}, node.Shutdown)
		}
		for i := range node.Wake {
			c.device([]string{"nodes", name, "wake", strconv.Itoa(i)}, &node.Wake[i])
		}
	}

	c.cycles()

	for _, name := range sortedKeys(m.Nodes) {
		if m.Nodes[name].WattsQuery != "" && (m.Observe == nil || m.Observe.Prometheus == "") {
			c.errorf([]string{"nodes", name, "watts_query"}, "a query needs observe.prometheus to say where to ask")
		}
	}
	if ctl := m.Controller; ctl != nil {
		if _, ok := m.PowerGroups[ctl.PowerGroup]; !ok {
			c.errorf([]string{"controller", "power_group"}, "power group %q is not defined", ctl.PowerGroup)
		}
		if ctl.WakeEveryMin > 0 && !ctl.SelfHalt {
			c.warnf([]string{"controller", "wake_every_min"}, "does nothing without self_halt")
		}
	}
	for _, name := range sortedKeys(m.PowerGroups) {
		sense := m.PowerGroups[name].Sense
		if sense == nil || sense.Adapter != "timer" {
			continue
		}
		path := []string{"power_groups", name, "sense", "follows"}
		follows, _ := sense.Options["follows"].(string)
		switch other, ok := m.PowerGroups[follows]; {
		case follows == name:
			c.errorf(path, "a power group cannot follow itself")
		case !ok:
			c.errorf(path, "power group %q is not defined", follows)
		case other.Sense == nil || other.Sense.Adapter == "timer":
			c.errorf(path, "power group %q has no sensor of its own to follow", follows)
		}
	}

	sd := m.Sequence.Shutdown
	c.tiers([]string{"sequence", "shutdown", "order"}, sd.Order, func(node, dep string, nodeTier, depTier int) string {
		if nodeTier >= depTier {
			return fmt.Sprintf("%q depends on %q, so it must shut down in an earlier tier than %q", node, dep, dep)
		}
		return ""
	})
	placed := map[string]bool{}
	for _, tier := range sd.Order {
		for _, n := range tier {
			placed[n] = true
		}
	}
	for _, name := range sortedKeys(m.Nodes) {
		if !placed[name] {
			c.warnf([]string{"nodes", name}, "node is not in sequence.shutdown.order, so it will not be shut down")
		}
	}
	if t := sd.Trigger; t != nil {
		if _, ok := m.PowerGroups[t.Group]; !ok {
			c.errorf([]string{"sequence", "shutdown", "trigger", "group"}, "power group %q is not defined", t.Group)
		}
	}
	if sd.Then == "cut_outlets" {
		any := false
		for _, g := range m.PowerGroups {
			any = any || g.CanCutOutlets
		}
		if !any {
			c.errorf([]string{"sequence", "shutdown", "then"}, "cut_outlets needs a power group with can_cut_outlets: true")
		}
	}

	if r := m.Sequence.Restore.Order; !r.FromDependsOn {
		c.tiers([]string{"sequence", "restore", "order"}, r.Tiers, func(node, dep string, nodeTier, depTier int) string {
			if nodeTier <= depTier {
				return fmt.Sprintf("%q depends on %q, so it must be restored in a later tier than %q", node, dep, dep)
			}
			return ""
		})
	}
	return c.problems
}

type checker struct {
	root     ast.Node
	m        *Model
	problems []Problem
}

func (c *checker) add(sev Severity, path []string, format string, args ...any) {
	c.problems = append(c.problems, Problem{
		Severity: sev,
		Line:     lineOf(c.root, path...),
		Path:     pathString(path),
		Message:  fmt.Sprintf(format, args...),
	})
}

func (c *checker) errorf(path []string, format string, args ...any) {
	c.add(Error, path, format, args...)
}

func (c *checker) warnf(path []string, format string, args ...any) {
	c.add(Warning, path, format, args...)
}

func (c *checker) device(path []string, a *Adapter) {
	v, ok := a.Options["device"]
	if !ok {
		return
	}
	name, isString := v.(string)
	if _, defined := c.m.Devices[name]; !isString || !defined {
		c.errorf(append(path, "device"), "device %q is not defined", fmt.Sprint(v))
	}
}

func (c *checker) tiers(path []string, order [][]string, rule func(node, dep string, nodeTier, depTier int) string) {
	tierOf := map[string]int{}
	at := map[string][]string{}
	for ti, tier := range order {
		for ni, name := range tier {
			p := append(append([]string{}, path...), strconv.Itoa(ti), strconv.Itoa(ni))
			if _, ok := c.m.Nodes[name]; !ok {
				c.errorf(p, "node %q is not defined", name)
				continue
			}
			if _, dup := tierOf[name]; dup {
				c.errorf(p, "node %q appears more than once", name)
				continue
			}
			tierOf[name] = ti
			at[name] = p
		}
	}
	for _, name := range sortedKeys(tierOf) {
		for _, dep := range c.m.Nodes[name].DependsOn {
			depTier, ok := tierOf[dep]
			if !ok {
				continue
			}
			if msg := rule(name, dep, tierOf[name], depTier); msg != "" {
				c.errorf(at[name], "%s", msg)
			}
		}
	}
}

func (c *checker) cycles() {
	const (
		unseen = iota
		active
		done
	)
	state := map[string]int{}
	var stack []string
	var visit func(name string)
	visit = func(name string) {
		state[name] = active
		stack = append(stack, name)
		for i, dep := range c.m.Nodes[name].DependsOn {
			if _, ok := c.m.Nodes[dep]; !ok || dep == name {
				continue
			}
			switch state[dep] {
			case unseen:
				visit(dep)
			case active:
				start := 0
				for stack[start] != dep {
					start++
				}
				loop := append(append([]string{}, stack[start:]...), dep)
				c.errorf([]string{"nodes", name, "depends_on", strconv.Itoa(i)},
					"dependency cycle: %s", strings.Join(loop, " → "))
			}
		}
		stack = stack[:len(stack)-1]
		state[name] = done
	}
	for _, name := range sortedKeys(c.m.Nodes) {
		if state[name] == unseen {
			visit(name)
		}
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
