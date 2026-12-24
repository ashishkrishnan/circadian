package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"

	"github.com/goccy/go-yaml"

	"circadian/internal/model"
)

const initHeader = `# circadian.yml: what to shut down when the power fails, and in what order
# to bring it back. Check it with "circadian validate", see what a run would
# do with "circadian plan shutdown", then prove it with "circadian drill
# -only <node>".
#
# Secrets are never written here. A value of env://NAME is read from the
# environment and file://path from a file.

`

func initCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("f", defaultFile, "model file to write")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "circadian init: %s\n", fmt.Sprintf(format, a...))
		return 2
	}
	if fs.NArg() > 1 {
		return fail("give at most one network, such as 192.0.2.0/24")
	}
	if _, err := os.Stat(*file); err == nil {
		return fail("%s already exists; it is left as it is", *file)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fail("%v", err)
	}

	groups, nodes, devices := map[string]any{}, map[string]any{}, map[string]any{}
	var notes []string
	if fs.NArg() == 1 {
		found, err := scanNetwork(ctx, fs.Arg(0), nil)
		if err != nil {
			return fail("%v", err)
		}
		into := map[string]map[string]any{"power_group": groups, "node": nodes, "device": devices}
		for _, c := range found {
			section := into[c.As]
			if section == nil || c.Suggest == nil {
				continue
			}
			key := c.Key
			for n := 2; section[key] != nil; n++ {
				key = fmt.Sprintf("%s-%d", c.Key, n)
			}
			section[key] = c.Suggest
			if c.Note != "" {
				notes = append(notes, fmt.Sprintf("%s %s", key, c.Note))
			}
		}
	}
	if len(groups) == 0 {
		groups["mains"] = map[string]any{}
		notes = append(notes, "no UPS was found: give the power group \"mains\" a sense adapter (nut, mqtt or timer), or nothing starts a shutdown by itself")
	}
	placeholder := len(nodes) == 0
	if placeholder {
		nodes["my-server"] = map[string]any{
			"address":  "192.0.2.10",
			"shutdown": map[string]any{"adapter": "sshsystemd"},
			"wake":     []any{map[string]any{"adapter": "autopoweron"}},
			"ready":    []any{map[string]any{"tcp": 22}},
		}
		notes = append(notes, "\"my-server\" is a placeholder: give it your machine's name and address")
	}
	group := sorted(groups)[0]
	for _, entry := range nodes {
		entry.(map[string]any)["power_group"] = group
	}
	doc := yaml.MapSlice{{Key: "power_groups", Value: groups}, {Key: "nodes", Value: nodes}}
	if len(devices) > 0 {
		doc = append(doc, yaml.MapItem{Key: "devices", Value: devices})
	}
	tiers := [][]string{sorted(nodes)}
	doc = append(doc, yaml.MapItem{Key: "sequence", Value: yaml.MapSlice{
		{Key: "shutdown", Value: yaml.MapSlice{{Key: "order", Value: tiers}}},
		{Key: "restore", Value: yaml.MapSlice{{Key: "order", Value: model.FromDependsOnKeyword}}},
	}})
	body, err := yaml.Marshal(doc)
	if err != nil {
		return fail("%v", err)
	}
	data := append([]byte(initHeader), body...)
	if _, problems, err := model.Parse(data); err != nil || model.HasErrors(problems) {
		return fail("the file that would be written is not valid: %v %v", err, problems)
	}
	if err := os.WriteFile(*file, data, 0o600); err != nil {
		return fail("%v", err)
	}
	fmt.Fprintf(stdout, "wrote %s: %d power groups, %d nodes, %d devices\n", *file, len(groups), len(nodes), len(devices))
	for _, n := range notes {
		fmt.Fprintf(stdout, "  %s\n", n)
	}
	if !placeholder {
		fmt.Fprintln(stdout, "every node is in one shutdown tier: put storage in a later tier and set depends_on before a drill")
	}
	return 0
}

func sorted(m map[string]any) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
