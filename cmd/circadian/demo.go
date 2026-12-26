//go:build !lite

package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"circadian/internal/adapter"
	"circadian/internal/adapter/fake"
	"circadian/internal/engine"
	"circadian/internal/model"
	"circadian/internal/nut/nuttest"
	"circadian/internal/ui"
	"circadian/web"
)

const demoModel = `# A simulated lab. Nothing here is real: the UPS and the machines exist
# only inside "circadian demo".
power_groups:
  ups-servers:
    sense: {adapter: nut, ups: "servers@%s", username: circadian, password: pw, poll_sec: %g}
    can_cut_outlets: true
  ups-network:
    sense: {adapter: timer, follows: ups-servers, runtime_min: %g, margin_min: 0}

controller:
  power_group: ups-network
  self_halt: true
  wake_every_min: 30

nodes:
  gpu-box:
    address: 192.0.2.18
    power_group: ups-servers
    shutdown: {adapter: sshdocker}
    wake: [{adapter: autopoweron}, {adapter: wol, mac: "02:00:00:00:00:18"}]
    ready: [{tcp: 22}]
    depends_on: [nas, core]
    watts: 220
  apps-box:
    address: 192.0.2.19
    power_group: ups-servers
    shutdown: {adapter: sshdocker}
    wake: [{adapter: autopoweron}]
    ready: [{tcp: 22}]
    depends_on: [nas, core]
    watts: 45
  core:
    address: 192.0.2.4
    power_group: ups-servers
    shutdown: {adapter: sshdocker}
    wake: [{adapter: autopoweron}]
    ready: [{tcp: 22}]
    depends_on: [nas]
    watts: 40
  nas:
    address: 192.0.2.80
    power_group: ups-servers
    shutdown: {adapter: sshsystemd}
    wake: [{adapter: autopoweron}]
    ready: [{tcp: 443}]
    watts: 65

sequence:
  shutdown:
    trigger: {group: ups-servers, event: onbatt, grace_min: %g}
    order:
      - [gpu-box, apps-box]
      - [core]
      - [nas]
    then: cut_outlets
  restore:
    order: from_depends_on
    settle_sec: 2
`

const demoHelp = `Type a command and press Enter:
  unplug   mains fails: the UPS goes on battery
  low      the UPS battery runs low
  plug     mains returns
  quit
`

var demoInput io.Reader = os.Stdin

func demo(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("demo", flag.ContinueOnError)
	fs.SetOutput(stderr)
	listen := fs.String("listen", "127.0.0.1:8790", "address to serve the web interface on")
	dir := fs.String("dir", "", "directory for the demo's files (default: a temporary one)")
	work := fs.Duration("work", 3*time.Second, "how long a simulated machine takes to stop or start")
	grace := fs.Float64("grace-min", 0.25, "minutes on battery before the shutdown starts")
	runtime := fs.Float64("runtime-min", 2, "minutes the controller's own simulated battery lasts")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "circadian demo: %v\n", err)
		return 2
	}
	if *dir == "" {
		tmp, err := os.MkdirTemp("", "circadian-demo-")
		if err != nil {
			return fail(err)
		}
		defer func() { _ = os.RemoveAll(tmp) }()
		*dir = tmp
	}
	if err := os.MkdirAll(*dir, 0o700); err != nil {
		return fail(err)
	}
	ups, stopUPS, err := nuttest.Listen()
	if err != nil {
		return fail(err)
	}
	defer stopUPS()
	ups.Set("servers", "ups.status", "OL")
	ups.Set("servers", "battery.charge", "100")

	file := filepath.Join(*dir, "circadian.yml")
	poll := min(1, work.Seconds()/2)
	if _, err := os.Stat(file); errors.Is(err, os.ErrNotExist) {
		text := fmt.Sprintf(demoModel, ups.Addr, poll, *runtime, *grace)
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			return fail(err)
		}
	}
	m, problems, err := model.LoadFile(file)
	if err != nil || model.HasErrors(problems) {
		return fail(fmt.Errorf("%s does not load: %v %v", file, err, problems))
	}
	lab := fake.NewLab(m, adapter.Up)
	lab.Work = *work
	say := func(format string, a ...any) {
		fmt.Fprintf(stdout, "%s %s\n", timeNow().Format("15:04:05"), fmt.Sprintf(format, a...))
	}
	var halted atomic.Bool
	real := realRegistry()
	names := func(m map[string]adapter.Shutdowner) (out []string) {
		for name := range m {
			out = append(out, name)
		}
		return out
	}
	wakes := []string{}
	for name := range real.Wake {
		wakes = append(wakes, name)
	}
	eng, err := engine.Open(engine.Config{
		File: file, Notifiers: newNotifiers, Options: runOptions, Tick: time.Second,
		Registry:   func() adapter.Registry { return lab.Registry(names(real.Shutdown), wakes, []string{"nut"}) },
		WatchEvery: time.Duration(poll * float64(time.Second)),
		Halt: func(context.Context) error {
			halted.Store(true)
			say("simulated: this machine would power itself off now")
			return nil
		},
		Alarm: func(_ context.Context, at time.Time) error {
			say("simulated: the hardware clock would power this machine on at %s", at.Format("15:04"))
			return nil
		},
	})
	if err != nil {
		return fail(err)
	}
	defer eng.Close()

	server := &ui.Server{Engine: eng, Auth: &ui.Auth{Dir: filepath.Join(*dir, ".circadian")}, Assets: web.FS(), Version: version + " demo"}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return fail(err)
	}
	httpServer := &http.Server{Handler: server.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = httpServer.Serve(ln) }()
	fmt.Fprintf(stdout, "circadian demo: a simulated lab on http://%s\nThe first visit creates the admin account.\n\n%s\n", ln.Addr(), demoHelp)
	listening(ln.Addr())

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() {
		_ = eng.Run(runCtx)
		close(done)
	}()
	sub, unsubscribe := eng.Subscribe()
	defer unsubscribe()
	go func() {
		for ev := range sub {
			if ev.Log != nil {
				say("%s", ev.Log.Text)
			}
		}
	}()
	lines := make(chan string)
	go func() {
		scanner := bufio.NewScanner(demoInput)
		for scanner.Scan() {
			lines <- strings.TrimSpace(scanner.Text())
		}
		close(lines)
	}()
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case line, ok := <-lines:
			if !ok {
				lines = nil
				continue
			}
			switch line {
			case "":
			case "unplug":
				ups.Set("servers", "ups.status", "OB DISCHRG")
				say("simulated: mains failed")
			case "low":
				ups.Set("servers", "ups.status", "OB DISCHRG LB")
				say("simulated: the battery is low")
			case "plug":
				ups.Set("servers", "ups.status", "OL CHRG")
				say("simulated: mains is back")
				if halted.Swap(false) {
					say("simulated: this machine powers on again")
					now := time.Now()
					_ = os.Chtimes(file, now, now)
				}
			case "quit", "exit":
				break loop
			default:
				fmt.Fprint(stdout, demoHelp)
			}
		}
	}
	cancel()
	stopCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	_ = httpServer.Shutdown(stopCtx)
	_ = httpServer.Close()
	<-done
	return 0
}
