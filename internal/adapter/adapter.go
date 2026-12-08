// Package adapter defines the contracts between the sequencer and anything
// hardware- or platform-specific.
package adapter

import (
	"context"

	"circadian/internal/model"
)

// State is what a probe says about a node.
type State string

// States.
const (
	Up      State = "up"
	Down    State = "down"
	Unknown State = "unknown"
)

// Request names the node an adapter acts on and carries the adapter's
// options from the model, with secret references already resolved.
type Request struct {
	Node    string
	Address string
	Options map[string]any
	Devices map[string]model.Adapter
}

// Shutdowner shuts a node down. It returns once the shutdown is under way;
// the sequencer confirms the result with a Prober.
type Shutdowner interface {
	Shutdown(ctx context.Context, req Request) error
}

// Waker tries to power a node on. It returns once the attempt is made; the
// sequencer confirms the result with a Prober.
type Waker interface {
	Wake(ctx context.Context, req Request) error
}

// Prober reports whether a node is up, meaning its ready checks pass, or
// down, meaning it no longer answers.
type Prober interface {
	Probe(ctx context.Context, name string, node model.Node) (State, error)
}

// OutletCutter tells a power group to cut its outlets and restore them when
// mains returns.
type OutletCutter interface {
	CutOutlets(ctx context.Context, group string, sense model.Adapter) error
}

// Registry holds the adapters available to a run, keyed by the adapter name
// used in the model. Outlets is keyed by the power group's sense adapter.
type Registry struct {
	Shutdown map[string]Shutdowner
	Wake     map[string]Waker
	Outlets  map[string]OutletCutter
	Prober   Prober
}
