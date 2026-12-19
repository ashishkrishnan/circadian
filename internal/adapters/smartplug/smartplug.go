// Package smartplug wakes a node by cycling the smart plug it is plugged
// into, for a node whose firmware powers on when AC returns. It also
// reads the plug's power meter.
package smartplug

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"circadian/internal/adapter"
	"circadian/internal/model"
)

// Name is the adapter name used in the model.
const Name = "smartplug"

// Adapter implements adapter.Waker.
//
// Options of the wake entry:
//
//	device      required; a device with adapter tasmota or shelly
//	off_sec     seconds the plug stays off before it is switched on (10)
//	idle_watts  a metering plug is not switched off while it draws more
//	            than this, since the node is then running (15)
//
// The device needs an address. A tasmota device may give username and
// password; a shelly device may give switch, the switch id (0). A device
// with metering: true is asked for its power before it is switched off.
type Adapter struct {
	// Sleep waits between off and on; time is used if nil.
	Sleep func(ctx context.Context, d time.Duration) error
}

// Wake switches the plug off, waits, and switches it on. A plug that is
// already off is only switched on.
func (a Adapter) Wake(ctx context.Context, req adapter.Request) error {
	name, dev, err := req.Device()
	if err != nil {
		return err
	}
	p, err := open(name, dev)
	if err != nil {
		return err
	}
	off, err := seconds(req.Options, "off_sec", 10)
	if err != nil {
		return err
	}
	idle, err := seconds(req.Options, "idle_watts", 15)
	if err != nil {
		return err
	}
	on, watts, err := p.state(ctx)
	if err != nil {
		return fmt.Errorf("plug %s: %w", name, err)
	}
	if on {
		if metering, _ := dev.Options["metering"].(bool); metering && watts > idle {
			return fmt.Errorf("plug %s draws %.0f W, so the node is running; not cutting its power", name, watts)
		}
		if err := p.set(ctx, false); err != nil {
			return fmt.Errorf("plug %s: %w", name, err)
		}
		wait := time.Duration(off * float64(time.Second))
		if a.Sleep != nil {
			err = a.Sleep(ctx, wait)
		} else {
			select {
			case <-ctx.Done():
				err = ctx.Err()
			case <-time.After(wait):
			}
		}
		if err != nil {
			_ = p.set(context.WithoutCancel(ctx), true)
			return err
		}
	}
	if err := p.set(ctx, true); err != nil {
		return fmt.Errorf("plug %s: %w", name, err)
	}
	return nil
}

// Watts reads the power a metering plug reports.
func Watts(ctx context.Context, name string, dev model.Adapter) (float64, error) {
	p, err := open(name, dev)
	if err != nil {
		return 0, err
	}
	_, watts, err := p.state(ctx)
	return watts, err
}

func seconds(opts map[string]any, key string, fallback float64) (float64, error) {
	v, ok := opts[key]
	if !ok {
		return fallback, nil
	}
	n, err := strconv.ParseFloat(fmt.Sprint(v), 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s must be a number, got %v", key, v)
	}
	return n, nil
}

type plug struct {
	base string
	kind string
	dev  model.Adapter
}

func open(name string, dev model.Adapter) (plug, error) {
	if dev.Adapter != "tasmota" && dev.Adapter != "shelly" {
		return plug{}, fmt.Errorf("device %q is a %s; a smart plug is a tasmota or shelly device", name, dev.Adapter)
	}
	base, err := adapter.DeviceURL(name, dev)
	if err != nil {
		return plug{}, err
	}
	return plug{base: base, kind: dev.Adapter, dev: dev}, nil
}

func (p plug) get(ctx context.Context, path string, query url.Values, into any) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.base+path+"?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the plug answered %s", resp.Status)
	}
	if err := json.Unmarshal(body, into); err != nil {
		return errors.New("the plug answered something that is not JSON")
	}
	return nil
}

func (p plug) tasmota(ctx context.Context, command string, into any) error {
	q := url.Values{"cmnd": {command}}
	if user, _ := p.dev.Options["username"].(string); user != "" {
		q.Set("user", user)
	}
	if password, _ := p.dev.Options["password"].(string); password != "" {
		q.Set("password", password)
	}
	return p.get(ctx, "/cm", q, into)
}

func (p plug) switchID() string {
	if v, ok := p.dev.Options["switch"]; ok {
		return fmt.Sprint(v)
	}
	return "0"
}

func (p plug) state(ctx context.Context) (on bool, watts float64, err error) {
	if p.kind == "shelly" {
		var out struct {
			Output bool    `json:"output"`
			APower float64 `json:"apower"`
		}
		err = p.get(ctx, "/rpc/Switch.GetStatus", url.Values{"id": {p.switchID()}}, &out)
		return out.Output, out.APower, err
	}
	var power struct {
		Power string `json:"POWER"`
	}
	if err := p.tasmota(ctx, "Power", &power); err != nil {
		return false, 0, err
	}
	on = strings.EqualFold(power.Power, "ON")
	if metering, _ := p.dev.Options["metering"].(bool); !metering {
		return on, 0, nil
	}
	var status struct {
		StatusSNS struct {
			Energy struct {
				Power float64 `json:"Power"`
			} `json:"ENERGY"`
		} `json:"StatusSNS"`
	}
	if err := p.tasmota(ctx, "Status 8", &status); err != nil {
		return on, 0, err
	}
	return on, status.StatusSNS.Energy.Power, nil
}

func (p plug) set(ctx context.Context, on bool) error {
	if p.kind == "shelly" {
		var out map[string]any
		return p.get(ctx, "/rpc/Switch.Set", url.Values{"id": {p.switchID()}, "on": {strconv.FormatBool(on)}}, &out)
	}
	command, want := "Power Off", "OFF"
	if on {
		command, want = "Power On", "ON"
	}
	var out struct {
		Power string `json:"POWER"`
	}
	if err := p.tasmota(ctx, command, &out); err != nil {
		return err
	}
	if !strings.EqualFold(out.Power, want) {
		return fmt.Errorf("the plug stayed %s", out.Power)
	}
	return nil
}
