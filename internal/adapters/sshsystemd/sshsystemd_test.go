package sshsystemd_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"circadian/internal/adapter"
	"circadian/internal/adapters/sshsystemd"
	"circadian/internal/sshx"
	"circadian/internal/sshx/sshtest"
)

func request(srv *sshtest.Server, opts map[string]any, notes *[]string) adapter.Request {
	o := map[string]any{"port": srv.Target.Port, "key": srv.Target.Key, "known_hosts": srv.Target.KnownHosts}
	for k, v := range opts {
		o[k] = v
	}
	return adapter.Request{Node: "box", Address: srv.Target.Address, Options: o, Note: func(m string) { *notes = append(*notes, m) }}
}

func TestShutdown(t *testing.T) {
	srv := sshtest.Start(t, func(command string) sshtest.Reply {
		switch command {
		case "systemctl poweroff":
			return sshtest.Reply{Drop: true}
		case "systemctl stop backup.timer":
			return sshtest.Reply{Exit: 5, Stderr: "Unit backup.timer not loaded."}
		}
		return sshtest.Reply{}
	})
	var notes []string
	req := request(srv, map[string]any{"stop_units": []any{"myapp.service", "backup.timer"}}, &notes)
	if err := (sshsystemd.Adapter{SSH: sshx.Client{}}).Shutdown(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	want := []string{"systemctl stop myapp.service", "systemctl stop backup.timer", "systemctl poweroff"}
	if got := srv.Commands(); !reflect.DeepEqual(got, want) {
		t.Errorf("commands = %q, want %q", got, want)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "backup.timer") {
		t.Errorf("notes = %q", notes)
	}
}

func TestShutdownErrors(t *testing.T) {
	cases := []struct {
		name     string
		opts     map[string]any
		reply    sshtest.Reply
		contains string
		commands int
	}{
		{"poweroff refused", nil, sshtest.Reply{Exit: 1, Stderr: "access denied"}, "access denied", 1},
		{"units not a list", map[string]any{"stop_units": "a.service"}, sshtest.Reply{}, "stop_units", 0},
		{"unit with shell syntax", map[string]any{"stop_units": []any{"a.service; rm -rf /"}}, sshtest.Reply{}, "not a unit name", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := sshtest.Start(t, func(string) sshtest.Reply { return tc.reply })
			var notes []string
			err := (sshsystemd.Adapter{SSH: sshx.Client{}}).Shutdown(context.Background(), request(srv, tc.opts, &notes))
			if err == nil || !strings.Contains(err.Error(), tc.contains) {
				t.Errorf("err = %v", err)
			}
			if got := len(srv.Commands()); got != tc.commands {
				t.Errorf("%d commands ran, want %d", got, tc.commands)
			}
		})
	}
}
