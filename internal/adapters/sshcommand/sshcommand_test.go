package sshcommand_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"circadian/internal/adapter"
	"circadian/internal/adapters/sshcommand"
	"circadian/internal/sshx"
	"circadian/internal/sshx/sshtest"
)

func request(srv *sshtest.Server, opts map[string]any, notes *[]string) adapter.Request {
	o := map[string]any{"port": srv.Target.Port, "key": srv.Target.Key, "known_hosts": srv.Target.KnownHosts}
	for k, v := range opts {
		o[k] = v
	}
	return adapter.Request{Node: "tower", Address: srv.Target.Address, Options: o, Note: func(m string) { *notes = append(*notes, m) }}
}

func TestShutdown(t *testing.T) {
	srv := sshtest.Start(t, func(command string) sshtest.Reply {
		switch command {
		case "powerdown":
			return sshtest.Reply{Drop: true}
		case "docker stop plex":
			return sshtest.Reply{Exit: 1, Stderr: "No such container: plex"}
		}
		return sshtest.Reply{}
	})
	var notes []string
	req := request(srv, map[string]any{"command": "powerdown", "before": []any{"docker stop plex", "sync"}}, &notes)
	if err := (sshcommand.Adapter{SSH: sshx.Client{}}).Shutdown(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if got := srv.Commands(); !reflect.DeepEqual(got, []string{"docker stop plex", "sync", "powerdown"}) {
		t.Errorf("commands = %q", got)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "No such container") {
		t.Errorf("notes = %q", notes)
	}
}

func TestAFailingCommandIsAnError(t *testing.T) {
	srv := sshtest.Start(t, func(string) sshtest.Reply { return sshtest.Reply{Exit: 127, Stderr: "powerdown: not found"} })
	var notes []string
	err := (sshcommand.Adapter{SSH: sshx.Client{}}).Shutdown(context.Background(), request(srv, map[string]any{"command": "powerdown"}, &notes))
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("err = %v", err)
	}
}

func TestBadOptions(t *testing.T) {
	srv := sshtest.Start(t, func(string) sshtest.Reply { return sshtest.Reply{} })
	var notes []string
	for _, opts := range []map[string]any{
		{},
		{"command": "  "},
		{"command": "poweroff", "before": "sync"},
		{"command": "poweroff", "before": []any{7}},
	} {
		if err := (sshcommand.Adapter{SSH: sshx.Client{}}).Shutdown(context.Background(), request(srv, opts, &notes)); err == nil {
			t.Errorf("%v accepted", opts)
		}
	}
	if len(srv.Commands()) != 0 {
		t.Errorf("commands = %q", srv.Commands())
	}
}
