package sense

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"circadian/internal/model"
	"circadian/internal/nut"
)

// NUT senses a UPS through a NUT server, by polling its status.
//
// Options in the model:
//
//	ups             required; name@host or name@host:port
//	username        for the outlet cut
//	password        for the outlet cut; use an env:// or file:// reference
//	poll_sec        seconds between polls (5)
//	low_window_sec  seconds the UPS must have been on battery before its
//	                low-battery flag is believed (60)
//	cut_command     instant command that cuts the outlets (shutdown.return)
//
// An aged battery sags so far under load that the UPS raises low-battery
// seconds after mains is lost. Inside the window that flag is reported as
// a finding instead of as Low, so the grace period still applies.
type NUT struct {
	UPS        string
	Addr       string
	Username   string
	Password   string
	Interval   time.Duration
	LowWindow  time.Duration
	CutCommand string
	Now        func() time.Time

	client          *nut.Client
	onBatterySince  time.Time
	lowInsideWindow time.Duration
}

// NUTFromOptions reads a NUT sensor from the options of a power group's
// sense entry.
func NUTFromOptions(opts map[string]any) (*NUT, error) {
	spec, _ := opts["ups"].(string)
	if spec == "" {
		return nil, errors.New("ups is required")
	}
	ups, addr, err := nut.ParseSpec(spec)
	if err != nil {
		return nil, err
	}
	n := &NUT{UPS: ups, Addr: addr, Interval: 5 * time.Second, LowWindow: 60 * time.Second, CutCommand: "shutdown.return"}
	n.Username, _ = opts["username"].(string)
	n.Password, _ = opts["password"].(string)
	if v, ok := opts["cut_command"].(string); ok && v != "" {
		n.CutCommand = v
	}
	for key, dst := range map[string]*time.Duration{"poll_sec": &n.Interval, "low_window_sec": &n.LowWindow} {
		v, ok := opts[key]
		if !ok {
			continue
		}
		sec, err := strconv.ParseFloat(fmt.Sprint(v), 64)
		if err != nil || sec < 0 || (key == "poll_sec" && sec == 0) {
			return nil, fmt.Errorf("%s must be a number of seconds, got %v", key, v)
		}
		*dst = time.Duration(sec * float64(time.Second))
	}
	return n, nil
}

// Watch implements Sensor. A poll that fails is reported as Unknown.
func (n *NUT) Watch(ctx context.Context, report func(Reading)) error {
	defer n.close()
	for {
		report(n.poll(ctx))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(n.Interval):
		}
	}
}

func (n *NUT) now() time.Time {
	if n.Now != nil {
		return n.Now()
	}
	return time.Now()
}

func (n *NUT) close() {
	if n.client != nil {
		n.client.Close()
		n.client = nil
	}
}

func (n *NUT) poll(ctx context.Context) Reading {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	status, estimates, err := n.read(ctx)
	if err != nil {
		n.close()
		return Reading{Mains: Unknown, At: n.now(), Findings: []string{"NUT: " + err.Error()}}
	}
	r := n.interpret(status)
	r.Estimates = estimates
	return r
}

func (n *NUT) read(ctx context.Context) (string, map[string]string, error) {
	if n.client == nil {
		c, err := nut.Dial(ctx, n.Addr)
		if err != nil {
			return "", nil, err
		}
		n.client = c
	}
	status, err := n.client.Var(ctx, n.UPS, "ups.status")
	if err != nil {
		return "", nil, err
	}
	estimates := map[string]string{}
	for label, name := range map[string]string{"charge_pct": "battery.charge", "runtime_sec": "battery.runtime"} {
		if v, err := n.client.Var(ctx, n.UPS, name); err == nil {
			estimates[label] = v
		}
	}
	return status, estimates, nil
}

func (n *NUT) interpret(status string) Reading {
	now := n.now()
	flags := map[string]bool{}
	for _, f := range strings.Fields(status) {
		flags[f] = true
	}
	r := Reading{At: now}
	switch {
	case flags["OB"]:
		r.Mains = OnBattery
	case flags["OL"]:
		r.Mains = Online
	default:
		r.Mains = Unknown
		r.Findings = append(r.Findings, fmt.Sprintf("UPS status %q says neither online nor on battery", status))
	}
	if flags["RB"] {
		r.Findings = append(r.Findings, "the UPS asks for its battery to be replaced")
	}
	if r.Mains != OnBattery {
		n.onBatterySince, n.lowInsideWindow = time.Time{}, 0
		return r
	}
	if n.onBatterySince.IsZero() {
		n.onBatterySince = now
	}
	held := now.Sub(n.onBatterySince)
	if flags["LB"] && held < n.LowWindow && n.lowInsideWindow == 0 {
		n.lowInsideWindow = max(held, time.Second)
	}
	if n.lowInsideWindow > 0 {
		r.Findings = append(r.Findings, fmt.Sprintf(
			"low battery was flagged %s after mains was lost: the battery, not the mains, is likely the problem",
			n.lowInsideWindow.Round(time.Second)))
	}
	r.Low = flags["FSD"] || flags["LB"] && held >= n.LowWindow
	return r
}

// NUTCutter tells a UPS to cut its outlets and restore them when mains
// returns. It implements adapter.OutletCutter for power groups sensed
// through NUT.
type NUTCutter struct{}

// CutOutlets implements adapter.OutletCutter.
func (NUTCutter) CutOutlets(ctx context.Context, _ string, senseEntry model.Adapter) error {
	n, err := NUTFromOptions(senseEntry.Options)
	if err != nil {
		return err
	}
	if n.Username == "" || n.Password == "" {
		return errors.New("username and password are required to command the UPS")
	}
	c, err := nut.Dial(ctx, n.Addr)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.Login(ctx, n.Username, n.Password); err != nil {
		return err
	}
	return c.InstCmd(ctx, n.UPS, n.CutCommand)
}
