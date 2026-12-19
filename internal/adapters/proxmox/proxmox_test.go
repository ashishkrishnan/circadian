package proxmox

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"circadian/internal/adapter"
)

func TestShutdown(t *testing.T) {
	var calls []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "PVEAPIToken=circadian@pve!power=s3cret" {
			http.Error(w, "authentication failure", http.StatusUnauthorized)
			return
		}
		_ = r.ParseForm()
		calls = append(calls, r.Method+" "+r.URL.Path+" "+r.Form.Get("command"))
		_, _ = w.Write([]byte(`{"data":null}`))
	}))
	defer srv.Close()
	req := func(extra map[string]any) adapter.Request {
		opts := map[string]any{"url": srv.URL, "api_token": "circadian@pve!power=s3cret", "insecure_tls": true}
		for k, v := range extra {
			opts[k] = v
		}
		return adapter.Request{Node: "pve1", Address: "192.0.2.30", Options: opts}
	}
	ctx := context.Background()

	if err := (Adapter{}).Shutdown(ctx, req(nil)); err != nil {
		t.Fatal(err)
	}
	if err := (Adapter{}).Shutdown(ctx, req(map[string]any{"node": "hv-a"})); err != nil {
		t.Fatal(err)
	}
	want := []string{"POST /api2/json/nodes/pve1/status shutdown", "POST /api2/json/nodes/hv-a/status shutdown"}
	if !reflect.DeepEqual(calls, want) {
		t.Errorf("calls = %q", calls)
	}

	cases := []struct {
		extra map[string]any
		want  string
	}{
		{map[string]any{"api_token": "circadian@pve!power=wrong"}, "authentication failure"},
		{map[string]any{"api_token": "just-a-password"}, "api_token is required"},
		{map[string]any{"node": "../access"}, "not a Proxmox node name"},
		{map[string]any{"insecure_tls": false}, "certificate"},
	}
	for _, tc := range cases {
		if err := (Adapter{}).Shutdown(ctx, req(tc.extra)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: %v", tc.extra, err)
		}
	}
	if len(calls) != 2 {
		t.Errorf("calls = %q", calls)
	}
}
