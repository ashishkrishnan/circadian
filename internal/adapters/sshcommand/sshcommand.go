// Package sshcommand shuts a host down by running one command over SSH.
// It suits anything with an SSH server and a shutdown command: Unraid
// (powerdown), Synology (poweroff), Windows with OpenSSH (shutdown /s /t
// 0), BSD (shutdown -p now).
package sshcommand

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"circadian/internal/adapter"
	"circadian/internal/sshx"
)

// Name is the adapter name used in the model.
const Name = "sshcommand"

// Adapter implements adapter.Shutdowner.
//
// Options, besides the SSH options of sshx.TargetFromOptions:
//
//	command  required; the command that shuts the host down
//	before   commands to run first, in order; a failure is a note
type Adapter struct {
	SSH sshx.Runner
}

// Shutdown runs the before commands and then the shutdown command. The
// connection dropping during the shutdown command is expected.
func (a Adapter) Shutdown(ctx context.Context, req adapter.Request) error {
	command, _ := req.Options["command"].(string)
	if strings.TrimSpace(command) == "" {
		return errors.New("command is required")
	}
	var before []string
	if v, ok := req.Options["before"]; ok {
		items, isList := v.([]any)
		if !isList {
			return errors.New("before must be a list of commands")
		}
		for _, item := range items {
			text, isString := item.(string)
			if !isString || strings.TrimSpace(text) == "" {
				return fmt.Errorf("before: %v is not a command", item)
			}
			before = append(before, text)
		}
	}
	target, err := sshx.TargetFromOptions(req.Address, req.Options)
	if err != nil {
		return err
	}
	for _, text := range before {
		if _, err := a.SSH.Run(ctx, target, text); err != nil {
			req.Notef("%s: %v", text, err)
		}
	}
	if _, err := a.SSH.Run(ctx, target, command); err != nil && !errors.Is(err, sshx.ErrDisconnected) {
		return fmt.Errorf("%s: %w", command, err)
	}
	return nil
}
