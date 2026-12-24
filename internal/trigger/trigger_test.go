package trigger

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"circadian/internal/model"
	"circadian/internal/sense"
)

type knob struct {
	mu      sync.Mutex
	reading sense.Reading
}

func (k *knob) set(mains sense.Mains, low bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.reading = sense.Reading{Mains: mains, Low: low}
}

func (k *knob) Watch(ctx context.Context, report func(sense.Reading)) error {
	for {
		k.mu.Lock()
		r := k.reading
		k.mu.Unlock()
		if r.Mains != "" {
			r.At = time.Now()
			report(r)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Millisecond):
		}
	}
}

type harness struct {
	t       *testing.T
	daemon  *Daemon
	servers *knob
	network *knob
	mu      sync.Mutex
	calls   []string
	logs    []string
}

func start(t *testing.T, event string, grace time.Duration, configure func(*Daemon)) *harness {
	t.Helper()
	h := &harness{t: t, servers: &knob{}, network: &knob{}}
	record := func(call string) {
		h.mu.Lock()
		h.calls = append(h.calls, call)
		h.mu.Unlock()
	}
	m := &model.Model{
		PowerGroups: map[string]model.PowerGroup{"ups-servers": {}, "ups-network": {}, "mains-only": {}},
		Controller:  &model.Controller{PowerGroup: "ups-network", SelfHalt: true},
	}
	m.Sequence.Shutdown.Trigger = &model.Trigger{Group: "ups-servers", Event: event, GraceMin: grace.Minutes()}
	h.daemon = &Daemon{
		Model:   m,
		Sensors: map[string]sense.Sensor{"ups-servers": h.servers, "ups-network": h.network},
		MaxAge:  50 * time.Millisecond,
		Tick:    time.Millisecond,
		Shutdown: func(_ context.Context, reason string) bool {
			record("shutdown: " + reason)
			return true
		},
		Restore: func(_ context.Context, reason string) bool {
			record("restore: " + reason)
			return true
		},
		Halt: func(context.Context) error {
			record("halt")
			return nil
		},
		Log: func(format string, args ...any) {
			h.mu.Lock()
			h.logs = append(h.logs, format)
			h.mu.Unlock()
		},
	}
	if configure != nil {
		configure(h.daemon)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = h.daemon.Run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return h
}

func (h *harness) got() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.calls...)
}

func (h *harness) wait(what string, ok func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	h.t.Fatalf("never saw %s; phase=%s calls=%v", what, h.daemon.Phase(), h.got())
}

func (h *harness) waitPhase(p Phase) {
	h.t.Helper()
	h.wait("phase "+string(p), func() bool { return h.daemon.Phase() == p })
}

func (h *harness) stays(p Phase, d time.Duration) {
	h.t.Helper()
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if got := h.daemon.Phase(); got != p {
			h.t.Fatalf("phase became %s, want it to stay %s; calls=%v", got, p, h.got())
		}
		time.Sleep(time.Millisecond)
	}
}

func TestOutageShutsDownAfterTheGraceAndRestoresWhenMainsReturns(t *testing.T) {
	h := start(t, "onbatt", 60*time.Millisecond, nil)
	h.servers.set(sense.Online, false)
	h.stays(Idle, 20*time.Millisecond)

	began := time.Now()
	h.servers.set(sense.OnBattery, false)
	h.waitPhase(Grace)
	h.waitPhase(Down)
	if waited := time.Since(began); waited < 60*time.Millisecond {
		t.Errorf("shut down after %s, before the grace period ended", waited)
	}
	h.stays(Down, 20*time.Millisecond)

	h.servers.set(sense.Online, false)
	h.waitPhase(Idle)
	want := []string{"shutdown: power: ups-servers on battery for 0.001 min", "restore: power: mains returned on ups-servers"}
	if got := h.got(); !reflect.DeepEqual(got, want) {
		t.Errorf("calls = %q, want %q", got, want)
	}
}

func TestMainsReturningDuringTheGraceCancelsTheShutdown(t *testing.T) {
	h := start(t, "onbatt", time.Minute, nil)
	if ends := h.daemon.GraceEnds(); !ends.IsZero() {
		t.Errorf("grace ends at %s before it began", ends)
	}
	h.servers.set(sense.OnBattery, false)
	h.waitPhase(Grace)
	if left := time.Until(h.daemon.GraceEnds()); left <= 50*time.Second || left > time.Minute {
		t.Errorf("grace ends in %s, want about a minute", left)
	}
	h.servers.set(sense.Online, false)
	h.waitPhase(Idle)
	h.stays(Idle, 20*time.Millisecond)
	if ends := h.daemon.GraceEnds(); !ends.IsZero() {
		t.Errorf("grace still ends at %s after mains returned", ends)
	}
	if got := h.got(); len(got) != 0 {
		t.Errorf("calls = %q", got)
	}
}

func TestLowBatteryEndsTheGraceAtOnce(t *testing.T) {
	h := start(t, "onbatt", time.Minute, nil)
	h.servers.set(sense.OnBattery, false)
	h.waitPhase(Grace)
	h.servers.set(sense.OnBattery, true)
	h.waitPhase(Down)
	if got := h.got(); !reflect.DeepEqual(got, []string{"shutdown: power: ups-servers battery is low"}) {
		t.Errorf("calls = %q", got)
	}
}

func TestLowBatteryTriggerIgnoresOnBattery(t *testing.T) {
	h := start(t, "lowbatt", 0, nil)
	h.servers.set(sense.OnBattery, false)
	h.stays(Idle, 30*time.Millisecond)
	h.servers.set(sense.OnBattery, true)
	h.waitPhase(Down)
}

