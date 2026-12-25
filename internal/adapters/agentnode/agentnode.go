// Package agentnode shuts a node down through the circadian agent running
// on it, and keeps that agent told whether the node is on battery.
package agentnode

import (
	"context"
	"errors"
	"fmt"
	"time"

	"circadian/internal/adapter"
	"circadian/internal/agent"
	"circadian/internal/model"
	"circadian/internal/secret"
)

// Name is the adapter name used in the model.
const Name = "agent"

// Adapter implements adapter.Shutdowner.
//
// Options:
//
//	token           required; the token the agent gave at adoption; use
//	                a file:// or env:// reference
//	fingerprint     required; the agent's certificate, as seen at adoption
//	port            the agent's port, if not 8793
//	wake_after_min  set the node's hardware clock to power it on this many
//	                minutes after the shutdown
//	dead_man_min    the agent shuts the node down by itself when it is on
//	                battery and has not heard from circadian for this long
type Adapter struct {
	Now func() time.Time
}

func number(v any) float64 {
	switch n := v.(type) {
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case uint64:
		return float64(n)
	case float64:
		return n
	}
	return 0
}

func client(address string, opts map[string]any) (*agent.Client, error) {
	token, _ := opts["token"].(string)
	fingerprint, _ := opts["fingerprint"].(string)
	if token == "" || fingerprint == "" {
		return nil, errors.New("token and fingerprint are required; adopt the node to get them")
	}
	return &agent.Client{Address: address, Port: int(number(opts["port"])), Token: token, Fingerprint: fingerprint}, nil
}

// Shutdown tells the agent to shut its node down.
func (a Adapter) Shutdown(ctx context.Context, req adapter.Request) error {
	c, err := client(req.Address, req.Options)
	if err != nil {
		return err
	}
	var wake time.Time
	if after := number(req.Options["wake_after_min"]); after > 0 {
		now := time.Now()
		if a.Now != nil {
			now = a.Now()
		}
		wake = now.Add(time.Duration(after * float64(time.Minute)))
	}
	notes, err := c.Shutdown(ctx, wake)
	for _, n := range notes {
		req.Notef("%s", n)
	}
	return err
}

// Beat tells every agent with a dead_man_min whether its node's power
// group is on battery. It returns what went wrong, by node; an agent that
// cannot be reached is expected during an outage.
func Beat(ctx context.Context, m *model.Model, onBattery func(group string) bool) map[string]error {
	failed := map[string]error{}
	for name, node := range m.Nodes {
		if node.Shutdown == nil || node.Shutdown.Adapter != Name {
			continue
		}
		limit := number(node.Shutdown.Options["dead_man_min"])
		if limit <= 0 {
			continue
		}
		var scrub secret.Scrubber
		opts, err := scrub.Resolve(node.Shutdown.Options)
		if err != nil {
			failed[name] = err
			continue
		}
		c, err := client(node.Address, opts)
		if err != nil {
			failed[name] = err
			continue
		}
		c.Timeout = 5 * time.Second
		if err := c.Beat(ctx, onBattery(node.PowerGroup), time.Duration(limit*float64(time.Minute))); err != nil {
			failed[name] = fmt.Errorf("%s", scrub.Scrub(err.Error()))
		}
	}
	return failed
}
