// Package fake is an in-memory lab for testing the sequencer.
package fake

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"circadian/internal/adapter"
	"circadian/internal/model"
)

// Lab tracks the state of pretend nodes and records what was done to them.
// Configure the exported fields before a run; they are not safe to change
// during one.
type Lab struct {
	// ShutdownFails makes shutting the node down return an error.
	ShutdownFails map[string]bool
	// ShutdownIgnored makes the node accept the shutdown and stay up.
	ShutdownIgnored map[string]bool
	// WakesWith names the only wake adapter that works for the node. Nodes
	// not listed wake with any adapter.
	WakesWith map[string]string
	// WakeFails makes the named wake adapter return an error.
	WakeFails map[string]bool
	// CutFails makes cutting the group's outlets return an error.
	CutFails map[string]bool
	// Notes are reported by the node's shutdown, which still succeeds.
	Notes map[string]string
	// Work is how long each shutdown or wake call takes.
	Work time.Duration
	// Hold, when set, keeps every shutdown or wake call in flight until
	// it is closed.
	Hold chan struct{}

	mu          sync.Mutex
	states      map[string]adapter.State
	calls       []string
	requests    []adapter.Request
	active      int
	maxParallel int
}

// NewLab returns a lab in which every node of the model is in the given state.
func NewLab(m *model.Model, state adapter.State) *Lab {
	l := &Lab{states: map[string]adapter.State{}}
	for name := range m.Nodes {
		l.states[name] = state
	}
	return l
}

// Set puts a node in a state.
func (l *Lab) Set(node string, state adapter.State) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.states[node] = state
}

// State returns the state of a node.
func (l *Lab) State(node string) adapter.State {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.states[node]
}

// Calls returns what was done, in order, as "shutdown core", "wake core
// via wol" or "cut ups-servers".
func (l *Lab) Calls() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.calls...)
}

// Requests returns every request the adapters received.
func (l *Lab) Requests() []adapter.Request {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]adapter.Request(nil), l.requests...)
}

// MaxParallel returns the largest number of calls that overlapped.
func (l *Lab) MaxParallel() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.maxParallel
}

// Registry returns adapters backed by the lab: the shutdown adapters and
// wake adapters named, and an outlet cutter for every sense adapter named.
func (l *Lab) Registry(shutdown, wake, sense []string) adapter.Registry {
	r := adapter.Registry{
		Shutdown: map[string]adapter.Shutdowner{},
		Wake:     map[string]adapter.Waker{},
		Outlets:  map[string]adapter.OutletCutter{},
		Prober:   prober{l},
	}
	for _, name := range shutdown {
		r.Shutdown[name] = shutdowner{l}
	}
	for _, name := range wake {
		r.Wake[name] = waker{l, name}
	}
	for _, name := range sense {
		r.Outlets[name] = cutter{l}
	}
	return r
}

func (l *Lab) begin(call string, req *adapter.Request) {
	l.mu.Lock()
	l.calls = append(l.calls, call)
	if req != nil {
		l.requests = append(l.requests, *req)
	}
	l.active++
	l.maxParallel = max(l.maxParallel, l.active)
	l.mu.Unlock()
	if l.Hold != nil {
		<-l.Hold
	}
	time.Sleep(l.Work)
}

func (l *Lab) end() {
	l.mu.Lock()
	l.active--
	l.mu.Unlock()
}

type shutdowner struct{ lab *Lab }

func (s shutdowner) Shutdown(_ context.Context, req adapter.Request) error {
	s.lab.begin("shutdown "+req.Node, &req)
	defer s.lab.end()
	if s.lab.ShutdownFails[req.Node] {
		return fmt.Errorf("shutdown of %s refused with options %v", req.Node, req.Options)
	}
	if note, ok := s.lab.Notes[req.Node]; ok {
		req.Notef("%s", note)
	}
	if !s.lab.ShutdownIgnored[req.Node] {
		s.lab.Set(req.Node, adapter.Down)
	}
	return nil
}

type waker struct {
	lab  *Lab
	name string
}

func (w waker) Wake(_ context.Context, req adapter.Request) error {
	w.lab.begin("wake "+req.Node+" via "+w.name, &req)
	defer w.lab.end()
	if w.lab.WakeFails[w.name] {
		return errors.New(w.name + " failed")
	}
	if only, ok := w.lab.WakesWith[req.Node]; !ok || only == w.name {
		w.lab.Set(req.Node, adapter.Up)
	}
	return nil
}

type prober struct{ lab *Lab }

func (p prober) Probe(_ context.Context, name string, _ model.Node) (adapter.State, error) {
	return p.lab.State(name), nil
}

type cutter struct{ lab *Lab }

func (c cutter) CutOutlets(_ context.Context, group string, _ model.Adapter) error {
	c.lab.begin("cut "+group, nil)
	defer c.lab.end()
	if c.lab.CutFails[group] {
		return errors.New("the UPS refused")
	}
	return nil
}