func TestUnknownNeverStartsAndNeverCancels(t *testing.T) {
	h := start(t, "onbatt", 80*time.Millisecond, nil)
	h.stays(Idle, 30*time.Millisecond)
	h.servers.set(sense.Unknown, false)
	h.stays(Idle, 30*time.Millisecond)

	h.servers.set(sense.OnBattery, false)
	h.waitPhase(Grace)
	h.servers.set(sense.Unknown, false)
	h.waitPhase(Down)
	if got := h.got(); len(got) != 1 || !strings.HasPrefix(got[0], "shutdown: power: ups-servers on battery") {
		t.Errorf("calls = %q", got)
	}
}

func TestLowBatteryIsActedOnEvenWhenMainsIsUnknown(t *testing.T) {
	h := start(t, "onbatt", time.Minute, nil)
	h.servers.set(sense.Unknown, true)
	h.waitPhase(Down)
}

func TestLowBatteryWhileOnlineIsIgnored(t *testing.T) {
	h := start(t, "onbatt", time.Minute, nil)
	h.servers.set(sense.Online, true)
	h.network.set(sense.Online, true)
	h.stays(Idle, 30*time.Millisecond)
	if got := h.got(); len(got) != 0 {
		t.Errorf("calls = %q", got)
	}
}

func TestAStaleSensorBecomesUnknown(t *testing.T) {
	h := start(t, "onbatt", time.Minute, nil)
	h.servers.set(sense.Online, false)
	h.wait("online", func() bool { return h.daemon.States()["ups-servers"].Mains == sense.Online })
	h.servers.set("", false)
	h.wait("unknown", func() bool {
		r := h.daemon.States()["ups-servers"]
		return r.Mains == sense.Unknown && len(r.Findings) == 1
	})
	if got := h.daemon.States()["mains-only"]; got.Mains != sense.Unknown {
		t.Errorf("a group with no sensor = %+v", got)
	}
}

func TestPendingRestoreStartsInDown(t *testing.T) {
	h := start(t, "onbatt", time.Minute, func(d *Daemon) { d.PendingRestore = true })
	h.stays(Down, 20*time.Millisecond)
	h.servers.set(sense.OnBattery, false)
	h.stays(Down, 20*time.Millisecond)
	h.servers.set(sense.Online, false)
	h.waitPhase(Idle)
	if got := h.got(); !reflect.DeepEqual(got, []string{"restore: power: mains returned on ups-servers"}) {
		t.Errorf("calls = %q", got)
	}
}

func TestControllerHaltsItselfOnceAfterShuttingDown(t *testing.T) {
	h := start(t, "onbatt", time.Minute, nil)
	h.servers.set(sense.Online, false)
	h.network.set(sense.OnBattery, false)
	h.stays(Idle, 20*time.Millisecond)
	h.network.set(sense.OnBattery, true)
	h.wait("halt", func() bool { return len(h.got()) == 2 })
	time.Sleep(20 * time.Millisecond)
	want := []string{"shutdown: power: the controller's group ups-network is low", "halt"}
	if got := h.got(); !reflect.DeepEqual(got, want) {
		t.Errorf("calls = %q, want %q", got, want)
	}
}

func TestControllerSetsItsWakeAlarmBeforeHalting(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	var h *harness
	h = start(t, "onbatt", time.Minute, func(d *Daemon) {
		d.Model.Controller.WakeEveryMin = 20
		d.Now = func() time.Time { return now }
		d.MaxAge = time.Hour
		d.Alarm = func(_ context.Context, at time.Time) error {
			h.mu.Lock()
			h.calls = append(h.calls, "alarm "+at.Format("15:04"))
			h.mu.Unlock()
			return nil
		}
	})
	h.servers.set(sense.Online, false)
	h.network.set(sense.OnBattery, true)
	h.wait("halt", func() bool { return len(h.got()) == 3 })
	if got := h.got(); got[1] != "alarm 03:20" || got[2] != "halt" {
		t.Errorf("calls = %q", got)
	}
}

func TestControllerStillHaltsWhenTheAlarmFails(t *testing.T) {
	h := start(t, "onbatt", time.Minute, func(d *Daemon) {
		d.Model.Controller.WakeEveryMin = 20
		d.Alarm = func(context.Context, time.Time) error { return errors.New("no clock") }
	})
	h.servers.set(sense.Online, false)
	h.network.set(sense.OnBattery, true)
	h.wait("halt", func() bool { return len(h.got()) == 2 })
	if got := h.got(); got[1] != "halt" {
		t.Errorf("calls = %q", got)
	}
}

func TestControllerHaltsWithoutASecondShutdown(t *testing.T) {
	h := start(t, "onbatt", 0, nil)
	h.servers.set(sense.OnBattery, false)
	h.waitPhase(Down)
	h.network.set(sense.OnBattery, true)
	h.wait("halt", func() bool { return len(h.got()) == 2 })
	if got := h.got(); got[1] != "halt" {
		t.Errorf("calls = %q", got)
	}
}

func TestTimerGroupFollowsAnother(t *testing.T) {
	h := start(t, "onbatt", time.Minute, func(d *Daemon) {
		delete(d.Sensors, "ups-network")
		d.Timers = map[string]*sense.Timer{"ups-network": {Follows: "ups-servers", Runtime: 60 * time.Millisecond, Margin: 20 * time.Millisecond}}
	})
	h.servers.set(sense.OnBattery, false)
	h.wait("halt", func() bool {
		got := h.got()
		return len(got) > 0 && got[len(got)-1] == "halt"
	})
	if r := h.daemon.States()["ups-network"]; r.Mains != sense.OnBattery || !r.Low {
		t.Errorf("ups-network = %+v", r)
	}
}
