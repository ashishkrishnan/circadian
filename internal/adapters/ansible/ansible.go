// Package ansible runs a playbook as a shutdown or wake step. It is the
// escape hatch for a machine no other adapter fits.
package ansible

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"

	"circadian/internal/adapter"
)

// Name is the adapter name used in the model.
const Name = "ansible"

// Adapter implements adapter.Shutdowner and adapter.Waker.
//
// Options:
//
//	playbook    required; path of the playbook
//	inventory   inventory file or host list
//	limit       hosts to limit the run to (the node's name)
//	extra_vars  variables passed to the playbook
//
// The playbook also gets circadian_node, circadian_address and
// circadian_action (shutdown or wake) as variables. It must return once
// the shutdown or wake is under way.
type Adapter struct {
	// Run executes ansible-playbook; exec is used if nil.
	Run func(ctx context.Context, args []string) (output string, err error)
}

// Shutdown runs the playbook with circadian_action=shutdown.
func (a Adapter) Shutdown(ctx context.Context, req adapter.Request) error {
	return a.play(ctx, req, "shutdown")
}

// Wake runs the playbook with circadian_action=wake.
func (a Adapter) Wake(ctx context.Context, req adapter.Request) error {
	return a.play(ctx, req, "wake")
}

func (a Adapter) play(ctx context.Context, req adapter.Request, action string) error {
	playbook, _ := req.Options["playbook"].(string)
	if playbook == "" || strings.HasPrefix(playbook, "-") {
		return errors.New("playbook is required")
	}
	var args []string
	if inventory, _ := req.Options["inventory"].(string); inventory != "" {
		args = append(args, "-i", inventory)
	}
	limit, _ := req.Options["limit"].(string)
	if limit == "" {
		limit = req.Node
	}
	args = append(args, "--limit", limit)
	vars := map[string]string{"circadian_node": req.Node, "circadian_address": req.Address, "circadian_action": action}
	if extra, ok := req.Options["extra_vars"]; ok {
		m, isMap := extra.(map[string]any)
		if !isMap {
			return errors.New("extra_vars must be a map")
		}
		for k, v := range m {
			vars[k] = fmt.Sprint(v)
		}
	}
	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "-e", k+"="+vars[k])
	}
	args = append(args, "--", playbook)
	run := a.Run
	if run == nil {
		run = func(ctx context.Context, args []string) (string, error) {
			out, err := exec.CommandContext(ctx, "ansible-playbook", args...).CombinedOutput()
			return string(out), err
		}
	}
	out, err := run(ctx, args)
	if err != nil {
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) > 6 {
			lines = lines[len(lines)-6:]
		}
		return fmt.Errorf("ansible-playbook %s: %w: %s", playbook, err, strings.Join(lines, " | "))
	}
	return nil
}
