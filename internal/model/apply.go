package model

import (
	"bytes"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/parser"
)

// Apply rewrites a model file so that it describes want. Only the parts
// that differ are rewritten, so comments and layout elsewhere are kept.
// When a change cannot be made in place, or the file does not load, the
// whole file is written afresh and its comments are lost; rewritten says
// whether that happened. If want is not a valid model, its problems are
// returned and there is no output.
func Apply(data []byte, want *Model) (out []byte, rewritten bool, problems []Problem, err error) {
	if have, _, _ := Parse(data); have != nil {
		if out, err := patch(data, have, want); err == nil {
			if got, problems, _ := Parse(out); got != nil && same(got, want) {
				return out, false, problems, nil
			}
		}
	}
	out, err = yaml.MarshalWithOptions(want, yaml.Indent(2), yaml.IndentSequence(true))
	if err != nil {
		return nil, false, nil, err
	}
	got, problems, err := Parse(out)
	if err != nil {
		return nil, false, nil, err
	}
	if got == nil {
		return nil, false, problems, nil
	}
	return out, true, problems, nil
}

func same(a, b any) bool {
	x, errA := yaml.Marshal(a)
	y, errB := yaml.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(x, y)
}

func patch(data []byte, have, want *Model) ([]byte, error) {
	var err error
	set := func(path string, old, new any) {
		if err != nil || same(old, new) {
			return
		}
		data, err = replace(data, path, new)
	}
	patchMap(set, "$.power_groups", have.PowerGroups, want.PowerGroups)
	patchMap(set, "$.nodes", have.Nodes, want.Nodes)
	if len(have.Devices) > 0 && len(want.Devices) > 0 {
		patchMap(set, "$.devices", have.Devices, want.Devices)
	} else {
		set("$.devices", have.Devices, want.Devices)
	}
	set("$.controller", have.Controller, want.Controller)
	hs, ws := have.Sequence.Shutdown, want.Sequence.Shutdown
	if (hs.Trigger == nil) == (ws.Trigger == nil) && (hs.Then == "") == (ws.Then == "") {
		set("$.sequence.shutdown.trigger", hs.Trigger, ws.Trigger)
		set("$.sequence.shutdown.order", hs.Order, ws.Order)
		set("$.sequence.shutdown.then", hs.Then, ws.Then)
	} else {
		set("$.sequence.shutdown", hs, ws)
	}
	hr, wr := have.Sequence.Restore, want.Sequence.Restore
	if (hr.SettleSec == 0) == (wr.SettleSec == 0) {
		set("$.sequence.restore.order", hr.Order, wr.Order)
		set("$.sequence.restore.settle_sec", hr.SettleSec, wr.SettleSec)
	} else {
		set("$.sequence.restore", hr, wr)
	}
	set("$.notify", have.Notify, want.Notify)
	set("$.observe", have.Observe, want.Observe)
	return data, err
}

func patchMap[V any](set func(path string, old, new any), path string, have, want map[string]V) {
	if !reflect.DeepEqual(keys(have), keys(want)) {
		set(path, have, want)
		return
	}
	for _, name := range keys(want) {
		patchFields(set, path+"."+name, plain(have[name]), plain(want[name]))
	}
}

// patchFields descends into maps that have the same keys on both sides,
// so that only the values that differ are rewritten.
func patchFields(set func(path string, old, new any), path string, have, want any) {
	h, hok := have.(map[string]any)
	w, wok := want.(map[string]any)
	if !hok || !wok || !reflect.DeepEqual(keys(h), keys(w)) {
		set(path, have, want)
		return
	}
	for _, key := range keys(w) {
		patchFields(set, path+"."+key, h[key], w[key])
	}
}

func plain(v any) any {
	data, err := yaml.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if err := yaml.Unmarshal(data, &out); err != nil {
		return v
	}
	return out
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func replace(data []byte, path string, value any) ([]byte, error) {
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
	encoded, err := encode(value)
	if err != nil {
		return nil, err
	}
	if err := p.ReplaceWithReader(file, bytes.NewReader(encoded)); err != nil {
		return nil, fmt.Errorf("path %s: %w", path, err)
	}
	return append(bytes.TrimRight([]byte(file.String()), "\n"), '\n'), nil
}

func encode(value any) ([]byte, error) {
	if order, ok := value.(RestoreOrder); ok && !order.FromDependsOn {
		value = order.Tiers
	}
	tiers, ok := value.([][]string)
	if !ok || len(tiers) == 0 {
		return yaml.MarshalWithOptions(value, yaml.Indent(2), yaml.IndentSequence(true))
	}
	var b strings.Builder
	for _, tier := range tiers {
		b.WriteString("- [" + strings.Join(tier, ", ") + "]\n")
	}
	return []byte(b.String()), nil
}
