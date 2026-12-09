// Command circadian shuts a lab down in order when the power goes and
// restores it in dependency order when the power returns.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"circadian/internal/model"
)

var version = "dev"

const defaultFile = "circadian.yml"

const usage = `circadian: graceful shutdown and ordered restore for a homelab.

Usage:
  circadian validate [-f circadian.yml]
      check a model file
  circadian plan [-f circadian.yml] [-only node,node] [shutdown|restore|drill]
      show what a run would do, without doing it
  circadian version
      print the version
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "version", "--version", "-v":
		fmt.Fprintln(stdout, "circadian", version)
		return 0
	case "help", "--help", "-h":
		fmt.Fprint(stdout, usage)
		return 0
	case "validate":
		return validate(args[1:], stdout, stderr)
	case "plan":
		return plan(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "circadian: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}

func validate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("f", defaultFile, "model file")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "circadian validate: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	m, problems, err := model.LoadFile(*file)
	if err != nil {
		fmt.Fprintf(stderr, "circadian validate: %v\n", err)
		return 2
	}
	for _, p := range problems {
		fmt.Fprintf(stderr, "%s: %s\n", *file, p)
	}
	if model.HasErrors(problems) {
		return 1
	}
	fmt.Fprintf(stdout, "%s: valid (%d power groups, %d nodes, %d devices)\n",
		*file, len(m.PowerGroups), len(m.Nodes), len(m.Devices))
	return 0
}
