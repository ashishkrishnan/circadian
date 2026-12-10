package sshx_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"circadian/internal/sshx"
	"circadian/internal/sshx/sshtest"
)

func TestRun(t *testing.T) {
	srv := sshtest.Start(t, func(command string) sshtest.Reply {
		switch command {
		case "hostname":
			return sshtest.Reply{Stdout: "box\n"}
		case "false":
			return sshtest.Reply{Exit: 3, Stderr: "nope\n"}
		case "sudo -n systemctl poweroff":
			return sshtest.Reply{Drop: true}
		}
		return sshtest.Reply{Exit: 127}
	})
	ctx := context.Background()
	var c sshx.Client

	out, err := c.Run(ctx, srv.Target, "hostname")
	if err != nil || out != "box\n" {
		t.Errorf("hostname: out=%q err=%v", out, err)
	}

	_, err = c.Run(ctx, srv.Target, "false")
	if err == nil || !strings.Contains(err.Error(), "nope") || !strings.Contains(err.Error(), "3") {
		t.Errorf("false: err=%v", err)
	}

	sudo := srv.Target
	sudo.Sudo = true
	if _, err := c.Run(ctx, sudo, "systemctl poweroff"); !errors.Is(err, sshx.ErrDisconnected) {
		t.Errorf("poweroff: err=%v, want ErrDisconnected", err)
	}

	want := []string{"hostname", "false", "sudo -n systemctl poweroff"}
	if got := srv.Commands(); !reflect.DeepEqual(got, want) {
		t.Errorf("commands = %v, want %v", got, want)
	}
}

func TestRunRefusesAnUnknownHostOrKey(t *testing.T) {
	srv := sshtest.Start(t, func(string) sshtest.Reply { return sshtest.Reply{} })
	other := sshtest.Start(t, func(string) sshtest.Reply { return sshtest.Reply{} })
	ctx := context.Background()
	var c sshx.Client

	wrongHost := srv.Target
	wrongHost.KnownHosts = other.Target.KnownHosts
	if _, err := c.Run(ctx, wrongHost, "true"); err == nil || !strings.Contains(err.Error(), "knownhosts") {
		t.Errorf("unknown host key: err=%v", err)
	}

	wrongKey := srv.Target
	wrongKey.Key = other.Target.Key
	if _, err := c.Run(ctx, wrongKey, "true"); err == nil || !strings.Contains(err.Error(), "unable to authenticate") {
		t.Errorf("unaccepted key: err=%v", err)
	}

	missingKey := srv.Target
	missingKey.Key = "/does/not/exist"
	if _, err := c.Run(ctx, missingKey, "true"); err == nil || !strings.Contains(err.Error(), "no usable SSH key") {
		t.Errorf("missing key: err=%v", err)
	}
	if got := len(srv.Commands()); got != 0 {
		t.Errorf("%d commands ran", got)
	}
}

func TestRunStopsWhenTheContextEnds(t *testing.T) {
	release := make(chan struct{})
	srv := sshtest.Start(t, func(string) sshtest.Reply {
		<-release
		return sshtest.Reply{}
	})
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := sshx.Client{}.Run(ctx, srv.Target, "sleep 600")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 5*time.Second {
		t.Errorf("err=%v after %s", err, time.Since(start))
	}
}

func TestTargetFromOptions(t *testing.T) {
	got, err := sshx.TargetFromOptions("192.0.2.18", map[string]any{
		"user": "ops", "port": uint64(2222), "key": "/keys/id", "known_hosts": "/keys/known", "sudo": true,
		"docker_stop_timeout": 120,
	})
	want := sshx.Target{Address: "192.0.2.18", Port: 2222, User: "ops", Key: "/keys/id", KnownHosts: "/keys/known", Sudo: true}
	if err != nil || got != want {
		t.Errorf("got %+v, %v", got, err)
	}
	got, err = sshx.TargetFromOptions("192.0.2.18", nil)
	if want := (sshx.Target{Address: "192.0.2.18", Port: 22, User: "root"}); err != nil || got != want {
		t.Errorf("defaults: got %+v, %v", got, err)
	}
	for _, bad := range []map[string]any{{"port": 0}, {"port": "ssh"}, {"port": 70000}, {"user": ""}, {"user": 7}} {
		if _, err := sshx.TargetFromOptions("192.0.2.18", bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}
