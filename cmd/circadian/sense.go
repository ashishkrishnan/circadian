package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"circadian/internal/engine"
	"circadian/internal/model"
	"circadian/internal/sense"
	"circadian/internal/sequencer"
	"circadian/internal/trigger"
)

var (
	haltController = func(ctx context.Context) error {
		return exec.CommandContext(ctx, "systemctl", "poweroff").Run()
	}
	wakeAlarm = func(ctx context.Context, at time.Time) error {
		out, err := exec.CommandContext(ctx, "rtcwake", "-m", "no", "-t", strconv.FormatInt(at.Unix(), 10)).CombinedOutput()
		if err != nil {
			return fmt.Errorf("rtcwake: %w: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	onceWait = 15 * time.Second
	tick     = time.Second
)

func senseCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	var once *bool
	s, code := open(ctx, "sense", args, stdout, stderr, func(fs *flag.FlagSet) {
		once = fs.Bool("once", false, "print the state of every power group and exit")
	})
	if s == nil {
		return code
	}
	defer s.close()
	sensors, timers, err := sense.Build(s.model)
	if err != nil {
		fmt.Fprintf(stderr, "circadian sense: %v\n", err)
		return 1
	}
	d := &trigger.Daemon{
		Model:   s.model,
		Sensors: sensors,
		Timers:  timers,
		Tick:    tick,
		Halt:    haltController,
		Alarm:   wakeAlarm,
		Log: func(format string, a ...any) {
			fmt.Fprintf(stdout, "%s %s\n", timeNow().Format("15:04:05"), fmt.Sprintf(format, a...))
		},
	}
	if *once {
		return senseOnce(ctx, d, stdout)
	}

	d.Shutdown = func(ctx context.Context, reason string) bool {
		s.ctx, s.reason = ctx, reason
		s.runner.Options.CutWithFailures = true
		return s.run(sequencer.Shutdown, false)
	}
	d.Restore = func(ctx context.Context, reason string) bool {
		s.ctx, s.reason = ctx, reason
		return s.run(sequencer.Restore, false)
	}
	if u, ok := s.runner.Journal.Unfinished(); ok {
		s.reason = u.Reason
		s.runner.Options.CutWithFailures = true
		res, _, err := s.runner.Resume(ctx)
		s.finish(res, err)
	}
	d.PendingRestore = engine.PendingRestore(s.runner.Journal.Records())
	if d.PendingRestore {
		d.Log("the last run was a power shutdown; waiting for mains to restore")
	}
	go beatAgents(ctx, beatEvery, stderr, func() *model.Model { return s.model }, func(group string) bool {
		return d.States()[group].Mains == sense.OnBattery
	})
	_ = d.Run(ctx)
	return 0
}

func senseOnce(ctx context.Context, d *trigger.Daemon, stdout io.Writer) int {
	quiet := *d.Model
	quiet.Sequence.Shutdown.Trigger = nil
	quiet.Controller = nil
	d.Model, d.Log = &quiet, nil

	ctx, cancel := context.WithTimeout(ctx, onceWait)
	defer cancel()
	done := make(chan struct{})
	go func() {
		_ = d.Run(ctx)
		close(done)
	}()
	settled := func() bool {
		states := d.States()
		if len(states) == 0 {
			return false
		}
		for name := range d.Sensors {
			if r := states[name]; len(r.Findings) == 1 && r.Findings[0] == "no reading yet" {
				return false
			}
		}
		return true
	}
	for !settled() && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
	}
	states := d.States()
	cancel()
	<-done

	names := make([]string, 0, len(states))
	for name := range states {
		names = append(names, name)
	}
	sort.Strings(names)
	code := 0
	for _, name := range names {
		r := states[name]
		line := strings.ReplaceAll(string(r.Mains), "_", " ")
		if r.Low {
			line += ", battery low"
		}
		if v := r.Estimates["charge_pct"]; v != "" {
			line += fmt.Sprintf(", charge %s %% (estimate)", v)
		}
		if v := r.Estimates["runtime_sec"]; v != "" {
			line += fmt.Sprintf(", runtime %s s (estimate)", v)
		}
		fmt.Fprintf(stdout, "%-14s %s\n", name, line)
		for _, f := range r.Findings {
			fmt.Fprintf(stdout, "%-14s finding: %s\n", "", f)
		}
		if r.Mains == sense.Unknown && d.Model.PowerGroups[name].Sense != nil {
			code = 1
		}
	}
	return code
}
