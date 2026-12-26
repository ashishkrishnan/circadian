package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"circadian/internal/discover"
	"circadian/internal/model"
)

func discoverCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("discover", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("f", "", "model file; machines it already has are marked")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "circadian discover: give one network, such as 192.0.2.0/24")
		return 2
	}
	var m *model.Model
	if *file != "" {
		var err error
		if m, _, err = model.LoadFile(*file); err != nil {
			fmt.Fprintf(stderr, "circadian discover: %v\n", err)
			return 2
		}
	}
	found, err := scanNetwork(ctx, fs.Arg(0), m)
	if err != nil {
		fmt.Fprintf(stderr, "circadian discover: %v\n", err)
		return 2
	}
	if len(found) == 0 {
		fmt.Fprintln(stdout, "Nothing answered.")
		return 0
	}
	for _, c := range found {
		line := fmt.Sprintf("%-15s %-14s", c.Address, c.Kind)
		if c.Name != "" {
			line += " " + c.Name
		}
		if c.MAC != "" {
			line += " " + c.MAC
		}
		if c.Known != "" {
			line += "  (already in the model as " + c.Known + ")"
		}
		fmt.Fprintln(stdout, strings.TrimRight(line, " "))
		for _, e := range c.Evidence {
			fmt.Fprintf(stdout, "    %s\n", e)
		}
		if c.As != "" && c.Known == "" {
			fmt.Fprintf(stdout, "    could be added as %s %q\n", strings.ReplaceAll(c.As, "_", " "), c.Key)
			if c.Note != "" {
				fmt.Fprintf(stdout, "    %s\n", c.Note)
			}
		}
		if c.Adopt && c.Known == "" {
			target := c.Address
			if c.AgentPort != 0 {
				target = fmt.Sprintf("%s:%d", c.Address, c.AgentPort)
			}
			fmt.Fprintf(stdout, "    runs the circadian agent: circadian adopt %s <pairing code>\n", target)
		}
	}
	return 0
}

var scanNetwork = func(ctx context.Context, network string, m *model.Model) ([]discover.Candidate, error) {
	return discover.Scan(ctx, network, m, discover.Options{MAC: arpLookup})
}
