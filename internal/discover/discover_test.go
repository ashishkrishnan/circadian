package discover

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"circadian/internal/agent"
	"circadian/internal/model"
	"circadian/internal/nut/nuttest"
)

func port(t *testing.T, addr string) int {
	t.Helper()
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	_, _ = fmt.Sscan(p, &n)
	return n
}

func sshBanner(t *testing.T) int {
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
			_, _ = conn.Write([]byte("SSH-2.0-OpenSSH_9.6\r\n"))
			_ = conn.Close()
		}
	}()
	return port(t, ln.Addr().String())
}

func webPage(t *testing.T, secure bool, page string) int {
	t.Helper()
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Server", "nginx")
		_, _ = w.Write([]byte(page))
	})
	srv := httptest.NewUnstartedServer(h)
	if secure {
		srv.StartTLS()
	} else {
		srv.Start()
	}
	t.Cleanup(srv.Close)
	return port(t, strings.TrimPrefix(strings.TrimPrefix(srv.URL, "https://"), "http://"))
}

func scan(t *testing.T, ports map[int]string, m *model.Model) Candidate {
	t.Helper()
	got, err := Scan(context.Background(), "127.0.0.1", m, Options{
		Ports: ports,
		MAC:   func(context.Context, string) string { return "02:00:00:00:00:07" },
		Name:  func(context.Context, string) string { return "Tower.example.org" },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("candidates = %+v", got)
	}
	return got[0]
}

func TestALinuxHostIsProposedAsANode(t *testing.T) {
	ssh := sshBanner(t)
	c := scan(t, map[int]string{ssh: SSH, 1: TCP}, nil)
	want := map[string]any{
		"address":  "127.0.0.1",
		"shutdown": map[string]any{"adapter": "sshsystemd", "port": ssh},
		"wake":     []any{map[string]any{"adapter": "autopoweron"}, map[string]any{"adapter": "wol", "mac": "02:00:00:00:00:07"}},
		"ready":    []any{map[string]any{"tcp": ssh}},
	}
	if c.Kind != "linux" || c.As != "node" || c.Key != "tower" || !reflect.DeepEqual(c.Suggest, want) {
		t.Errorf("candidate = %+v", c)
	}
	if !reflect.DeepEqual(c.Ports, []int{ssh}) || c.Evidence[0] != fmt.Sprintf("%d: SSH-2.0-OpenSSH_9.6", ssh) {
		t.Errorf("ports = %v evidence = %v", c.Ports, c.Evidence)
	}
}

func TestProductsAreRecognisedByTheirPages(t *testing.T) {
	cases := []struct {
		page, kind, as, adapter string
		secure                  bool
	}{
		{"<html><title>TrueNAS</title>", "truenas", "node", "truenas", true},
		{"<title>\n  JetKVM\n</title>", "jetkvm", "device", "jetkvm", false},
		{"<title>Tasmota - Main Menu</title>", "tasmota", "device", "tasmota", false},
		{"<title>pve - Proxmox Virtual Environment</title>", "proxmox", "node", "proxmox", true},
		{"<title>Synology DiskStation</title>", "synology", "node", "sshcommand", true},
		{"<title>Tower/Main - Unraid</title>", "unraid", "node", "sshcommand", false},
		{"<title>Home Assistant</title>", "home-assistant", "node", "sshcommand", false},
		{"<title>ESPHome</title>", "esphome", "", "", false},
		{"<title>Welcome</title>", "unknown", "", "", false},
	}
	for _, tc := range cases {
		protocol := HTTP
		if tc.secure {
			protocol = HTTPS
		}
		c := scan(t, map[int]string{webPage(t, tc.secure, tc.page): protocol}, nil)
		if c.Kind != tc.kind || c.As != tc.as {
			t.Errorf("%s: kind=%s as=%s evidence=%v", tc.page, c.Kind, c.As, c.Evidence)
		}
		adapter := ""
		switch tc.as {
		case "node":
			adapter, _ = c.Suggest["shutdown"].(map[string]any)["adapter"].(string)
		case "device":
			adapter, _ = c.Suggest["adapter"].(string)
		}
		if adapter != tc.adapter {
			t.Errorf("%s: suggest = %v", tc.page, c.Suggest)
		}
		if !strings.Contains(c.Evidence[0], "server nginx") {
			t.Errorf("evidence = %v", c.Evidence)
		}
	}
}

func jsonAt(t *testing.T, path, body string) int {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return port(t, strings.TrimPrefix(srv.URL, "http://"))
}

func TestDevicesAreRecognisedByTheirAPIs(t *testing.T) {
	c := scan(t, map[int]string{jsonAt(t, "/redfish/v1/", `{"RedfishVersion":"1.15.0"}`): HTTP}, nil)
	want := map[string]any{"adapter": "redfish", "address": "127.0.0.1", "username": "", "password": "env://REDFISH_PASSWORD", "insecure_tls": true}
	if c.Kind != "redfish" || c.As != "device" || c.Key != "tower-bmc" || !reflect.DeepEqual(c.Suggest, want) || c.Note == "" {
		t.Errorf("candidate = %+v", c)
	}
	c = scan(t, map[int]string{jsonAt(t, "/shelly", `{"gen":2,"app":"PlugS"}`): HTTP}, nil)
	want = map[string]any{"adapter": "shelly", "address": "127.0.0.1"}
	if c.Kind != "shelly" || c.As != "device" || !reflect.DeepEqual(c.Suggest, want) {
		t.Errorf("candidate = %+v", c)
	}
}

func TestAProxmoxNodeIsProposedWithItsAPI(t *testing.T) {
	web := webPage(t, true, "<title>pve - Proxmox Virtual Environment</title>")
	c := scan(t, map[int]string{web: HTTPS}, nil)
	shutdown := map[string]any{"adapter": "proxmox", "api_token": "env://PROXMOX_API_TOKEN", "insecure_tls": true, "url": fmt.Sprintf("https://127.0.0.1:%d", web)}
	if !reflect.DeepEqual(c.Suggest["shutdown"], shutdown) || !reflect.DeepEqual(c.Suggest["ready"], []any{map[string]any{"tcp": web}}) || c.Note == "" {
		t.Errorf("candidate = %+v", c)
	}
}

func TestAHostReachedOverSSHUsesItsSSHPort(t *testing.T) {
	ssh := sshBanner(t)
	c := scan(t, map[int]string{ssh: SSH, webPage(t, false, "<title>Tower/Main - Unraid</title>"): HTTP}, nil)
	shutdown := map[string]any{"adapter": "sshcommand", "command": "powerdown", "port": ssh}
	if !reflect.DeepEqual(c.Suggest["shutdown"], shutdown) || !reflect.DeepEqual(c.Suggest["ready"], []any{map[string]any{"tcp": ssh}}) || c.Note != "" {
		t.Errorf("candidate = %+v", c)
	}
}

func TestANodeRunningTheAgentCanBeAdopted(t *testing.T) {
	a := &agent.Agent{Dir: t.TempDir(), Name: "tower"}
	if _, err := a.Open(); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(a.Handler())
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{a.Certificate()}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	p := port(t, strings.TrimPrefix(srv.URL, "https://"))
	c := scan(t, map[int]string{p: Agent, sshBanner(t): SSH}, nil)
	if c.Kind != "circadian-agent" || !c.Adopt || c.AgentPort != p || c.As != "" || c.Evidence[0] != fmt.Sprintf("%d: circadian agent on tower", p) {
		t.Errorf("candidate = %+v", c)
	}
}

func TestANUTServerIsProposedAsAPowerGroup(t *testing.T) {
	srv := nuttest.Start(t)
	srv.Set("servers", "ups.status", "OL")
	p := port(t, srv.Addr)
	c := scan(t, map[int]string{p: NUT}, nil)
	want := map[string]any{"sense": map[string]any{"adapter": "nut", "ups": fmt.Sprintf("servers@127.0.0.1:%d", p)}}
	if c.Kind != "nut" || c.As != "power_group" || c.Key != "ups-servers" || !reflect.DeepEqual(c.Suggest, want) {
		t.Errorf("candidate = %+v", c)
	}
}

func TestKnownAddressesAreMarked(t *testing.T) {
	ssh := sshBanner(t)
	m := &model.Model{
		Nodes:   map[string]model.Node{"tower": {Address: "127.0.0.1"}},
		Devices: map[string]model.Adapter{"kvm": {Adapter: "jetkvm", Options: map[string]any{"address": "192.0.2.22"}}},
	}
	if c := scan(t, map[int]string{ssh: SSH}, m); c.Known != "node tower" {
		t.Errorf("known = %q", c.Known)
	}
}

func TestNothingAnswering(t *testing.T) {
	got, err := Scan(context.Background(), "127.0.0.1/32", nil, Options{Ports: map[int]string{1: TCP}})
	if err != nil || len(got) != 0 {
		t.Errorf("candidates = %+v, %v", got, err)
	}
}

func TestNetworksThatAreRefused(t *testing.T) {
	for _, network := range []string{"", "lab", "192.0.2.0/21", "2001:db8::/120"} {
		if _, err := Scan(context.Background(), network, nil, Options{}); err == nil {
			t.Errorf("%q was scanned", network)
		}
	}
}
