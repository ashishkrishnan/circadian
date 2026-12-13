package sense

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/eclipse/paho.golang/autopaho"
	"github.com/eclipse/paho.golang/paho"
)

// MQTT senses a power group from JSON messages on an MQTT topic, such as
// those of a battery monitor on a UPS that has no data port.
//
// Options in the model:
//
//	broker              required; mqtt://host:1883 or tls://host:8883
//	topic               required; the topic carrying the JSON state
//	username, password  broker credentials; use a reference for the password
//	on_battery          rule that is true while the group runs on battery
//	online              rule that is true while mains is present
//	critical            rule that is true when the battery is nearly empty
//	availability_topic  topic carrying the monitor's last will
//	offline_payload     payload on that topic that means offline ("offline")
//
// A rule compares one field of the message with a value: a dotted path, an
// operator (==, !=, <, <=, >, >=) and the value, as in
// status.alert_level==critical or battery.current_amps<-0.5. Give
// on_battery, online, or both; with neither, mains is reported as unknown.
type MQTT struct {
	Broker            *url.URL
	Topic             string
	Username          string
	Password          string
	OnBattery         *Rule
	Online            *Rule
	Critical          *Rule
	AvailabilityTopic string
	OfflinePayload    string
	Now               func() time.Time
}

// MQTTFromOptions reads an MQTT sensor from the options of a power group's
// sense entry.
func MQTTFromOptions(opts map[string]any) (*MQTT, error) {
	m := &MQTT{OfflinePayload: "offline"}
	broker, _ := opts["broker"].(string)
	if broker == "" {
		return nil, errors.New("broker is required")
	}
	u, err := url.Parse(broker)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("broker %q is not a URL such as mqtt://host:1883", broker)
	}
	m.Broker = u
	if m.Topic, _ = opts["topic"].(string); m.Topic == "" {
		return nil, errors.New("topic is required")
	}
	m.Username, _ = opts["username"].(string)
	m.Password, _ = opts["password"].(string)
	m.AvailabilityTopic, _ = opts["availability_topic"].(string)
	if v, ok := opts["offline_payload"].(string); ok && v != "" {
		m.OfflinePayload = v
	}
	for key, dst := range map[string]**Rule{"on_battery": &m.OnBattery, "online": &m.Online, "critical": &m.Critical} {
		text, ok := opts[key].(string)
		if !ok {
			if _, present := opts[key]; present {
				return nil, fmt.Errorf("%s must be a rule such as status.alert_level==critical", key)
			}
			continue
		}
		rule, err := ParseRule(text)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		*dst = rule
	}
	return m, nil
}

// Watch implements Sensor. It reconnects by itself.
func (m *MQTT) Watch(ctx context.Context, report func(Reading)) error {
	topics := []paho.SubscribeOptions{{Topic: m.Topic, QoS: 1}}
	if m.AvailabilityTopic != "" {
		topics = append(topics, paho.SubscribeOptions{Topic: m.AvailabilityTopic, QoS: 1})
	}
	cfg := autopaho.ClientConfig{
		ServerUrls:                    []*url.URL{m.Broker},
		KeepAlive:                     20,
		CleanStartOnInitialConnection: true,
		ReconnectBackoff:              func(int) time.Duration { return 2 * time.Second },
		ConnectTimeout:                5 * time.Second,
		ConnectUsername:               m.Username,
		ConnectPassword:               []byte(m.Password),
		OnConnectionUp: func(cm *autopaho.ConnectionManager, _ *paho.Connack) {
			go func() {
				subCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				_, _ = cm.Subscribe(subCtx, &paho.Subscribe{Subscriptions: topics})
			}()
		},
		ClientConfig: paho.ClientConfig{
			ClientID: "circadian-" + strconv.FormatInt(time.Now().UnixNano(), 36),
			OnPublishReceived: []func(paho.PublishReceived) (bool, error){
				func(pr paho.PublishReceived) (bool, error) {
					report(m.interpret(pr.Packet.Topic, pr.Packet.Payload))
					return true, nil
				},
			},
		},
	}
	cm, err := autopaho.NewConnection(ctx, cfg)
	if err != nil {
		return err
	}
	<-ctx.Done()
	<-cm.Done()
	return ctx.Err()
}

