// Package redfish powers a server on and off through its baseboard
// management controller (iDRAC, iLO, XClarity, OpenBMC and others) with
// the Redfish API.
package redfish

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"circadian/internal/adapter"
)

// Name is the adapter name used in the model.
const Name = "redfish"

// Adapter implements adapter.Shutdowner and adapter.Waker.
//
// Options of the shutdown or wake entry:
//
//	device  required; a device with adapter redfish
//
// The device needs address (or url), username and password. It may give
// system, the path of the system to act on when the controller has more
// than one, and insecure_tls: true to accept a self-signed certificate.
type Adapter struct{}

// Shutdown asks the operating system to shut down, as a short press of
// the power button does.
func (Adapter) Shutdown(ctx context.Context, req adapter.Request) error {
	return reset(ctx, req, "GracefulShutdown")
}

// Wake powers the server on. A server that is already on is not an error.
func (Adapter) Wake(ctx context.Context, req adapter.Request) error {
	return reset(ctx, req, "On")
}

type bmc struct {
	name     string
	base     string
	user     string
	password string
	client   *http.Client
}

func reset(ctx context.Context, req adapter.Request, kind string) error {
	name, dev, err := req.Device()
	if err != nil {
		return err
	}
	if dev.Adapter != Name {
		return fmt.Errorf("device %q is a %s, not a redfish controller", name, dev.Adapter)
	}
	b := bmc{name: name, client: &http.Client{Timeout: 20 * time.Second}}
	if u, _ := dev.Options["url"].(string); u != "" {
		b.base = strings.TrimRight(u, "/")
	} else if address, _ := dev.Options["address"].(string); address != "" {
		b.base = "https://" + address
	} else {
		return fmt.Errorf("device %q has no address", name)
	}
	b.user, _ = dev.Options["username"].(string)
	b.password, _ = dev.Options["password"].(string)
	if b.user == "" || b.password == "" {
		return fmt.Errorf("device %q needs username and password", name)
	}
	if insecure, _ := dev.Options["insecure_tls"].(bool); insecure {
		b.client.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	}
	system, _ := dev.Options["system"].(string)
	if system == "" {
		var list struct {
			Members []struct {
				ID string `json:"@odata.id"`
			} `json:"Members"`
		}
		if err := b.do(ctx, http.MethodGet, "/redfish/v1/Systems", nil, &list); err != nil {
			return err
		}
		switch len(list.Members) {
		case 0:
			return fmt.Errorf("redfish %s lists no system", name)
		case 1:
			system = list.Members[0].ID
		default:
			return fmt.Errorf("redfish %s has %d systems; set system on the device", name, len(list.Members))
		}
	}
	var state struct {
		PowerState string `json:"PowerState"`
	}
	if err := b.do(ctx, http.MethodGet, system, nil, &state); err != nil {
		return err
	}
	if kind == "On" && strings.EqualFold(state.PowerState, "On") {
		return nil
	}
	if kind == "GracefulShutdown" && strings.EqualFold(state.PowerState, "Off") {
		return nil
	}
	return b.do(ctx, http.MethodPost, strings.TrimRight(system, "/")+"/Actions/ComputerSystem.Reset", map[string]string{"ResetType": kind}, nil)
}

func (b bmc) do(ctx context.Context, method, path string, body, into any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, b.base+path, reader)
	if err != nil {
		return err
	}
	req.SetBasicAuth(b.user, b.password)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("redfish %s: %w", b.name, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var fault struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(data, &fault)
		return fmt.Errorf("redfish %s answered %s %s", b.name, resp.Status, fault.Error.Message)
	}
	if into == nil {
		return nil
	}
	if err := json.Unmarshal(data, into); err != nil {
		return errors.New("redfish " + b.name + " answered something that is not JSON")
	}
	return nil
}
