//go:build !lite

package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"circadian/internal/adapter"
)

func TestServe(t *testing.T) {
	b, _ := senseBench(t, adapter.Up)
	addr := make(chan net.Addr, 1)
	oldListening := listening
	t.Cleanup(func() { listening = oldListening })
	listening = func(a net.Addr) { addr <- a }

	out := &syncBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"serve", "-f", b.file, "-listen", "127.0.0.1:0", "-metrics-public"}, out, out)
	}()
	base := "http://" + (<-addr).String()

	get := func(path string) (int, string) {
		resp, err := http.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	if code, body := get("/"); code != 200 || !strings.Contains(body, "<title>circadian</title>") {
		t.Errorf("/ = %d %q", code, body)
	}
	code, body := get("/api/session")
	var sess map[string]any
	_ = json.Unmarshal([]byte(body), &sess)
	if code != 200 || sess["setup_needed"] != true {
		t.Errorf("/api/session = %d %s", code, body)
	}
	if code, _ := get("/api/state"); code != http.StatusUnauthorized {
		t.Errorf("/api/state = %d", code)
	}
	waitFor(t, out, "the UPS on /metrics", func() bool {
		_, body := get("/metrics")
		return strings.Contains(body, `circadian_power_group_state{group="ups-servers",state="online"} 1`)
	})

	cancel()
	if code := <-done; code != 0 {
		t.Errorf("exit code = %d\n%s", code, out)
	}
	for _, want := range []string{"serving on 127.0.0.1:", "No account exists yet"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestServeRefusesUnsafeOptions(t *testing.T) {
	b, _ := senseBench(t, adapter.Up)
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"-trusted-header", "Remote-User"}, "needs -trusted-proxies"},
		{[]string{"-trusted-header", "Remote-User", "-trusted-proxies", "everywhere"}, "is not a network"},
		{[]string{"-trusted-header", "Remote-User", "-trusted-proxies", "192.0.2.0/28", "-trusted-role", "root"}, "unknown role"},
		{[]string{"-oidc-issuer", "https://sso.example.org"}, "needs -oidc-client-id"},
		{[]string{"-oidc-issuer", "https://sso.example.org", "-oidc-client-id", "x", "-oidc-client-secret", "env://CIRCADIAN_TEST_UNSET"}, "CIRCADIAN_TEST_UNSET"},
		{[]string{"-tls-cert", "cert.pem"}, "go together"},
		{[]string{"-listen", "nowhere:99999"}, "invalid port"},
		{[]string{"extra"}, "unexpected argument"},
	}
	for _, tc := range cases {
		code, _, errOut := b.run(append([]string{"serve"}, tc.args...)...)
		if code != 2 || !strings.Contains(errOut, tc.want) {
			t.Errorf("%v: code = %d stderr = %q", tc.args, code, errOut)
		}
	}
}