func (m *MQTT) interpret(topic string, payload []byte) Reading {
	r := Reading{Mains: Unknown, At: time.Now()}
	if m.Now != nil {
		r.At = m.Now()
	}
	if topic == m.AvailabilityTopic && topic != m.Topic {
		if strings.TrimSpace(string(payload)) == m.OfflinePayload {
			r.Findings = []string{"the monitor reports itself offline"}
			return r
		}
		r.Findings = []string{"the monitor is back; waiting for its next state message"}
		return r
	}
	var msg any
	if err := json.Unmarshal(payload, &msg); err != nil {
		r.Findings = []string{"the message is not JSON: " + err.Error()}
		return r
	}
	eval := func(name string, rule *Rule) (bool, bool) {
		if rule == nil {
			return false, false
		}
		ok, err := rule.Eval(msg)
		if err != nil {
			r.Findings = append(r.Findings, name+": "+err.Error())
			return false, false
		}
		return ok, true
	}
	onBattery, haveOnBattery := eval("on_battery", m.OnBattery)
	online, haveOnline := eval("online", m.Online)
	critical, _ := eval("critical", m.Critical)
	if len(r.Findings) > 0 {
		return r
	}
	switch {
	case haveOnBattery && onBattery:
		r.Mains = OnBattery
	case haveOnline && online:
		r.Mains = Online
	case haveOnBattery && !haveOnline:
		r.Mains = Online
	case haveOnline && !haveOnBattery:
		r.Mains = OnBattery
	case haveOnBattery && haveOnline:
		r.Findings = []string{"the message says neither on battery nor online"}
	}
	r.Low = critical
	return r
}

// Rule compares one field of a JSON message with a value.
type Rule struct {
	Path  []string
	Op    string
	Value string
}

// ParseRule reads a rule such as status.alert_level==critical.
func ParseRule(text string) (*Rule, error) {
	for _, op := range []string{"==", "!=", "<=", ">=", "<", ">"} {
		path, value, found := strings.Cut(text, op)
		if !found {
			continue
		}
		path, value = strings.TrimSpace(path), strings.TrimSpace(value)
		if path == "" || value == "" {
			break
		}
		if op != "==" && op != "!=" {
			if _, err := strconv.ParseFloat(value, 64); err != nil {
				return nil, fmt.Errorf("rule %q compares with %s, so %q must be a number", text, op, value)
			}
		}
		return &Rule{Path: strings.Split(path, "."), Op: op, Value: value}, nil
	}
	return nil, fmt.Errorf("rule %q must look like path==value", text)
}

// Eval applies the rule to a decoded JSON message.
func (r *Rule) Eval(msg any) (bool, error) {
	cur := msg
	for _, key := range r.Path {
		obj, ok := cur.(map[string]any)
		if !ok {
			return false, fmt.Errorf("%s is not in the message", strings.Join(r.Path, "."))
		}
		if cur, ok = obj[key]; !ok {
			return false, fmt.Errorf("%s is not in the message", strings.Join(r.Path, "."))
		}
	}
	if r.Op == "==" || r.Op == "!=" {
		equal := text(cur) == r.Value
		if num, isNum := cur.(float64); isNum {
			if want, err := strconv.ParseFloat(r.Value, 64); err == nil {
				equal = num == want
			}
		}
		return equal == (r.Op == "=="), nil
	}
	num, ok := cur.(float64)
	if !ok {
		return false, fmt.Errorf("%s is not a number", strings.Join(r.Path, "."))
	}
	want, _ := strconv.ParseFloat(r.Value, 64)
	switch r.Op {
	case "<":
		return num < want, nil
	case "<=":
		return num <= want, nil
	case ">":
		return num > want, nil
	default:
		return num >= want, nil
	}
}

func text(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case nil:
		return "null"
	}
	return fmt.Sprint(v)
}
