package probe_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"circadian/internal/adapter"
	"circadian/internal/adapters/truenas/truenastest"
	"circadian/internal/model"
	"circadian/internal/probe"
	"circadian/internal/sshx"
	"circadian/internal/sshx/sshtest"
)

func openPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func closedPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func webServer(t *testing.T, status int) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestNetworkChecks(t *testing.T) {
	open, closed := openPort(t), closedPort(t)
	healthy, failing := webServer(t, 204), webServer(t, 503)
	cases := []struct {
		name  string
		ready []map[string]any
		want  adapter.State
	}{
		{"every check passes", []map[string]any{{"tcp": open}, {"http": healthy}}, adapter.Up},
		{"nothing answers", []map[string]any{{"tcp": closed}, {"http": "http://127.0.0.1:" + strconv.Itoa(closed) + "/"}}, adapter.Down},
		{"port open, service unhealthy", []map[string]any{{"tcp": open}, {"http": failing}}, adapter.Unknown},
		{"one port of two", []map[string]any{{"tcp": open}, {"tcp": closed}}, adapter.Unknown},
		{"redirect counts as an answer", []map[string]any{{"http": webServer(t, 302)}}, adapter.Up},
	}
	p := probe.Prober{Timeout: time.Second}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := p.Probe(context.Background(), "node", model.Node{Address: "127.0.0.1", Ready: tc.ready})
			if err != nil || got != tc.want {
				t.Errorf("got %s, %v; want %s", got, err, tc.want)
			}
		})
	}
}

func TestContainerHealth(t *testing.T) {
	cases := []struct {
		name   string
		reply  sshtest.Reply
		check  string
		want   adapter.State
		reason string
	}{
		{"healthy", sshtest.Reply{Stdout: "healthy\n"}, "web", adapter.Up, ""},
		{"running without a health check", sshtest.Reply{Stdout: "running\n"}, "web", adapter.Up, ""},
		{"still starting", sshtest.Reply{Stdout: "starting\n"}, "web", adapter.Unknown, "container is starting"},
		{"no such container", sshtest.Reply{Exit: 1, Stderr: "No such object: web"}, "web", adapter.Unknown, "No such object"},
		{"name with shell syntax", sshtest.Reply{Stdout: "healthy\n"}, "web; reboot", adapter.Unknown, "not a container name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := sshtest.Start(t, func(string) sshtest.Reply { return tc.reply })
			node := model.Node{
				Address: "127.0.0.1",
				Ready:   []map[string]any{{"tcp": srv.Target.Port}, {"container_health": tc.check}},
				Shutdown: &model.Adapter{Adapter: "sshdocker", Options: map[string]any{
					"port": srv.Target.Port, "key": srv.Target.Key, "known_hosts": srv.Target.KnownHosts,
				}},
			}
			state, results := probe.Prober{SSH: sshx.Client{}, Timeout: time.Second}.Check(context.Background(), node)
			if state != tc.want {
				t.Errorf("state = %s, want %s (%+v)", state, tc.want, results)
			}
			if last := results[len(results)-1]; !strings.Contains(last.Error, tc.reason) {
				t.Errorf("reason = %q, want it to contain %q", last.Error, tc.reason)
			}
		})
	}
}

func TestTrueNASPools(t *testing.T) {
	t.Setenv("CIRCADIAN_TEST_NAS_KEY", "key-123")
	cases := []struct {
		name  string
		pools map[string]string
		key   string
		want  adapter.State
	}{
		{"pools online", map[string]string{"tank": "ONLINE"}, "env://CIRCADIAN_TEST_NAS_KEY", adapter.Up},
		{"pool degraded", map[string]string{"tank": "DEGRADED"}, "env://CIRCADIAN_TEST_NAS_KEY", adapter.Unknown},
		{"key rejected", map[string]string{"tank": "ONLINE"}, "wrong", adapter.Unknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			nas := truenastest.Start(t)
			nas.Pools = tc.pools
			node := model.Node{
				Address:  "127.0.0.1",
				Ready:    []map[string]any{{"tcp": openPort(t)}, {"truenas_pools": "ONLINE"}},
				Shutdown: &model.Adapter{Adapter: "truenas", Options: map[string]any{"api_key": tc.key, "url": nas.URL}},
			}
			if got, _ := (probe.Prober{Timeout: time.Second}).Probe(context.Background(), "nas", node); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestDeepChecksAreSkippedWhileTheNetworkIsDown(t *testing.T) {
	node := model.Node{
		Address: "127.0.0.1",
		Ready:   []map[string]any{{"tcp": closedPort(t)}, {"truenas_pools": "ONLINE"}},
	}
	state, results := probe.Prober{Timeout: time.Second}.Check(context.Background(), node)
	if state != adapter.Down || len(results) != 1 {
		t.Errorf("state = %s, results = %+v", state, results)
	}
}

func TestNodeWithNoNetworkCheckIsTestedOnPort22(t *testing.T) {
	_, results := probe.Prober{Timeout: 200 * time.Millisecond}.Check(context.Background(), model.Node{Address: "127.0.0.1"})
	if len(results) != 1 || results[0].Check != "tcp 22" {
		t.Errorf("results = %+v", results)
	}
}
