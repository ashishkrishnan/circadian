// Package adapter defines the contracts between the sequencer and anything
// hardware- or platform-specific.
package adapter

import (
	"context"
	"errors"
	"fmt"
	"strings"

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
// options from the model, with secret references already resolved. Note,
// when set, records something worth knowing about a step that still
// succeeded, such as a container that had to be killed.
type Request struct {
	Node    string
	Address string
	Options map[string]any
	Devices map[string]model.Adapter
	Note    func(message string)
}

// Notef calls Note if it is set.
func (r Request) Notef(format string, args ...any) {
	if r.Note != nil {
		r.Note(fmt.Sprintf(format, args...))
	}
}

// Device returns the device named by the request's device option.
func (r Request) Device() (string, model.Adapter, error) {
	name, _ := r.Options["device"].(string)
	if name == "" {
		return "", model.Adapter{}, errors.New("device is required")
	}
	dev, ok := r.Devices[name]
	if !ok {
		return name, model.Adapter{}, fmt.Errorf("device %q is not defined", name)
	}
	return name, dev, nil
}

// DeviceURL returns the base URL of a device: its url option, or http://
// followed by its address option.
func DeviceURL(name string, dev model.Adapter) (string, error) {
	if u, _ := dev.Options["url"].(string); u != "" {
		return strings.TrimRight(u, "/"), nil
	}
	address, _ := dev.Options["address"].(string)
	if address == "" {
		return "", fmt.Errorf("device %q has no address", name)
	}
	return "http://" + address, nil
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
