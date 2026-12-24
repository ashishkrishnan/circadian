package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"

	"circadian/internal/adapter"
	"circadian/internal/model"
	"circadian/internal/nut"
	"circadian/internal/probe"
	"circadian/internal/secret"
	"circadian/internal/sshx"
)

var (
	macPattern = regexp.MustCompile(`(?i)\b[0-9a-f]{1,2}(:[0-9a-f]{1,2}){5}\b`)
	arpLookup  = func(ctx context.Context, address string) string {
		out, err := exec.CommandContext(ctx, "arp", "-n", address).Output()
		if err != nil {
			return ""
		}
		return macPattern.FindString(string(out))
	}
	sshRunner    sshx.Runner = sshx.Client{}
	factsTimeout             = 3 * time.Second
)

const nicScript = `for d in /sys/class/net/*; do n=${d##*/}; [ "$n" = lo ] && continue; ` +
	`echo "$n $(cat $d/address) $(ethtool $n 2>/dev/null | awk '/Wake-on:/ {print $2}')"; done`

func facts(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("facts", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("f", defaultFile, "model file")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	m, problems, err := model.LoadFile(*file)
	if err != nil {
		fmt.Fprintf(stderr, "circadian facts: %v\n", err)
		return 2
	}
	for _, p := range problems {
		fmt.Fprintf(stderr, "%s: %s\n", *file, p)
	}
	if model.HasErrors(problems) {
		return 1
	}
	row := func(label, text string) { fmt.Fprintf(stdout, "    %-11s %s\n", label, text) }

	fmt.Fprintln(stdout, "power groups")
	for _, name := range sortedNames(m.PowerGroups) {
		entry := m.PowerGroups[name].Sense
		if entry == nil {
			fmt.Fprintf(stdout, "  %s  no sensor\n", name)
			continue
		}
		fmt.Fprintf(stdout, "  %s  %s\n", name, entry.Adapter)
		if entry.Adapter == "nut" {
			upsFacts(ctx, entry, row)
		}
	}

	fmt.Fprintln(stdout, "nodes")
	prober := probe.Prober{SSH: sshRunner, Timeout: factsTimeout}
	for _, name := range sortedNames(m.Nodes) {
		node := m.Nodes[name]
		fmt.Fprintf(stdout, "  %s  %s\n", name, node.Address)
		state, results := prober.Check(ctx, node)
		row("state", string(state))
		for _, res := range results {
			if res.OK {
				row("check", res.Check+": ok")
			} else {
				row("check", res.Check+": failed: "+res.Error)
			}
		}
		seen := arpLookup(ctx, node.Address)
		if seen == "" {
			row("mac", "not in this machine's ARP cache")
		} else {
			row("mac", seen+" (from the ARP cache)")
		}
		for _, w := range node.Wake {
			configured, ok := w.Options["mac"].(string)
			if !ok {
				continue
			}
			verdict := "cannot be checked"
			if seen != "" {
				verdict = "differs from the ARP cache"
				if sameMAC(seen, configured) {
					verdict = "matches"
				}
			}
			row("wake mac", fmt.Sprintf("%s for %s: %s", configured, w.Adapter, verdict))
		}
		if state != adapter.Down && node.Shutdown != nil && strings.HasPrefix(node.Shutdown.Adapter, "ssh") {
			nicFacts(ctx, node, row)
		}
	}
	if m.Controller != nil {
		fmt.Fprintln(stdout, "this machine")
		row("wake alarm", clockAlarm())
	}
	return 0
}

// clockAlarm says whether this machine can set its hardware clock to
// power itself on, which controller.wake_every_min relies on.
var clockAlarm = func() string {
	if _, err := os.Stat("/sys/class/rtc/rtc0/wakealarm"); err != nil {
		return "no hardware clock alarm here; wake_every_min would do nothing"
	}
	if _, err := exec.LookPath("rtcwake"); err != nil {
		return "the clock has an alarm, but rtcwake is not installed"
	}
	return "available; whether the board powers on from it is only proven by trying"
}

func upsFacts(ctx context.Context, entry *model.Adapter, row func(label, text string)) {
	var scrub secret.Scrubber
	fail := func(err error) { row("error", scrub.Scrub(err.Error())) }
	spec, _ := entry.Options["ups"].(string)
	ups, addr, err := nut.ParseSpec(spec)
	if err != nil {
		fail(err)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c, err := nut.Dial(ctx, addr)
	if err != nil {
		fail(err)
		return
	}
	defer c.Close()
	vars, err := c.Vars(ctx, ups)
	if err != nil {
		fail(err)
		return
	}
	for _, v := range []struct{ label, name string }{
		{"status", "ups.status"}, {"driver", "driver.name"}, {"maker", "device.mfr"}, {"model", "device.model"},
		{"voltage", "battery.voltage"}, {"charge", "battery.charge"}, {"runtime", "battery.runtime"},
	} {
		if value, ok := vars[v.name]; ok && value != "" {
			row(v.label, value)
		}
	}
	driver := vars["driver.name"]
	if strings.HasPrefix(driver, "nutdrv_qx") || strings.HasPrefix(driver, "blazer") {
		row("note", "this driver reports voltage only; charge and runtime are estimates and must not be relied on")
	}
	if strings.HasPrefix(driver, "blazer") {
		row("note", "blazer drivers are deprecated; use nutdrv_qx")
	}
	cut, _ := entry.Options["cut_command"].(string)
	if cut == "" {
		cut = "shutdown.return"
	}
	commands, err := c.Commands(ctx, ups)
	switch {
	case err != nil:
		fail(err)
	case contains(commands, cut):
		row("outlet cut", "supported ("+cut+")")
	default:
		row("outlet cut", "NOT supported: the UPS has no "+cut+" command")
	}
}

func nicFacts(ctx context.Context, node model.Node, row func(label, text string)) {
	var scrub secret.Scrubber
	opts, err := scrub.Resolve(node.Shutdown.Options)
	if err != nil {
		row("nics", "failed: "+err.Error())
		return
	}
	target, err := sshx.TargetFromOptions(node.Address, opts)
	if err != nil {
		row("nics", "failed: "+err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := sshRunner.Run(ctx, target, nicScript)
	if err != nil {
		row("nics", "failed: "+scrub.Scrub(err.Error()))
		return
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		wol := "wake-on-LAN unknown (is ethtool installed?)"
		if len(f) == 3 {
			wol = "wake-on-LAN off (" + f[2] + ")"
			if strings.Contains(f[2], "g") {
				wol = "wake-on-LAN on"
			}
		}
		row("nic", fmt.Sprintf("%s %s, %s", f[0], f[1], wol))
	}
}

func sameMAC(a, b string) bool {
	norm := func(s string) string {
		parts := strings.Split(strings.ToLower(s), ":")
		for i, p := range parts {
			if len(p) == 1 {
				parts[i] = "0" + p
			}
		}
		return strings.Join(parts, ":")
	}
	return norm(a) == norm(b)
}

func contains(list []string, item string) bool {
	for _, v := range list {
		if v == item {
			return true
		}
	}
	return false
}

func sortedNames[V any](m map[string]V) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
