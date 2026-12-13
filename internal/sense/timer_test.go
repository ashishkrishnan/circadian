package sense

import (
	"testing"
	"time"
)

func TestTimer(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	timer, err := TimerFromOptions(map[string]any{"follows": "ups-servers", "runtime_min": 40, "margin_min": 5})
	if err != nil {
		t.Fatal(err)
	}
	steps := []struct {
		after   time.Duration
		mains   Mains
		want    Mains
		low     bool
		runtime string
	}{
		{0, Online, Online, false, ""},
		{time.Minute, OnBattery, OnBattery, false, "2400"},
		{20 * time.Minute, OnBattery, OnBattery, false, "1260"},
		{30 * time.Minute, Unknown, Unknown, false, "660"},
		{36 * time.Minute, Unknown, Unknown, true, "300"},
		{37 * time.Minute, OnBattery, OnBattery, true, "240"},
		{50 * time.Minute, OnBattery, OnBattery, true, "0"},
		{51 * time.Minute, Online, Online, false, ""},
		{52 * time.Minute, OnBattery, OnBattery, false, "2400"},
	}
	for i, s := range steps {
		now := t0.Add(s.after)
		got := timer.Derive(Reading{Mains: s.mains, At: now}, now)
		if got.Mains != s.want || got.Low != s.low || got.Estimates["runtime_sec"] != s.runtime {
			t.Errorf("step %d: mains=%s low=%v estimates=%v", i, got.Mains, got.Low, got.Estimates)
		}
	}

	if got := (&Timer{Runtime: time.Hour}).Derive(Reading{Mains: Unknown}, t0); got.Low || got.Mains != Unknown {
		t.Errorf("unknown before any outage: %+v", got)
	}
	for _, bad := range []map[string]any{
		{}, {"follows": "g"}, {"follows": "g", "runtime_min": 0}, {"follows": "g", "runtime_min": "long"},
		{"follows": "g", "runtime_min": 5, "margin_min": 5}, {"follows": "g", "runtime_min": 5, "margin_min": -1},
	} {
		if _, err := TimerFromOptions(bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}
