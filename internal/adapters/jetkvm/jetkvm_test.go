package jetkvm_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"circadian/internal/adapter"
	"circadian/internal/adapters/jetkvm"
	"circadian/internal/model"
)

func device(t *testing.T, password string, log *[]string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /auth/login-local", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Password string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		*log = append(*log, "login")
		if body.Password != password {
			http.Error(w, `{"error":"Invalid password"}`, http.StatusUnauthorized)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "authToken", Value: "tok", Path: "/"})
	})
	mux.HandleFunc("POST /device/send-wol/{mac}", func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("authToken"); password != "" && (err != nil || c.Value != "tok") {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		*log = append(*log, "wol "+r.PathValue("mac"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func request(url string, wake, dev map[string]any) adapter.Request {
	if dev == nil {
		dev = map[string]any{}
	}
	dev["url"] = url
	return adapter.Request{
		Node:    "gpu-box",
		Options: wake,
		Devices: map[string]model.Adapter{"kvm-gpu": {Adapter: "jetkvm", Options: dev}},
	}
}

func TestWake(t *testing.T) {
	cases := []struct {
		name     string
		password string
		dev      map[string]any
		want     []string
	}{
		{"with a password", "pw", map[string]any{"password": "pw"}, []string{"login", "wol 02:00:00:00:00:18"}},
		{"device without a password", "", nil, []string{"wol 02:00:00:00:00:18"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var log []string
			srv := device(t, tc.password, &log)
			req := request(srv.URL, map[string]any{"device": "kvm-gpu", "mac": "02:00:00:00:00:18"}, tc.dev)
			if err := (jetkvm.Adapter{}).Wake(context.Background(), req); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(log, tc.want) {
				t.Errorf("log = %q, want %q", log, tc.want)
			}
		})
	}
}

func TestWakeErrors(t *testing.T) {
	cases := []struct {
		name     string
		wake     map[string]any
		dev      map[string]any
		contains string
	}{
		{"wrong password", map[string]any{"device": "kvm-gpu", "mac": "02:00:00:00:00:18"}, map[string]any{"password": "nope"}, "Invalid password"},
		{"password missing", map[string]any{"device": "kvm-gpu", "mac": "02:00:00:00:00:18"}, nil, "401"},
		{"no mac", map[string]any{"device": "kvm-gpu"}, nil, "mac is required"},
		{"no device", map[string]any{"mac": "02:00:00:00:00:18"}, nil, "device is required"},
		{"unknown device", map[string]any{"device": "other", "mac": "02:00:00:00:00:18"}, nil, `"other" is not defined`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var log []string
			srv := device(t, "pw", &log)
			err := (jetkvm.Adapter{}).Wake(context.Background(), request(srv.URL, tc.wake, tc.dev))
			if err == nil || !strings.Contains(err.Error(), tc.contains) {
				t.Errorf("err = %v, want it to contain %q", err, tc.contains)
			}
		})
	}
}

func TestDeviceWithoutAnAddress(t *testing.T) {
	req := adapter.Request{
		Options: map[string]any{"device": "kvm-gpu", "mac": "02:00:00:00:00:18"},
		Devices: map[string]model.Adapter{"kvm-gpu": {Adapter: "jetkvm"}},
	}
	if err := (jetkvm.Adapter{}).Wake(context.Background(), req); err == nil || !strings.Contains(err.Error(), "no address") {
		t.Errorf("err = %v", err)
	}
}
