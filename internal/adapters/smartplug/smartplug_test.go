package smartplug

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"circadian/internal/adapter"
	"circadian/internal/model"
)

type fakePlug struct {
	mu    sync.Mutex
	on    bool
	watts float64
	stuck bool
	calls []string
	url   string
}

func newPlug(t *testing.T, on bool, watts float64) *fakePlug {
	t.Helper()
	p := &fakePlug{on: on, watts: watts}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		state := func() string {
			if p.on {
				return "ON"
			}
			return "OFF"
		}
		q := r.URL.Query()
		switch r.URL.Path {
		case "/cm":
			if q.Get("user") != "admin" || q.Get("password") != "pw" {
				http.Error(w, "no", http.StatusUnauthorized)
				return
			}
			cmd := q.Get("cmnd")
			p.calls = append(p.calls, cmd)
			switch cmd {
			case "Power On":
				p.on = p.on || !p.stuck
			case "Power Off":
				p.on = p.on && p.stuck
			case "Status 8":
				_, _ = fmt.Fprintf(w, `{"StatusSNS":{"ENERGY":{"Power":%g}}}`, p.watts)
				return
			}
			_, _ = fmt.Fprintf(w, `{"POWER":%q}`, state())
		case "/rpc/Switch.GetStatus":
			p.calls = append(p.calls, "status "+q.Get("id"))
			_, _ = fmt.Fprintf(w, `{"output":%v,"apower":%g}`, p.on, p.watts)
		case "/rpc/Switch.Set":
			p.calls = append(p.calls, "set "+q.Get("id")+" "+q.Get("on"))
			p.on = q.Get("on") == "true"
			_, _ = w.Write([]byte(`{"was_on":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	p.url = srv.URL
	return p
}

func (p *fakePlug) request(kind string, dev, wake map[string]any) adapter.Request {
	options := map[string]any{"url": p.url, "username": "admin", "password": "pw"}
	for k, v := range dev {
		options[k] = v
	}
	opts := map[string]any{"device": "plug"}
	for k, v := range wake {
		opts[k] = v
	}
	return adapter.Request{Node: "box", Options: opts, Devices: map[string]model.Adapter{"plug": {Adapter: kind, Options: options}}}
}

func wake(req adapter.Request) ([]time.Duration, error) {
	var slept []time.Duration
	a := Adapter{Sleep: func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		return nil
	}}
	err := a.Wake(context.Background(), req)
	return slept, err
}

func TestTasmotaIsCycled(t *testing.T) {
	p := newPlug(t, true, 0)
	slept, err := wake(p.request("tasmota", nil, map[string]any{"off_sec": 4}))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Power", "Power Off", "Power On"}; !reflect.DeepEqual(p.calls, want) {
		t.Errorf("calls = %q", p.calls)
	}
	if !reflect.DeepEqual(slept, []time.Duration{4 * time.Second}) || !p.on {
		t.Errorf("slept = %v on = %v", slept, p.on)
	}
}

func TestAPlugThatIsOffIsOnlySwitchedOn(t *testing.T) {
	p := newPlug(t, false, 0)
	slept, err := wake(p.request("tasmota", nil, nil))
	if err != nil || len(slept) != 0 || !p.on || !reflect.DeepEqual(p.calls, []string{"Power", "Power On"}) {
		t.Errorf("err = %v slept = %v calls = %q", err, slept, p.calls)
	}
}

func TestARunningNodeIsNotCutOff(t *testing.T) {
	p := newPlug(t, true, 85)
	_, err := wake(p.request("tasmota", map[string]any{"metering": true}, nil))
	if err == nil || !strings.Contains(err.Error(), "draws 85 W") {
		t.Fatalf("err = %v", err)
	}
	if !p.on || !reflect.DeepEqual(p.calls, []string{"Power", "Status 8"}) {
		t.Errorf("on = %v calls = %q", p.on, p.calls)
	}

	p = newPlug(t, true, 4)
	if _, err := wake(p.request("tasmota", map[string]any{"metering": true}, nil)); err != nil {
		t.Errorf("an idle node: %v", err)
	}
	p = newPlug(t, true, 85)
	if _, err := wake(p.request("tasmota", map[string]any{"metering": true}, map[string]any{"idle_watts": 100})); err != nil {
		t.Errorf("with a higher threshold: %v", err)
	}
}

func TestShelly(t *testing.T) {
	p := newPlug(t, true, 3)
	slept, err := wake(p.request("shelly", map[string]any{"switch": 1, "metering": true}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"status 1", "set 1 false", "set 1 true"}; !reflect.DeepEqual(p.calls, want) {
		t.Errorf("calls = %q", p.calls)
	}
	if !reflect.DeepEqual(slept, []time.Duration{10 * time.Second}) {
		t.Errorf("slept = %v", slept)
	}
}

func TestFailures(t *testing.T) {
	p := newPlug(t, true, 0)
	p.stuck = true
	if _, err := wake(p.request("tasmota", nil, nil)); err == nil || !strings.Contains(err.Error(), "stayed ON") {
		t.Errorf("a stuck plug: %v", err)
	}
	p = newPlug(t, true, 0)
	if _, err := wake(p.request("tasmota", map[string]any{"password": "wrong"}, nil)); err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("a wrong password: %v", err)
	}
	if _, err := wake(p.request("jetkvm", nil, nil)); err == nil || !strings.Contains(err.Error(), "tasmota or shelly") {
		t.Errorf("a device that is not a plug: %v", err)
	}
	if _, err := wake(p.request("tasmota", nil, map[string]any{"off_sec": "soon"})); err == nil {
		t.Error("a bad off_sec was accepted")
	}
	if _, err := wake(adapter.Request{Options: map[string]any{}}); err == nil {
		t.Error("a wake with no device was accepted")
	}
}

func TestWatts(t *testing.T) {
	p := newPlug(t, true, 142.5)
	req := p.request("tasmota", map[string]any{"metering": true}, nil)
	if got, err := Watts(context.Background(), "plug", req.Devices["plug"]); err != nil || got != 142.5 {
		t.Errorf("watts = %v, %v", got, err)
	}
}
