package redfish

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"circadian/internal/adapter"
	"circadian/internal/model"
)

type fakeBMC struct {
	url     string
	power   string
	systems []string
	resets  []string
}

func newBMC(t *testing.T, power string, systems ...string) *fakeBMC {
	t.Helper()
	b := &fakeBMC{power: power, systems: systems}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, _ := r.BasicAuth()
		if user != "root" || pass != "pw" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"bad credentials"}}`))
			return
		}
		switch {
		case r.URL.Path == "/redfish/v1/Systems":
			var members []map[string]string
			for _, s := range b.systems {
				members = append(members, map[string]string{"@odata.id": s})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"Members": members})
		case r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]string{"PowerState": b.power})
		case strings.HasSuffix(r.URL.Path, "/Actions/ComputerSystem.Reset"):
			body, _ := io.ReadAll(r.Body)
			var in map[string]string
			_ = json.Unmarshal(body, &in)
			b.resets = append(b.resets, strings.TrimSuffix(r.URL.Path, "/Actions/ComputerSystem.Reset")+" "+in["ResetType"])
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	b.url = srv.URL
	return b
}

func (b *fakeBMC) request(extra map[string]any) adapter.Request {
	options := map[string]any{"url": b.url, "username": "root", "password": "pw", "insecure_tls": true}
	for k, v := range extra {
		options[k] = v
	}
	return adapter.Request{Node: "server", Options: map[string]any{"device": "bmc"}, Devices: map[string]model.Adapter{"bmc": {Adapter: "redfish", Options: options}}}
}

func TestWakeAndShutdown(t *testing.T) {
	ctx := context.Background()
	b := newBMC(t, "Off", "/redfish/v1/Systems/System.Embedded.1")
	if err := (Adapter{}).Wake(ctx, b.request(nil)); err != nil {
		t.Fatal(err)
	}
	if err := (Adapter{}).Shutdown(ctx, b.request(nil)); err != nil {
		t.Fatal(err)
	}
	b.power = "On"
	if err := (Adapter{}).Wake(ctx, b.request(nil)); err != nil {
		t.Fatal(err)
	}
	if err := (Adapter{}).Shutdown(ctx, b.request(nil)); err != nil {
		t.Fatal(err)
	}
	want := []string{"/redfish/v1/Systems/System.Embedded.1 On", "/redfish/v1/Systems/System.Embedded.1 GracefulShutdown"}
	if !reflect.DeepEqual(b.resets, want) {
		t.Errorf("resets = %q, want %q", b.resets, want)
	}
}

func TestSystemChoice(t *testing.T) {
	ctx := context.Background()
	b := newBMC(t, "Off", "/redfish/v1/Systems/1", "/redfish/v1/Systems/2")
	if err := (Adapter{}).Wake(ctx, b.request(nil)); err == nil || !strings.Contains(err.Error(), "2 systems") {
		t.Errorf("two systems: %v", err)
	}
	if err := (Adapter{}).Wake(ctx, b.request(map[string]any{"system": "/redfish/v1/Systems/2"})); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(b.resets, []string{"/redfish/v1/Systems/2 On"}) {
		t.Errorf("resets = %q", b.resets)
	}
	if err := (Adapter{}).Wake(ctx, newBMC(t, "Off").request(nil)); err == nil || !strings.Contains(err.Error(), "no system") {
		t.Errorf("no systems: %v", err)
	}
}

func TestFailures(t *testing.T) {
	ctx := context.Background()
	b := newBMC(t, "Off", "/redfish/v1/Systems/1")
	if err := (Adapter{}).Wake(ctx, b.request(map[string]any{"password": "wrong"})); err == nil || !strings.Contains(err.Error(), "bad credentials") {
		t.Errorf("wrong password: %v", err)
	}
	if err := (Adapter{}).Wake(ctx, b.request(map[string]any{"insecure_tls": false})); err == nil {
		t.Error("a self-signed certificate was accepted")
	}
	if err := (Adapter{}).Wake(ctx, b.request(map[string]any{"username": ""})); err == nil || !strings.Contains(err.Error(), "username and password") {
		t.Errorf("no user: %v", err)
	}
	req := b.request(nil)
	req.Devices["bmc"] = model.Adapter{Adapter: "jetkvm", Options: req.Devices["bmc"].Options}
	if err := (Adapter{}).Wake(ctx, req); err == nil || !strings.Contains(err.Error(), "not a redfish controller") {
		t.Errorf("wrong device kind: %v", err)
	}
	if len(b.resets) != 0 {
		t.Errorf("resets = %q", b.resets)
	}
}
