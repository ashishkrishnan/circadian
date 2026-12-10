// Package sshsystemd shuts down a generic Linux host over SSH.
package sshsystemd

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"circadian/internal/adapter"
	"circadian/internal/sshx"
)

// Name is the adapter name used in the model.
const Name = "sshsystemd"

// Adapter implements adapter.Shutdowner.
//
// Options, besides the SSH options of sshx.TargetFromOptions:
//
//	stop_units  systemd units to stop, in order, before the host powers off
type Adapter struct {
	SSH sshx.Runner
}

var unitName = regexp.MustCompile(`^[A-Za-z0-9@._:\\-]+$`)

// Shutdown stops the listed units and powers the host off. A unit that
// fails to stop is reported as a note.
func (a Adapter) Shutdown(ctx context.Context, req adapter.Request) error {
	target, err := sshx.TargetFromOptions(req.Address, req.Options)
	if err != nil {
		return err
	}
	var units []string
	if v, ok := req.Options["stop_units"]; ok {
		items, isList := v.([]any)
		if !isList {
			return errors.New("stop_units must be a list")
		}
		for _, item := range items {
			unit, isString := item.(string)
			if !isString || !unitName.MatchString(unit) {
				return fmt.Errorf("stop_units: %v is not a unit name", item)
			}
			units = append(units, unit)
		}
	}
	for _, unit := range units {
		if _, err := a.SSH.Run(ctx, target, "systemctl stop "+unit); err != nil {
			req.Notef("stop %s: %v", unit, err)
		}
	}
	if _, err := a.SSH.Run(ctx, target, "systemctl poweroff"); err != nil && !errors.Is(err, sshx.ErrDisconnected) {
		return fmt.Errorf("poweroff: %w", err)
	}
	return nil
}
