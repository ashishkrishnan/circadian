package truenas_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"circadian/internal/adapter"
	"circadian/internal/adapters/truenas"
	"circadian/internal/adapters/truenas/truenastest"
)

func TestShutdown(t *testing.T) {
	cases := []struct {
		name     string
		username string
		opts     map[string]any
		want     []string
	}{
		{"key only", "", map[string]any{"api_key": "key-123"},
			[]string{"auth.login_with_api_key", "system.shutdown circadian"}},
		{"key with its user", "ops", map[string]any{"api_key": "key-123", "username": "ops"},
			[]string{"auth.login_ex", "system.shutdown circadian"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := truenastest.Start(t)
			srv.Username = tc.username
			tc.opts["url"] = srv.URL
			req := adapter.Request{Node: "nas", Address: "192.0.2.80", Options: tc.opts}
			if err := (truenas.Adapter{}).Shutdown(context.Background(), req); err != nil {
				t.Fatal(err)
			}
			if got := srv.Calls(); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("calls = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestShutdownErrors(t *testing.T) {
	cases := []struct {
		name     string
		setup    func(s *truenastest.Server)
		opts     map[string]any
		contains string
	}{
		{"no key", nil, map[string]any{}, "api_key is required"},
		{"wrong key", nil, map[string]any{"api_key": "nope"}, "API key was rejected"},
		{"wrong user", func(s *truenastest.Server) { s.Username = "ops" },
			map[string]any{"api_key": "key-123", "username": "intruder"}, "AUTH_ERR"},
		{"shutdown refused", func(s *truenastest.Server) { s.ShutdownError = "not allowed" },
			map[string]any{"api_key": "key-123"}, "system.shutdown: Method call error: not allowed"},
		{"nothing listening", nil, map[string]any{"api_key": "key-123", "url": "ws://127.0.0.1:1/api/current"}, "connect to"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := truenastest.Start(t)
			if tc.setup != nil {
				tc.setup(srv)
			}
			if _, ok := tc.opts["url"]; !ok {
				tc.opts["url"] = srv.URL
			}
			err := (truenas.Adapter{}).Shutdown(context.Background(), adapter.Request{Address: "192.0.2.80", Options: tc.opts})
			if err == nil || !strings.Contains(err.Error(), tc.contains) {
				t.Errorf("err = %v, want it to contain %q", err, tc.contains)
			}
		})
	}
}

func TestPoolsOnline(t *testing.T) {
	cases := []struct {
		name  string
		pools map[string]string
		want  bool
	}{
		{"all online", map[string]string{"tank": "ONLINE", "fast": "ONLINE"}, true},
		{"one degraded", map[string]string{"tank": "ONLINE", "fast": "DEGRADED"}, false},
		{"no pools yet", map[string]string{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := truenastest.Start(t)
			srv.Pools = tc.pools
			got, err := truenas.PoolsOnline(context.Background(), truenas.Config{URL: srv.URL, APIKey: "key-123"}, "ONLINE")
			if err != nil || got != tc.want {
				t.Errorf("got %v, %v", got, err)
			}
		})
	}
}

func TestConfigFromOptions(t *testing.T) {
	got, err := truenas.ConfigFromOptions("192.0.2.80", map[string]any{"api_key": "k", "username": "ops", "insecure_tls": true})
	want := truenas.Config{URL: "wss://192.0.2.80/api/current", APIKey: "k", Username: "ops", InsecureTLS: true}
	if err != nil || got != want {
		t.Errorf("got %+v, %v", got, err)
	}
}
