package main

import (
	"bytes"
	"context"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"circadian/internal/adapter"
	"circadian/internal/nut/nuttest"
	"circadian/internal/sshx"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func senseBench(t *testing.T, start adapter.State) (*bench, *nuttest.Server) {
	t.Helper()
	b := newBench(t, start)
	srv := nuttest.Start(t)
	srv.Set("servers", "ups.status", "OL")
	data, err := os.ReadFile(b.file)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for old, new := range map[string]string{
		"ups: servers@192.0.2.2":        "ups: servers@" + srv.Addr + "\n      poll_sec: 0.005",
		"broker: mqtt://192.0.2.2:1883": "broker: mqtt://127.0.0.1:1",
		"grace_min: 3":                  "grace_min: 0.0005",
	} {
		if !strings.Contains(text, old) {
			t.Fatalf("the example no longer contains %q", old)
		}
		text = strings.Replace(text, old, new, 1)
	}
	if err := os.WriteFile(b.file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTick, oldWait, oldHalt := tick, onceWait, haltController
	t.Cleanup(func() { tick, onceWait, haltController = oldTick, oldWait, oldHalt })
	tick, onceWait = time.Millisecond, 300*time.Millisecond
	haltController = func(context.Context) error {
		t.Error("the controller was halted")
		return nil
	}
	return b, srv
}

func (b *bench) daemon(t *testing.T) (out *syncBuffer, stop func()) {
	t.Helper()
	out = &syncBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		run(ctx, []string{"sense", "-f", b.file}, out, out)
		close(done)
	}()
	stop = func() {
		cancel()
		<-done
	}
	t.Cleanup(stop)
	return out, stop
}

func waitFor(t *testing.T, out *syncBuffer, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("never saw %s:\n%s", what, out)
}

func TestSenseShutsDownOnBatteryAndRestoresOnMains(t *testing.T) {
	b, srv := senseBench(t, adapter.Up)
	out, stop := b.daemon(t)
	waitFor(t, out, "the first reading", func() bool { return strings.Contains(out.String(), "ups-servers: online") })
	if calls := b.lab.Calls(); len(calls) != 0 {
		t.Fatalf("calls while online: %v", calls)
	}

	srv.Set("servers", "ups.status", "OB DISCHRG")
	waitFor(t, out, "the outlet cut", func() bool { return strings.Contains(strings.Join(b.lab.Calls(), "\n"), "cut ups-servers") })
	shutdowns := len(b.lab.Calls())

	srv.Set("servers", "ups.status", "OL CHRG")
	waitFor(t, out, "the restore to end", func() bool { return strings.Count(out.String(), "run done") == 2 })
	stop()

	calls := b.lab.Calls()
	for _, want := range []string{"shutdown gpu-box", "shutdown nas", "cut ups-servers"} {
		if !strings.Contains(strings.Join(calls[:shutdowns], "\n"), want) {
			t.Errorf("shutdown calls %v lack %q", calls[:shutdowns], want)
		}
	}
	if woke := strings.Join(calls[shutdowns:], "\n"); !strings.Contains(woke, "wake nas") || !strings.Contains(woke, "wake gpu-box") {
		t.Errorf("restore calls = %v", calls[shutdowns:])
	}
	for _, want := range []string{"shutting down in", "mains is back on ups-servers; restoring"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	var reasons []string
	for _, e := range b.inbox.events {
		if e.Phase == "start" {
			reasons = append(reasons, e.Reason)
		}
	}
	if len(reasons) != 2 || !strings.HasPrefix(reasons[0], "power: ups-servers on battery") || reasons[1] != "power: mains returned on ups-servers" {
		t.Errorf("reasons = %q", reasons)
	}
}

func TestSenseRestoresAfterTheControllerItselfLostPower(t *testing.T) {
	b, _ := senseBench(t, adapter.Up)
	if code, out, errOut := b.run("shutdown", "-reason", "power: ups-servers battery is low"); code != 0 {
		t.Fatalf("code = %d\n%s\n%s", code, out, errOut)
	}
	before := len(b.lab.Calls())
	out, _ := b.daemon(t)
	waitFor(t, out, "the restore to end", func() bool { return strings.Contains(out.String(), "run done") })
	if !strings.Contains(out.String(), "the last run was a power shutdown") {
		t.Errorf("output:\n%s", out)
	}
	if woke := strings.Join(b.lab.Calls()[before:], "\n"); !strings.Contains(woke, "wake nas") {
		t.Errorf("calls after restart = %q", woke)
	}
}

func TestSenseDoesNotRestoreAfterAManualShutdown(t *testing.T) {
	b, _ := senseBench(t, adapter.Up)
	if code, out, errOut := b.run("shutdown", "-reason", "moving the rack"); code != 0 {
		t.Fatalf("code = %d\n%s\n%s", code, out, errOut)
	}
	before := len(b.lab.Calls())
	out, stop := b.daemon(t)
	waitFor(t, out, "the first reading", func() bool { return strings.Contains(out.String(), "ups-servers: online") })
	time.Sleep(30 * time.Millisecond)
	stop()
	if got := b.lab.Calls()[before:]; len(got) != 0 {
		t.Errorf("calls = %v", got)
	}
}

func TestSenseOnce(t *testing.T) {
	b, srv := senseBench(t, adapter.Up)
	srv.Set("servers", "ups.status", "OB LB")
	srv.Set("servers", "battery.charge", "41")
	code, out, errOut := b.run("sense", "-once")
	if code != 1 {
		t.Errorf("code = %d, want 1 because ups-network cannot be read\n%s", code, errOut)
	}
	for _, want := range []string{
		"ups-servers    on battery, charge 41 % (estimate)",
		"finding: low battery was flagged 1s after mains was lost",
		"ups-network    unknown",
		"finding: no reading yet",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if calls := b.lab.Calls(); len(calls) != 0 {
		t.Errorf("-once acted: %v", calls)
	}
}

type nicHost struct{}

func (nicHost) Run(_ context.Context, target sshx.Target, _ string) (string, error) {
	return "eno1 02:00:00:00:00:01 g\nwlan0 02:00:00:00:00:99 d\ndocker0 02:00:00:00:00:98\n", nil
}

func TestFacts(t *testing.T) {
	b, srv := senseBench(t, adapter.Up)
	srv.Set("servers", "driver.name", "nutdrv_qx")
	srv.Set("servers", "battery.voltage", "13.4")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	data, err := os.ReadFile(b.file)
	if err != nil {
		t.Fatal(err)
	}
	old := "address: 192.0.2.19\n    power_group: ups-servers\n    shutdown: {adapter: sshdocker}\n    wake:\n      - {adapter: autopoweron}\n      - {adapter: wol, mac: \"02:00:00:00:00:19\"}\n    ready:\n      - {tcp: 22}"
	if !strings.Contains(string(data), old) {
		t.Fatal("the example no longer defines apps-box this way")
	}
	text := strings.Replace(string(data), old, strings.NewReplacer("192.0.2.19", "127.0.0.1", "{tcp: 22}", "{tcp: "+port+"}").Replace(old), 1)
	if err := os.WriteFile(b.file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}

	oldARP, oldSSH, oldTimeout := arpLookup, sshRunner, factsTimeout
	t.Cleanup(func() { arpLookup, sshRunner, factsTimeout = oldARP, oldSSH, oldTimeout })
	factsTimeout = 20 * time.Millisecond
	sshRunner = nicHost{}
	arpLookup = func(_ context.Context, address string) string {
		switch address {
		case "127.0.0.1":
			return "2:0:0:0:0:19"
		case "192.0.2.18":
			return "02:00:00:00:00:aa"
		}
		return ""
	}
	code, out, errOut := b.run("facts")
	if code != 0 {
		t.Fatalf("code = %d\n%s\n%s", code, out, errOut)
	}
	for _, want := range []string{
		"ups-servers  nut",
		"status      OL",
		"voltage     13.4",
		"this driver reports voltage only",
		"outlet cut  supported (shutdown.return)",
		"ups-network  mqtt",
		"apps-box  127.0.0.1\n    state       up\n    check       tcp " + port + ": ok\n    mac         2:0:0:0:0:19 (from the ARP cache)",
		"wake mac    02:00:00:00:00:19 for wol: matches",
		"nic         eno1 02:00:00:00:00:01, wake-on-LAN on",
		"nic         wlan0 02:00:00:00:00:99, wake-on-LAN off (d)",
		"nic         docker0 02:00:00:00:00:98, wake-on-LAN unknown",
		"gpu-box  192.0.2.18\n    state       down",
		"wake mac    02:00:00:00:00:18 for jetkvm: differs from the ARP cache",
		"nas  192.0.2.80\n    state       down",
		"not in this machine's ARP cache",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q", want)
		}
	}
	if got := strings.Count(out, "nic  "); got != 3 {
		t.Errorf("%d NIC rows; nodes that are down must not be logged in to:\n%s", got, out)
	}
}
