package sense

import (
	"strings"
	"testing"
	"time"
)

func TestTracker(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	var tr Tracker

	if got := tr.State(t0); got.Mains != Unknown || got.Findings[0] != "no reading yet" {
		t.Errorf("before any reading: %+v", got)
	}

	tr.Report(Reading{Mains: OnBattery, Low: true, At: t0})
	if got := tr.State(t0.Add(30 * time.Second)); got.Mains != OnBattery || !got.Low {
		t.Errorf("fresh reading: %+v", got)
	}

	got := tr.State(t0.Add(31 * time.Second))
	if got.Mains != Unknown || got.Low || !strings.Contains(got.Findings[0], "no reading for 31s") {
		t.Errorf("stale reading: %+v", got)
	}

	tr.MaxAge = time.Minute
	if got := tr.State(t0.Add(31 * time.Second)); got.Mains != OnBattery {
		t.Errorf("with a longer MaxAge: %+v", got)
	}
}
