package agentnode

import (
	"context"
	"crypto/tls"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"circadian/internal/adapter"
	"circadian/internal/agent"
	"circadian/internal/model"
)

type node struct {
	mu    sync.Mutex
	calls []string
	opts  map[string]any
	agent *agent.Agent
}

func (n *node) got() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return strings.Join(n.calls, ",")
}

func adopted(t *testing.T) *node {
	t.Helper()
	n := &node{}
	did := func(call string) {
		n.mu.Lock()
		n.calls = append(n.calls, call)
		n.mu.Unlock()
	}
	n.agent = &agent.Agent{Dir: t.TempDir(), Name: "tower", Host: agent.Host{
		Halt:  func(context.Context) error { did("halt"); return nil },
		Alarm: func(_ context.Context, at time.Time) error { did("alarm " + at.UTC().Format("15:04")); return nil },
	}}
	code, err := n.agent.Open()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(n.agent.Handler())
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{n.agent.Certificate()}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "https://"))
	p, _ := strconv.Atoi(port)
	c := &agent.Client{Address: "127.0.0.1", Port: p}
	token, err := c.Pair(context.Background(), code)
	if err != nil {
		t.Fatal(err)
	}
	n.opts = map[string]any{"token": token, "fingerprint": c.Fingerprint, "port": p}
	return n
}

func (n *node) wait(t *testing.T, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for n.got() != want {
		if time.Now().After(deadline) {
			t.Fatalf("calls = %q, want %q", n.got(), want)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestShutdownThroughTheAgent(t *testing.T) {
	n := adopted(t)
	n.opts["wake_after_min"] = 30
	a := Adapter{Now: func() time.Time { return time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC) }}
	if err := a.Shutdown(context.Background(), adapter.Request{Node: "tower", Address: "127.0.0.1", Options: n.opts}); err != nil {
		t.Fatal(err)
	}
	n.wait(t, "alarm 03:30,halt")
}

func TestShutdownNeedsAnAdoption(t *testing.T) {
	err := Adapter{}.Shutdown(context.Background(), adapter.Request{Address: "127.0.0.1", Options: map[string]any{}})
	if err == nil || !strings.Contains(err.Error(), "adopt the node") {
		t.Errorf("err = %v", err)
	}
}

func TestBeatReachesOnlyAgentsWithADeadMan(t *testing.T) {
	n := adopted(t)
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte(n.opts["token"].(string)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	with := map[string]any{"token": "file://" + file, "fingerprint": n.opts["fingerprint"], "port": n.opts["port"], "dead_man_min": 0.0002}
	without := map[string]any{"token": "file://" + file, "fingerprint": n.opts["fingerprint"], "port": 1}
	m := &model.Model{Nodes: map[string]model.Node{
		"tower": {Address: "127.0.0.1", PowerGroup: "ups", Shutdown: &model.Adapter{Adapter: Name, Options: with}},
		"quiet": {Address: "127.0.0.1", PowerGroup: "ups", Shutdown: &model.Adapter{Adapter: Name, Options: without}},
		"other": {Address: "127.0.0.1", Shutdown: &model.Adapter{Adapter: "sshsystemd"}},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go n.agent.Run(ctx, time.Millisecond)
	if failed := Beat(ctx, m, func(group string) bool { return group == "ups" }); len(failed) != 0 {
		t.Fatalf("failed = %v", failed)
	}
	n.wait(t, "halt")
}
