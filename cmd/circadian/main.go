// Command circadian shuts a lab down in order when the power goes and
// restores it in dependency order when the power returns.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"circadian/internal/model"
)

var version = "dev"

const defaultFile = "circadian.yml"

const usage = `circadian: graceful shutdown and ordered restore for a homelab.

Usage:
  circadian init [-f circadian.yml] [network]
      write a starting model file; with a network such as 192.0.2.0/24,
      scan it and fill the file with what answered
  circadian validate [-f circadian.yml]
      check a model file
  circadian plan [-f circadian.yml] [-only node,node] [shutdown|restore|drill]
      show what a run would do, without doing it
  circadian drill [-f circadian.yml] [-only node,node]
      shut the nodes down and bring them back, without touching a UPS
  circadian shutdown -reason why [-f circadian.yml] [-only node,node]
      run the shutdown sequence
  circadian restore [-f circadian.yml] [-only node,node]
      run the restore sequence
  circadian resume [-f circadian.yml] [-abandon]
      continue a run that was interrupted
  circadian sense [-f circadian.yml] [-once]
      watch the power groups and run the sequences when the power fails
      and returns; with -once, print their state and exit
  circadian facts [-f circadian.yml]
      report what the UPSes and nodes say about themselves
  circadian discover [-f circadian.yml] <network>
      scan a network such as 192.0.2.0/24 and say what could be added
  circadian serve [-f circadian.yml] [-listen :8790]
      the web interface, with the same watching as sense; see -h for
      single sign-on, trusted-header and TLS options
  circadian demo [-listen 127.0.0.1:8790]
      a simulated lab and UPS behind the real web interface, to try a
      drill or a power failure with no hardware
  circadian agent [-listen :8793] [-dir /var/lib/circadian-agent]
      run on a node, optionally, so that it can be adopted with a pairing
      code and shut down without an SSH login
  circadian adopt [-f circadian.yml] <address> <code>
      adopt a node that runs the agent
  circadian version
      print the version
`

var timeNow = time.Now

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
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
	case "init":
		return initCommand(ctx, args[1:], stdout, stderr)
	case "validate":
		return validate(args[1:], stdout, stderr)
	case "plan":
		return plan(args[1:], stdout, stderr)
	case "drill":
		return drill(ctx, args[1:], stdout, stderr)
	case "shutdown":
		return shutdown(ctx, args[1:], stdout, stderr)
	case "restore":
		return restore(ctx, args[1:], stdout, stderr)
	case "resume":
		return resume(ctx, args[1:], stdout, stderr)
	case "sense":
		return senseCommand(ctx, args[1:], stdout, stderr)
	case "facts":
		return facts(ctx, args[1:], stdout, stderr)
	case "discover":
		return discoverCommand(ctx, args[1:], stdout, stderr)
	case "serve":
		return serve(ctx, args[1:], stdout, stderr)
	case "demo":
		return demo(ctx, args[1:], stdout, stderr)
	case "agent":
		return agentCommand(ctx, args[1:], stdout, stderr)
	case "adopt":
		return adoptCommand(ctx, args[1:], stdout, stderr)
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
