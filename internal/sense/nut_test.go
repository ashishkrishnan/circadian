package sense

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"circadian/internal/model"
	"circadian/internal/nut/nuttest"
)

func TestNUTInterpretsStatus(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	type step struct {
		after   time.Duration
		status  string
		mains   Mains
		low     bool
		finding string
	}
	cases := []struct {
		name  string
		steps []step
	}{
		{"online", []step{{0, "OL CHRG", Online, false, ""}}},
		{"healthy outage: low is believed once the window has passed", []step{
			{0, "OL", Online, false, ""},
			{5 * time.Second, "OB DISCHRG", OnBattery, false, ""},
			{50 * time.Second, "OB DISCHRG", OnBattery, false, ""},
			{70 * time.Second, "OB LB", OnBattery, true, ""},
		}},
		{"aged battery: low with on-battery is a finding, not a trigger", []step{
			{0, "OL", Online, false, ""},
			{5 * time.Second, "OB LB", OnBattery, false, "flagged 1s after mains was lost"},
			{30 * time.Second, "OB LB", OnBattery, false, "likely the problem"},
			{66 * time.Second, "OB LB", OnBattery, true, "likely the problem"},
		}},
		{"mains returns and the next outage starts a new window", []step{
			{0, "OB", OnBattery, false, ""},
			{90 * time.Second, "OB LB", OnBattery, true, ""},
			{100 * time.Second, "OL CHRG LB", Online, false, ""},
			{200 * time.Second, "OB LB", OnBattery, false, "flagged 1s"},
		}},
		{"forced shutdown is believed at once", []step{{0, "OB FSD", OnBattery, true, ""}}},
		{"replace battery", []step{{0, "OL RB", Online, false, "battery to be replaced"}}},
		{"neither flag", []step{{0, "BYPASS", Unknown, false, "neither online nor on battery"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var now time.Time
			n := &NUT{LowWindow: 60 * time.Second, Now: func() time.Time { return now }}
			for i, s := range tc.steps {
				now = t0.Add(s.after)
				got := n.interpret(s.status)
				findings := strings.Join(got.Findings, "; ")
				if got.Mains != s.mains || got.Low != s.low || !strings.Contains(findings, s.finding) || (s.finding == "" && findings != "") {
					t.Errorf("step %d (%s): mains=%s low=%v findings=%q", i, s.status, got.Mains, got.Low, findings)
				}
			}
		})
	}
}

func TestNUTWatch(t *testing.T) {
	srv := nuttest.Start(t)
	srv.Set("servers", "ups.status", "OL")
	srv.Set("servers", "battery.charge", "87")
	n, err := NUTFromOptions(map[string]any{"ups": "servers@" + srv.Addr, "poll_sec": 0.01})
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var readings []Reading
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = n.Watch(ctx, func(r Reading) {
			mu.Lock()
			readings = append(readings, r)
			mu.Unlock()
		})
		close(done)
	}()
	waitFor := func(what string, ok func(Reading) bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			last := Reading{}
			if len(readings) > 0 {
				last = readings[len(readings)-1]
			}
			mu.Unlock()
			if ok(last) {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("never saw %s", what)
	}

	waitFor("online with an estimate", func(r Reading) bool {
		return r.Mains == Online && reflect.DeepEqual(r.Estimates, map[string]string{"charge_pct": "87"})
	})
	srv.Set("servers", "ups.status", "OB")
	waitFor("on battery", func(r Reading) bool { return r.Mains == OnBattery })
	srv.SetDown(true)
	srv.Set("servers", "ups.status", "OL")
	waitFor("unknown while upsd is down", func(r Reading) bool {
		return r.Mains == Unknown && len(r.Findings) == 1 && strings.HasPrefix(r.Findings[0], "NUT: ")
	})
	srv.SetDown(false)
	waitFor("online again after reconnecting", func(r Reading) bool { return r.Mains == Online })

	cancel()
	<-done
}

func TestNUTFromOptions(t *testing.T) {
	n, err := NUTFromOptions(map[string]any{"ups": "servers@controller", "username": "u", "password": "p", "poll_sec": uint64(2), "low_window_sec": 0})
	if err != nil {
		t.Fatal(err)
	}
	if n.UPS != "servers" || n.Addr != "controller:3493" || n.Interval != 2*time.Second || n.LowWindow != 0 || n.CutCommand != "shutdown.return" {
		t.Errorf("got %+v", n)
	}
	for _, bad := range []map[string]any{{}, {"ups": "servers"}, {"ups": "a@b", "poll_sec": 0}, {"ups": "a@b", "low_window_sec": "soon"}} {
		if _, err := NUTFromOptions(bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestNUTCutter(t *testing.T) {
	srv := nuttest.Start(t)
	srv.Set("servers", "ups.status", "OB")
	entry := func(extra map[string]any) model.Adapter {
		opts := map[string]any{"ups": "servers@" + srv.Addr}
		for k, v := range extra {
			opts[k] = v
		}
		return model.Adapter{Adapter: "nut", Options: opts}
	}
	ctx := context.Background()

	if err := (NUTCutter{}).CutOutlets(ctx, "ups-servers", entry(map[string]any{"username": "circadian", "password": "pw"})); err != nil {
		t.Fatal(err)
	}
	if got := srv.Commands(); !reflect.DeepEqual(got, []string{"servers shutdown.return"}) {
		t.Errorf("commands = %v", got)
	}

	cases := []struct {
		extra    map[string]any
		contains string
	}{
		{nil, "username and password are required"},
		{map[string]any{"username": "circadian", "password": "wrong"}, "ACCESS-DENIED"},
		{map[string]any{"username": "circadian", "password": "pw", "cut_command": "load.off"}, "CMD-NOT-SUPPORTED"},
	}
	for _, tc := range cases {
		err := (NUTCutter{}).CutOutlets(ctx, "ups-servers", entry(tc.extra))
		if err == nil || !strings.Contains(err.Error(), tc.contains) {
			t.Errorf("%v: err = %v", tc.extra, err)
		}
	}
	if got := len(srv.Commands()); got != 1 {
		t.Errorf("%d commands accepted", got)
	}
}
