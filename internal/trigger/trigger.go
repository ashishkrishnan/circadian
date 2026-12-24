// Package trigger watches the power groups and starts the shutdown and
// restore sequences.
package trigger

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"circadian/internal/model"
	"circadian/internal/sense"
)

// Phase is where the daemon is in an outage.
type Phase string

// Phases. Grace is the wait between mains failing and the shutdown. Down
// means the shutdown has run and the daemon is waiting for mains.
const (
	Idle  Phase = "idle"
	Grace Phase = "grace"
	Down  Phase = "down"
)

// Daemon follows the trigger in the model:
//
//   - onbatt: when the trigger group goes on battery, wait grace_min; if
//     mains returns, cancel; otherwise shut down. A low battery ends the
//     wait at once.
//   - lowbatt: shut down when the trigger group's battery is low.
//
// After a shutdown it restores when the trigger group's mains is back. A
// group whose state is unknown never starts a grace period and never
// cancels one that is already counting. A fresh low-battery reading is
// acted on even when the sensor cannot tell whether mains is present. Once
// the controller has been told to halt, the daemon does nothing more.
//
// Shutdown and Restore run the sequences and report whether they went
// well. Halt powers the controller off; it is called, after a shutdown,
// when the controller's own power group runs low and the model asks for
// self_halt. Alarm sets the hardware clock to power the controller on at a
// time; it is called before Halt when the model has wake_every_min.
// PendingRestore starts the daemon in the Down phase, for a controller
// that lost power after shutting the lab down.
type Daemon struct {
	Model          *model.Model
	Sensors        map[string]sense.Sensor
	Timers         map[string]*sense.Timer
	MaxAge         time.Duration
	Shutdown       func(ctx context.Context, reason string) bool
	Restore        func(ctx context.Context, reason string) bool
	Halt           func(ctx context.Context) error
	Alarm          func(ctx context.Context, at time.Time) error
	PendingRestore bool
	Tick           time.Duration
	Now            func() time.Time
	Log            func(format string, args ...any)

	mu       sync.Mutex
	phase    Phase
	states   map[string]sense.Reading
	deadline time.Time
	halted   bool
	shown    map[string]string
}

// Phase returns the current phase.
func (d *Daemon) Phase() Phase {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.phase == "" {
		return d.initial()
	}
	return d.phase
}

// GraceEnds returns when the grace period ends and the shutdown starts.
// It is the zero time outside a grace period.
func (d *Daemon) GraceEnds() time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.phase != Grace {
		return time.Time{}
	}
	return d.deadline
}

func (d *Daemon) initial() Phase {
	if d.PendingRestore {
		return Down
	}
	return Idle
}

// States returns the latest state of every power group.
func (d *Daemon) States() map[string]sense.Reading {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make(map[string]sense.Reading, len(d.states))
	for k, v := range d.states {
		out[k] = v
	}
	return out
}

func (d *Daemon) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func (d *Daemon) logf(format string, args ...any) {
	if d.Log != nil {
		d.Log(format, args...)
	}
}

// Run watches until the context ends.
func (d *Daemon) Run(ctx context.Context) error {
	d.mu.Lock()
	d.phase = d.initial()
	d.shown = map[string]string{}
	d.mu.Unlock()

	trackers := map[string]*sense.Tracker{}
	var wg sync.WaitGroup
	for name, sensor := range d.Sensors {
		tr := &sense.Tracker{MaxAge: d.MaxAge}
		trackers[name] = tr
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = sensor.Watch(ctx, tr.Report)
		}()
	}
	defer wg.Wait()

	tick := d.Tick
	if tick <= 0 {
		tick = time.Second
	}
	for {
		d.observe(trackers)
		d.step(ctx)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(tick):
		}
	}
}

func (d *Daemon) observe(trackers map[string]*sense.Tracker) {
	now := d.now()
	states := map[string]sense.Reading{}
	for name := range d.Model.PowerGroups {
		if tr, ok := trackers[name]; ok {
			states[name] = tr.State(now)
		} else if _, isTimer := d.Timers[name]; !isTimer {
			states[name] = sense.Reading{Mains: sense.Unknown, At: now}
		}
	}
	for name, timer := range d.Timers {
		states[name] = timer.Derive(states[timer.Follows], now)
	}
	d.mu.Lock()
	d.states = states
	d.mu.Unlock()

	names := make([]string, 0, len(states))
	for name := range states {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		r := states[name]
		text := string(r.Mains)
		if r.Low {
			text += ", battery low"
		}
		if len(r.Findings) > 0 {
			text += " (" + strings.Join(r.Findings, "; ") + ")"
		}
		if d.shown[name] != text {
			d.shown[name] = text
			d.logf("%s: %s", name, text)
		}
	}
}

func (d *Daemon) step(ctx context.Context) {
	d.mu.Lock()
	phase, states := d.phase, d.states
	d.mu.Unlock()

	if d.halted {
		return
	}
	trig := d.Model.Sequence.Shutdown.Trigger
	if trig != nil {
		r := states[trig.Group]
		switch phase {
		case Idle:
			switch {
			case r.Low && r.Mains != sense.Online:
				d.fire(ctx, fmt.Sprintf("power: %s battery is low", trig.Group))
			case trig.Event == "onbatt" && r.Mains == sense.OnBattery:
				grace := time.Duration(trig.GraceMin * float64(time.Minute))
				d.mu.Lock()
				d.phase, d.deadline = Grace, d.now().Add(grace)
				d.mu.Unlock()
				d.logf("%s is on battery; shutting down in %s unless mains returns", trig.Group, grace)
			}
		case Grace:
			switch {
			case r.Mains == sense.Online:
				d.setPhase(Idle)
				d.logf("mains is back on %s; shutdown cancelled", trig.Group)
			case r.Low:
				d.fire(ctx, fmt.Sprintf("power: %s battery is low", trig.Group))
			case !d.now().Before(d.deadline):
				d.fire(ctx, fmt.Sprintf("power: %s on battery for %g min", trig.Group, trig.GraceMin))
			}
		case Down:
			if r.Mains == sense.Online {
				d.logf("mains is back on %s; restoring", trig.Group)
				d.Restore(ctx, fmt.Sprintf("power: mains returned on %s", trig.Group))
				d.setPhase(Idle)
			}
		}
	}

	ctl := d.Model.Controller
	if ctl == nil || !ctl.SelfHalt || d.Halt == nil || d.halted || ctx.Err() != nil {
		return
	}
	if r := states[ctl.PowerGroup]; r.Low && r.Mains != sense.Online {
		if d.Phase() != Down {
			d.fire(ctx, fmt.Sprintf("power: the controller's group %s is low", ctl.PowerGroup))
		}
		d.halted = true
		d.logf("%s is low; halting the controller", ctl.PowerGroup)
		if ctl.WakeEveryMin > 0 && d.Alarm != nil {
			at := d.now().Add(time.Duration(ctl.WakeEveryMin * float64(time.Minute)))
			if err := d.Alarm(ctx, at); err != nil {
				d.logf("the wake alarm was not set: %v", err)
			} else {
				d.logf("the controller wakes itself at %s", at.Format("15:04"))
			}
		}
		if err := d.Halt(ctx); err != nil {
			d.logf("halt failed: %v", err)
		}
	}
}

func (d *Daemon) setPhase(p Phase) {
	d.mu.Lock()
	d.phase = p
	d.mu.Unlock()
}

func (d *Daemon) fire(ctx context.Context, reason string) {
	d.logf("shutting down: %s", strings.TrimPrefix(reason, "power: "))
	d.Shutdown(ctx, reason)
	d.setPhase(Down)
}
