package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"circadian/internal/adapter"
	"circadian/internal/adapters/agentnode"
	"circadian/internal/adapters/ansible"
	"circadian/internal/adapters/autopoweron"
	"circadian/internal/adapters/jetkvm"
	"circadian/internal/adapters/proxmox"
	"circadian/internal/adapters/redfish"
	"circadian/internal/adapters/smartplug"
	"circadian/internal/adapters/sparkplug"
	"circadian/internal/adapters/sshcommand"
	"circadian/internal/adapters/sshdocker"
	"circadian/internal/adapters/sshsystemd"
	"circadian/internal/adapters/truenas"
	"circadian/internal/adapters/wol"
	"circadian/internal/model"
	"circadian/internal/notify"
	"circadian/internal/probe"
	"circadian/internal/sense"
	"circadian/internal/sequencer"
	"circadian/internal/sshx"
)

var (
	newRegistry  = realRegistry
	newNotifiers = notify.Notifiers
	runOptions   sequencer.Options
)

func realRegistry() adapter.Registry {
	ssh := sshx.Client{}
	return adapter.Registry{
		Shutdown: map[string]adapter.Shutdowner{
			sshdocker.Name:  sshdocker.Adapter{SSH: ssh},
			sshsystemd.Name: sshsystemd.Adapter{SSH: ssh},
			truenas.Name:    truenas.Adapter{},
			sparkplug.Name:  sparkplug.Adapter{},
			sshcommand.Name: sshcommand.Adapter{SSH: ssh},
			proxmox.Name:    proxmox.Adapter{},
			redfish.Name:    redfish.Adapter{},
			ansible.Name:    ansible.Adapter{},
			agentnode.Name:  agentnode.Adapter{},
		},
		Wake: map[string]adapter.Waker{
			autopoweron.Name: autopoweron.Adapter{},
			wol.Name:         wol.Adapter{},
			jetkvm.Name:      jetkvm.Adapter{},
			sparkplug.Name:   sparkplug.Adapter{},
			smartplug.Name:   smartplug.Adapter{},
			redfish.Name:     redfish.Adapter{},
			ansible.Name:     ansible.Adapter{},
		},
		Outlets: map[string]adapter.OutletCutter{"nut": sense.NUTCutter{}},
		Prober:  probe.Prober{SSH: ssh},
	}
}

type session struct {
	ctx     context.Context
	stdout  io.Writer
	stderr  io.Writer
	command string
	model   *model.Model
	runner  *sequencer.Runner
	only    []string
	reason  string
}

func open(ctx context.Context, command string, args []string, stdout, stderr io.Writer, extra func(*flag.FlagSet)) (*session, int) {
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("f", defaultFile, "model file")
	journal := fs.String("journal", "", "journal file (default .circadian/journal.jsonl beside the model file)")
	only := fs.String("only", "", "comma-separated nodes to limit the run to")
	reason := fs.String("reason", "", "why the run is happening")
	if extra != nil {
		extra(fs)
	}
	if err := fs.Parse(args); err != nil {
		return nil, 2
	}
	fail := func(code int, format string, a ...any) (*session, int) {
		fmt.Fprintf(stderr, "circadian %s: %s\n", command, fmt.Sprintf(format, a...))
		return nil, code
	}
	if fs.NArg() > 0 {
		return fail(2, "unexpected argument %q", fs.Arg(0))
	}
	m, problems, err := model.LoadFile(*file)
	if err != nil {
		return fail(2, "%v", err)
	}
	for _, p := range problems {
		fmt.Fprintf(stderr, "%s: %s\n", *file, p)
	}
	if model.HasErrors(problems) {
		return nil, 1
	}
	path := *journal
	if path == "" {
		path = filepath.Join(filepath.Dir(*file), ".circadian", "journal.jsonl")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fail(2, "%v", err)
	}
	j, err := sequencer.OpenJournal(path)
	if err != nil {
		return fail(2, "journal: %v", err)
	}
	s := &session{ctx: ctx, stdout: stdout, stderr: stderr, command: command, model: m, reason: *reason}
	for _, name := range strings.Split(*only, ",") {
		if name = strings.TrimSpace(name); name != "" {
			s.only = append(s.only, name)
		}
	}
	s.runner = &sequencer.Runner{
		Model:    m,
		Adapters: newRegistry(),
		Journal:  j,
		Options:  runOptions,
	}
	s.runner.Options.Observe = s.print
	return s, 0
}

func (s *session) close() {
	_ = s.runner.Journal.Close()
}

