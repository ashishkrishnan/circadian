package sense

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	mqttserver "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"
)

const monitorState = `{
  "battery": {"voltage_bus": 12.15, "current_amps": -25.4, "estimated_soc_pct": 76},
  "status": {"power_state": "on_battery", "alert_level": "warning", "mains": true}
}`

func TestRules(t *testing.T) {
	var msg any
	if err := json.Unmarshal([]byte(monitorState), &msg); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		rule    string
		want    bool
		wantErr string
	}{
		{"status.alert_level==warning", true, ""},
		{"status.alert_level == critical", false, ""},
		{"status.alert_level!=critical", true, ""},
		{"battery.estimated_soc_pct==76", true, ""},
		{"battery.estimated_soc_pct==76.0", true, ""},
		{"status.mains==true", true, ""},
		{"battery.current_amps<-0.5", true, ""},
		{"battery.current_amps>=0", false, ""},
		{"battery.voltage_bus<=12.15", true, ""},
		{"battery.voltage_bus>12.15", false, ""},
		{"battery.temperature>40", false, "battery.temperature is not in the message"},
		{"status.alert_level.deep==x", false, "is not in the message"},
		{"status.alert_level>3", false, "is not a number"},
	}
	for _, tc := range cases {
		rule, err := ParseRule(tc.rule)
		if err != nil {
			t.Errorf("%s: %v", tc.rule, err)
			continue
		}
		got, err := rule.Eval(msg)
		if got != tc.want || (err == nil) != (tc.wantErr == "") || (err != nil && !strings.Contains(err.Error(), tc.wantErr)) {
			t.Errorf("%s = %v, %v", tc.rule, got, err)
		}
	}
	for _, bad := range []string{"", "status.alert_level", "==critical", "status.alert_level==", "battery.voltage_bus<low"} {
		if _, err := ParseRule(bad); err == nil {
			t.Errorf("rule %q accepted", bad)
		}
	}
}

func TestMQTTInterpret(t *testing.T) {
	rule := func(text string) *Rule {
		r, err := ParseRule(text)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	discharging := rule("battery.current_amps<-0.5")
	online := rule("status.power_state==charging")
	critical := rule("status.alert_level==critical")
	state := func(amps float64, power, alert string) string {
		b, _ := json.Marshal(map[string]any{
			"battery": map[string]any{"current_amps": amps},
			"status":  map[string]any{"power_state": power, "alert_level": alert},
		})
		return string(b)
	}
	cases := []struct {
		name    string
		sensor  MQTT
		topic   string
		payload string
		mains   Mains
		low     bool
		finding string
	}{
		{"discharging", MQTT{OnBattery: discharging, Critical: critical}, "t", state(-12, "on_battery", "none"), OnBattery, false, ""},
		{"not discharging means online", MQTT{OnBattery: discharging, Critical: critical}, "t", state(0, "on_battery", "none"), Online, false, ""},
		{"critical", MQTT{OnBattery: discharging, Critical: critical}, "t", state(-12, "critical", "critical"), OnBattery, true, ""},
		{"only an online rule", MQTT{Online: online}, "t", state(1, "charging", "none"), Online, false, ""},
		{"only an online rule, false", MQTT{Online: online}, "t", state(-3, "on_battery", "none"), OnBattery, false, ""},
		{"both rules false", MQTT{OnBattery: discharging, Online: online}, "t", state(0, "idle", "none"), Unknown, false, "neither on battery nor online"},
		{"no mains rule", MQTT{Critical: critical}, "t", state(-12, "critical", "critical"), Unknown, true, ""},
		{"field missing", MQTT{OnBattery: discharging}, "t", `{"status":{}}`, Unknown, false, "on_battery: battery.current_amps is not in the message"},
		{"not JSON", MQTT{OnBattery: discharging}, "t", "hello", Unknown, false, "not JSON"},
		{"last will", MQTT{OnBattery: discharging, AvailabilityTopic: "t/availability", OfflinePayload: "offline"}, "t/availability", "offline", Unknown, false, "reports itself offline"},
		{"back online", MQTT{OnBattery: discharging, AvailabilityTopic: "t/availability", OfflinePayload: "offline"}, "t/availability", "online", Unknown, false, "waiting for its next state"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.sensor.Topic = "t"
			got := tc.sensor.interpret(tc.topic, []byte(tc.payload))
			findings := strings.Join(got.Findings, "; ")
			if got.Mains != tc.mains || got.Low != tc.low || !strings.Contains(findings, tc.finding) || (tc.finding == "" && findings != "") {
				t.Errorf("mains=%s low=%v findings=%q", got.Mains, got.Low, findings)
			}
		})
	}
}

func TestMQTTWatch(t *testing.T) {
	broker := mqttserver.New(&mqttserver.Options{InlineClient: true})
	_ = broker.AddHook(new(auth.AllowHook), nil)
	tcp := listeners.NewTCP(listeners.Config{ID: "t", Address: "127.0.0.1:0"})
	if err := broker.AddListener(tcp); err != nil {
		t.Fatal(err)
	}
	go func() { _ = broker.Serve() }()
	t.Cleanup(func() { _ = broker.Close() })

	sensor, err := MQTTFromOptions(map[string]any{
		"broker":             "mqtt://" + tcp.Address(),
		"topic":              "battery/state",
		"on_battery":         "battery.current_amps<-0.5",
		"critical":           "status.alert_level==critical",
		"availability_topic": "battery/availability",
	})
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var last Reading
	count := 0
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = sensor.Watch(ctx, func(r Reading) {
			mu.Lock()
			last, count = r, count+1
			mu.Unlock()
		})
		close(done)
	}()
	expect := func(what, topic, payload string, ok func(Reading) bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			_ = broker.Publish(topic, []byte(payload), false, 0)
			time.Sleep(20 * time.Millisecond)
			mu.Lock()
			r, n := last, count
			mu.Unlock()
			if n > 0 && ok(r) {
				return
			}
		}
		t.Fatalf("never saw %s", what)
	}
	expect("on battery", "battery/state", `{"battery":{"current_amps":-12},"status":{"alert_level":"none"}}`,
		func(r Reading) bool { return r.Mains == OnBattery && !r.Low })
	expect("critical", "battery/state", `{"battery":{"current_amps":-12},"status":{"alert_level":"critical"}}`,
		func(r Reading) bool { return r.Mains == OnBattery && r.Low })
	expect("offline", "battery/availability", "offline",
		func(r Reading) bool { return r.Mains == Unknown && len(r.Findings) == 1 })

	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Watch did not return")
	}
}

func TestMQTTFromOptionsErrors(t *testing.T) {
	for _, bad := range []map[string]any{
		{},
		{"broker": "mqtt://192.0.2.4:1883"},
		{"broker": "not a url", "topic": "t"},
		{"broker": "mqtt://192.0.2.4:1883", "topic": "t", "critical": "nonsense"},
		{"broker": "mqtt://192.0.2.4:1883", "topic": "t", "on_battery": true},
	} {
		if _, err := MQTTFromOptions(bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}
