// Package sense reports the state of power groups: whether mains is
// present, and whether the battery is about to run out.
package sense

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Mains is whether a power group has mains power.
type Mains string

// Mains states. Unknown means the sensor cannot say: it is unreachable, or
// its last reading is too old to trust. Unknown is never treated as online.
const (
	Online    Mains = "online"
	OnBattery Mains = "on_battery"
	Unknown   Mains = "unknown"
)

// Reading is what a sensor knows about its power group at one moment.
//
// Low means the battery is nearly empty and the shutdown must start now.
// Estimates are values the UPS guesses, such as charge and runtime; they
// are for display and never decide anything. Findings are health problems
// worth showing to a person.
type Reading struct {
	Mains     Mains
	Low       bool
	At        time.Time
	Estimates map[string]string
	Findings  []string
}

// Sensor watches one power group. Watch reports a reading whenever it has
// one, and returns when the context ends.
type Sensor interface {
	Watch(ctx context.Context, report func(Reading)) error
}

// Tracker holds the latest reading of a power group and turns a reading
// that is too old into Unknown. The zero value is ready to use.
type Tracker struct {
	// MaxAge is how old a reading may be; 30 seconds if zero.
	MaxAge time.Duration

	mu   sync.Mutex
	last Reading
	seen bool
}

// Report records a reading.
func (t *Tracker) Report(r Reading) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.last, t.seen = r, true
}

// State returns the latest reading, or Unknown with a finding when there
// is none or it is older than MaxAge.
func (t *Tracker) State(now time.Time) Reading {
	t.mu.Lock()
	defer t.mu.Unlock()
	maxAge := t.MaxAge
	if maxAge <= 0 {
		maxAge = 30 * time.Second
	}
	if !t.seen {
		return Reading{Mains: Unknown, At: now, Findings: []string{"no reading yet"}}
	}
	if age := now.Sub(t.last.At); age > maxAge {
		stale := Reading{Mains: Unknown, At: t.last.At}
		stale.Findings = append(stale.Findings, fmt.Sprintf("no reading for %s", age.Round(time.Second)))
		return stale
	}
	return t.last
}
