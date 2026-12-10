package sshdocker_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"circadian/internal/adapter"
	"circadian/internal/adapters/sshdocker"
	"circadian/internal/sshx"
	"circadian/internal/sshx/sshtest"
)

const containers = `a1 ghcr.io/example/web:1.4 web
b2 postgres:16 db
c3 registry.example/team/redis-stack:7 cache
d4 example/worker worker
e5 example/custom-store@sha256:abc ledger
`

func request(srv *sshtest.Server, opts map[string]any, notes *[]string) adapter.Request {
	o := map[string]any{"port": srv.Target.Port, "key": srv.Target.Key, "known_hosts": srv.Target.KnownHosts}
	for k, v := range opts {
		o[k] = v
	}
	return adapter.Request{
		Node:    "box",
		Address: srv.Target.Address,
		Options: o,
		Note:    func(m string) { *notes = append(*notes, m) },
	}
}

func handler(overrides map[string]sshtest.Reply) func(string) sshtest.Reply {
	return func(command string) sshtest.Reply {
		for prefix, reply := range overrides {
			if strings.HasPrefix(command, prefix) {
				return reply
			}
		}
		switch {
		case strings.HasPrefix(command, "docker ps"):
			return sshtest.Reply{Stdout: containers}
		case command == "systemctl poweroff":
			return sshtest.Reply{Drop: true}
		}
		return sshtest.Reply{}
	}
}

func TestShutdownOrder(t *testing.T) {
	srv := sshtest.Start(t, handler(nil))
	var notes []string
	a := sshdocker.Adapter{SSH: sshx.Client{}}
	req := request(srv, map[string]any{"docker_stop_timeout": uint64(45), "databases": []any{"ledger"}}, &notes)
	if err := a.Shutdown(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"docker ps --format '{{.ID}} {{.Image}} {{.Names}}'",
		"docker stop -t 45 a1 d4",
		"docker stop -t 120 b2 c3 e5",
		"systemctl stop docker.socket docker.service",
		"umount -a -t nfs,nfs4",
		"systemctl poweroff",
	}
	if got := srv.Commands(); !reflect.DeepEqual(got, want) {
		t.Errorf("commands:\n got %q\nwant %q", got, want)
	}
	if len(notes) != 0 {
		t.Errorf("notes = %v", notes)
	}
}

func TestShutdownOfAHostWithNoContainers(t *testing.T) {
	srv := sshtest.Start(t, handler(map[string]sshtest.Reply{"docker ps": {}}))
	var notes []string
	if err := (sshdocker.Adapter{SSH: sshx.Client{}}).Shutdown(context.Background(), request(srv, nil, &notes)); err != nil {
		t.Fatal(err)
	}
	for _, c := range srv.Commands() {
		if strings.HasPrefix(c, "docker stop") {
			t.Errorf("ran %q", c)
		}
	}
}

func TestFailedStepsAreNotedAndTheHostStillPowersOff(t *testing.T) {
	srv := sshtest.Start(t, handler(map[string]sshtest.Reply{
		"docker stop -t 30":     {Exit: 1, Stderr: "cannot stop a1"},
		"umount -a -t nfs,nfs4": {Exit: 32, Stderr: "target is busy"},
	}))
	var notes []string
	if err := (sshdocker.Adapter{SSH: sshx.Client{}}).Shutdown(context.Background(), request(srv, nil, &notes)); err != nil {
		t.Fatal(err)
	}
	commands := srv.Commands()
	if commands[len(commands)-1] != "systemctl poweroff" || commands[len(commands)-2] != "umount -a -f -l -t nfs,nfs4" {
		t.Errorf("commands = %q", commands)
	}
	joined := strings.Join(notes, "\n")
	if len(notes) != 2 || !strings.Contains(joined, "cannot stop a1") || !strings.Contains(joined, "target is busy") {
		t.Errorf("notes = %q", notes)
	}
}

func TestShutdownErrors(t *testing.T) {
	cases := []struct {
		name      string
		overrides map[string]sshtest.Reply
		opts      map[string]any
		contains  string
		commands  int
	}{
		{"docker is not there", map[string]sshtest.Reply{"docker ps": {Exit: 127, Stderr: "docker: not found"}}, nil, "list containers", 1},
		{"poweroff is refused", map[string]sshtest.Reply{"systemctl poweroff": {Exit: 1, Stderr: "access denied"}}, nil, "access denied", 6},
		{"bad timeout", nil, map[string]any{"docker_stop_timeout": "soon"}, "docker_stop_timeout", 0},
		{"bad databases", nil, map[string]any{"databases": "db"}, "databases", 0},
		{"bad port", nil, map[string]any{"port": "ssh"}, "port", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := sshtest.Start(t, handler(tc.overrides))
			var notes []string
			err := (sshdocker.Adapter{SSH: sshx.Client{}}).Shutdown(context.Background(), request(srv, tc.opts, &notes))
			if err == nil || !strings.Contains(err.Error(), tc.contains) {
				t.Errorf("err = %v, want it to contain %q", err, tc.contains)
			}
			if got := len(srv.Commands()); got != tc.commands {
				t.Errorf("%d commands ran, want %d: %q", got, tc.commands, srv.Commands())
			}
		})
	}
}

func TestSudo(t *testing.T) {
	srv := sshtest.Start(t, handler(map[string]sshtest.Reply{
		"sudo -n docker ps":          {Stdout: "a1 example/web web\n"},
		"sudo -n systemctl poweroff": {Drop: true},
	}))
	var notes []string
	req := request(srv, map[string]any{"sudo": true, "user": "ops"}, &notes)
	if err := (sshdocker.Adapter{SSH: sshx.Client{}}).Shutdown(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	for _, c := range srv.Commands() {
		if !strings.HasPrefix(c, "sudo -n ") {
			t.Errorf("%q ran without sudo", c)
		}
	}
	if users := srv.Users(); users[0] != "ops" {
		t.Errorf("connected as %q", users[0])
	}
}
