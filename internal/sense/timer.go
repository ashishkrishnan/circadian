package sense

import (
	"errors"
	"fmt"
	"strconv"
	"time"
)

// Timer stands in for a sensor on a UPS that has none. It follows another
// power group on the same mains and assumes its own battery lasts a
// measured time: once the followed group has been on battery for that
// long, less a margin, the timer reports Low.
//
// Options in the model:
//
//	follows      required; the power group whose mains state is copied
//	runtime_min  required; minutes this group's battery was measured to last
//	margin_min   minutes kept in hand (2)
type Timer struct {
	Follows string
	Runtime time.Duration
	Margin  time.Duration

	onBatterySince time.Time
}

// TimerFromOptions reads a Timer from the options of a power group's sense
// entry.
func TimerFromOptions(opts map[string]any) (*Timer, error) {
	t := &Timer{Margin: 2 * time.Minute}
	if t.Follows, _ = opts["follows"].(string); t.Follows == "" {
		return nil, errors.New("follows is required")
	}
	v, ok := opts["runtime_min"]
	if !ok {
		return nil, errors.New("runtime_min is required")
	}
	minutes, err := strconv.ParseFloat(fmt.Sprint(v), 64)
	if err != nil || minutes <= 0 {
		return nil, fmt.Errorf("runtime_min must be a positive number, got %v", v)
	}
	t.Runtime = time.Duration(minutes * float64(time.Minute))
	if v, ok := opts["margin_min"]; ok {
		minutes, err := strconv.ParseFloat(fmt.Sprint(v), 64)
		if err != nil || minutes < 0 {
			return nil, fmt.Errorf("margin_min must be a number, got %v", v)
		}
		t.Margin = time.Duration(minutes * float64(time.Minute))
	}
	if t.Margin >= t.Runtime {
		return nil, errors.New("margin_min must be less than runtime_min")
	}
	return t, nil
}

// Derive turns the followed group's reading into this group's. While the
// followed group is unknown, the timer keeps counting from the last time it
// saw the outage begin.
func (t *Timer) Derive(followed Reading, now time.Time) Reading {
	r := Reading{Mains: followed.Mains, At: followed.At}
	switch followed.Mains {
	case Online:
		t.onBatterySince = time.Time{}
		return r
	case OnBattery:
		if t.onBatterySince.IsZero() {
			t.onBatterySince = now
		}
	}
	if t.onBatterySince.IsZero() {
		return r
	}
	elapsed := now.Sub(t.onBatterySince)
	r.Low = elapsed >= t.Runtime-t.Margin
	left := max(t.Runtime-elapsed, 0)
	r.Estimates = map[string]string{"runtime_sec": strconv.Itoa(int(left.Seconds()))}
	return r
}
