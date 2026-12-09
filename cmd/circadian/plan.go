package main

import (
	"flag"
	"fmt"
	"io"
	"strings"

	"circadian/internal/model"
	"circadian/internal/sequencer"
)

func plan(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("plan", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("f", defaultFile, "model file")
	only := fs.String("only", "", "comma-separated nodes to limit the plan to")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	what := "all"
	switch fs.NArg() {
	case 0:
	case 1:
		what = fs.Arg(0)
	default:
		fmt.Fprintf(stderr, "circadian plan: unexpected argument %q\n", fs.Arg(1))
		return 2
	}
	var kinds []sequencer.Kind
	switch what {
	case "all", "drill":
		kinds = []sequencer.Kind{sequencer.Shutdown, sequencer.Restore}
	case "shutdown":
		kinds = []sequencer.Kind{sequencer.Shutdown}
	case "restore":
		kinds = []sequencer.Kind{sequencer.Restore}
	default:
		fmt.Fprintf(stderr, "circadian plan: want shutdown, restore or drill, got %q\n", what)
		return 2
	}

	m, problems, err := model.LoadFile(*file)
	if err != nil {
		fmt.Fprintf(stderr, "circadian plan: %v\n", err)
		return 2
	}
	for _, p := range problems {
		fmt.Fprintf(stderr, "%s: %s\n", *file, p)
	}
	if model.HasErrors(problems) {
		return 1
	}

	opts := sequencer.BuildOptions{Drill: what == "drill"}
	for _, name := range strings.Split(*only, ",") {
		if name = strings.TrimSpace(name); name != "" {
			opts.Only = append(opts.Only, name)
		}
	}
	var out []string
	for _, kind := range kinds {
		p, err := sequencer.Build(m, kind, opts)
		if err != nil {
			fmt.Fprintf(stderr, "circadian plan: %v\n", err)
			return 1
		}
		out = append(out, describe(m, p))
	}
	fmt.Fprint(stdout, strings.Join(out, "\n"))
	fmt.Fprintln(stdout, "\nThis is a plan. Nothing was done.")
	return 0
}

func describe(m *model.Model, p sequencer.Plan) string {
	var b strings.Builder
	row := func(label, text string) { fmt.Fprintf(&b, "  %-8s %s\n", label, text) }

	title := string(p.Kind)
	if p.Drill {
		title = "drill: " + title
	}
	b.WriteString(title + "\n")

	if t := m.Sequence.Shutdown.Trigger; p.Kind == sequencer.Shutdown && !p.Drill && t != nil {
		event := map[string]string{"onbatt": "on battery", "lowbatt": "at low battery"}[t.Event]
		row("trigger", fmt.Sprintf("%s %s, after %g min", t.Group, event, t.GraceMin))
	}
	if p.Kind == sequencer.Restore && p.Settle > 0 {
		row("settle", fmt.Sprintf("%g s", p.Settle.Seconds()))
	}
	if len(p.Tiers) == 0 {
		row("tiers", "none")
	}
	for i, tier := range p.Tiers {
		steps := make([]string, len(tier))
		for j, name := range tier {
			steps[j] = fmt.Sprintf("%s (%s)", name, methods(m.Nodes[name], p.Kind))
		}
		row(fmt.Sprintf("tier %d", i+1), strings.Join(steps, ", "))
	}
	switch {
	case p.Kind != sequencer.Shutdown:
	case p.Drill:
		row("then", "nothing: a drill never commands a UPS")
	case len(p.CutGroups) > 0:
		row("then", "cut the outlets of "+strings.Join(p.CutGroups, ", "))
	}
	return b.String()
}

func methods(n model.Node, kind sequencer.Kind) string {
	if kind == sequencer.Shutdown {
		if n.Shutdown == nil {
			return "no shutdown adapter"
		}
		return n.Shutdown.Adapter
	}
	if len(n.Wake) == 0 {
		return "wait only"
	}
	names := make([]string, len(n.Wake))
	for i, w := range n.Wake {
		names[i] = w.Adapter
	}
	if len(names) == 1 {
		return names[0]
	}
	return names[0] + ", then " + strings.Join(names[1:], ", ")
}
