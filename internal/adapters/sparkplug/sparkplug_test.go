package sparkplug_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"circadian/internal/adapter"
	"circadian/internal/adapters/sparkplug"
	"circadian/internal/model"
)

func unit(t *testing.T, status int, log *[]string) adapter.Request {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*log = append(*log, r.Method+" "+r.URL.RequestURI())
		w.WriteHeader(status)
		_, _ = w.Write([]byte("detail"))
	}))
	t.Cleanup(srv.Close)
	return adapter.Request{
		Node:    "gpu-box",
		Options: map[string]any{"device": "spark-gpu"},
		Devices: map[string]model.Adapter{"spark-gpu": {Adapter: "sparkplug", Options: map[string]any{"url": srv.URL + "/"}}},
	}
}

func TestWake(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		opts     map[string]any
		want     string
		contains string
	}{
		{"default os", 200, nil, "GET /wake", ""},
		{"dual boot", 200, map[string]any{"os": "ubuntu", "strategy": "hold", "force": true}, "GET /wake?force=true&os=ubuntu&strategy=hold", ""},
		{"already on", 409, nil, "GET /wake", ""},
		{"cooling down", 429, nil, "GET /wake", "busy or cooling down: detail"},
		{"too hot", 503, nil, "GET /wake", "answered 503: detail"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var log []string
			req := unit(t, tc.status, &log)
			for k, v := range tc.opts {
				req.Options[k] = v
			}
			err := (sparkplug.Adapter{}).Wake(context.Background(), req)
			if tc.contains == "" && err != nil {
				t.Errorf("err = %v", err)
			}
			if tc.contains != "" && (err == nil || !strings.Contains(err.Error(), tc.contains)) {
				t.Errorf("err = %v, want it to contain %q", err, tc.contains)
			}
			if !reflect.DeepEqual(log, []string{tc.want}) {
				t.Errorf("requests = %q, want %q", log, tc.want)
			}
		})
	}
}

func TestShutdown(t *testing.T) {
	var log []string
	req := unit(t, 200, &log)
	req.Options["hard"] = true
	req.Options["os"] = "ignored"
	if err := (sparkplug.Adapter{}).Shutdown(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(log, []string{"GET /shutdown?hard=true"}) {
		t.Errorf("requests = %q", log)
	}

	req = unit(t, 409, &log)
	if err := (sparkplug.Adapter{}).Shutdown(context.Background(), req); err == nil {
		t.Error("a refused shutdown was reported as success")
	}
}

func TestMissingDevice(t *testing.T) {
	err := (sparkplug.Adapter{}).Wake(context.Background(), adapter.Request{Options: map[string]any{}})
	if err == nil || !strings.Contains(err.Error(), "device is required") {
		t.Errorf("err = %v", err)
	}
}