func (s *session) print(rec sequencer.Record) {
	at := rec.Time.Local().Format("15:04:05")
	detail := func() string {
		text := string(rec.Outcome)
		if rec.Method != "" && rec.Outcome == sequencer.Done {
			text += " via " + rec.Method
		}
		if rec.Error != "" {
			text += ": " + rec.Error
		}
		return text
	}
	switch rec.Event {
	case sequencer.EventRunStart:
		fmt.Fprintf(s.stdout, "%s %s %s\n", at, title(*rec.Plan), rec.Run)
	case sequencer.EventRunResume:
		fmt.Fprintf(s.stdout, "%s resuming %s\n", at, rec.Run)
	case sequencer.EventNode:
		fmt.Fprintf(s.stdout, "%s   %-12s %s\n", at, rec.Node, detail())
	case sequencer.EventNote:
		fmt.Fprintf(s.stdout, "%s   %-12s note: %s\n", at, rec.Node, rec.Message)
	case sequencer.EventCut:
		fmt.Fprintf(s.stdout, "%s   cut the outlets of %s: %s\n", at, rec.Group, detail())
	case sequencer.EventRunEnd:
		fmt.Fprintf(s.stdout, "%s run %s\n", at, rec.Outcome)
	}
}

func title(p sequencer.Plan) string {
	if p.Drill {
		return "drill " + string(p.Kind)
	}
	return string(p.Kind)
}

func (s *session) refuseIfUnfinished() bool {
	u, ok := s.runner.Journal.Unfinished()
	if !ok {
		return false
	}
	fmt.Fprintf(s.stderr, "circadian %s: run %s did not finish. Continue it with `circadian resume`, or give it up with `circadian resume -abandon`.\n", s.command, u.Run)
	return true
}

func (s *session) notify(e notify.Event) {
	for _, err := range notify.Send(s.ctx, s.model.Notify, newNotifiers(), e) {
		fmt.Fprintf(s.stderr, "circadian %s: %v\n", s.command, err)
	}
}

func (s *session) run(kind sequencer.Kind, drill bool) bool {
	plan, err := sequencer.Build(s.model, kind, sequencer.BuildOptions{Only: s.only, Drill: drill})
	if err != nil {
		fmt.Fprintf(s.stderr, "circadian %s: %v\n", s.command, err)
		return false
	}
	s.notify(notify.Event{Kind: string(kind), Phase: notify.Start, Drill: drill, Reason: s.reason})
	res, err := s.runner.Run(s.ctx, plan, s.reason)
	return s.finish(res, err)
}

func (s *session) finish(res sequencer.Result, err error) bool {
	if err != nil {
		fmt.Fprintf(s.stderr, "circadian %s: %v\n", s.command, err)
	}
	s.notify(notify.Event{
		Run: res.Run, Kind: string(res.Plan.Kind), Phase: notify.End, Drill: res.Plan.Drill,
		OK: res.OK, Reason: s.reason, Summary: res.Summary(),
	})
	return res.OK && err == nil
}

func exit(ok bool) int {
	if ok {
		return 0
	}
	return 1
}

func shutdown(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	s, code := open(ctx, "shutdown", args, stdout, stderr, nil)
	if s == nil {
		return code
	}
	defer s.close()
	if s.reason == "" {
		fmt.Fprintln(stderr, "circadian shutdown: -reason is required")
		return 2
	}
	if s.refuseIfUnfinished() {
		return 1
	}
	return exit(s.run(sequencer.Shutdown, false))
}

func restore(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	s, code := open(ctx, "restore", args, stdout, stderr, nil)
	if s == nil {
		return code
	}
	defer s.close()
	if s.refuseIfUnfinished() {
		return 1
	}
	return exit(s.run(sequencer.Restore, false))
}

func drill(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	s, code := open(ctx, "drill", args, stdout, stderr, nil)
	if s == nil {
		return code
	}
	defer s.close()
	if s.reason == "" {
		s.reason = "drill"
	}
	if s.refuseIfUnfinished() {
		return 1
	}
	down := s.run(sequencer.Shutdown, true)
	if ctx.Err() != nil {
		return 1
	}
	up := s.run(sequencer.Restore, true)
	return exit(down && up)
}

func resume(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	var abandon *bool
	s, code := open(ctx, "resume", args, stdout, stderr, func(fs *flag.FlagSet) {
		abandon = fs.Bool("abandon", false, "mark the unfinished run as ended instead of continuing it")
	})
	if s == nil {
		return code
	}
	defer s.close()
	u, ok := s.runner.Journal.Unfinished()
	if !ok {
		fmt.Fprintln(stdout, "Nothing to resume.")
		return 0
	}
	if *abandon {
		err := s.runner.Journal.Append(sequencer.Record{
			Time: timeNow().UTC(), Run: u.Run, Event: sequencer.EventRunEnd, Outcome: sequencer.Failed, Error: "abandoned",
		})
		if err != nil {
			fmt.Fprintf(stderr, "circadian resume: %v\n", err)
			return 2
		}
		fmt.Fprintf(stdout, "Run %s abandoned.\n", u.Run)
		return 0
	}
	s.reason = u.Reason
	res, _, err := s.runner.Resume(ctx)
	ok = s.finish(res, err)
	if u.Plan.Drill && u.Plan.Kind == sequencer.Shutdown && ctx.Err() == nil {
		s.only = u.Plan.Nodes()
		ok = s.run(sequencer.Restore, true) && ok
	}
	return exit(ok)
}
