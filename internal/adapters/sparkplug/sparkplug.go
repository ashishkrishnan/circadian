// Package sparkplug wakes and shuts down a node through a Sparkplug, a
// controller wired to the node's power-button and USB headers.
package sparkplug

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"circadian/internal/adapter"
)

// Name is the adapter name used in the model.
const Name = "sparkplug"

// Adapter implements adapter.Waker and adapter.Shutdowner.
//
// Options of the wake or shutdown entry:
//
//	device    required; a device with adapter sparkplug
//	os        wake: the operating system to boot, on a dual-boot node
//	strategy  wake: the boot strategy
//	force     act during the Sparkplug's cooldown
//	hard      shutdown: hold the power button until the power cuts
//
// The device needs an address.
type Adapter struct{}

// Wake presses the power button and, on a dual-boot node, selects the
// operating system. A node that is already on is not an error.
func (Adapter) Wake(ctx context.Context, req adapter.Request) error {
	status, body, err := call(ctx, req, "/wake", "os", "strategy", "force")
	if err != nil {
		return err
	}
	if status == http.StatusConflict {
		return nil
	}
	return check(status, body)
}

// Shutdown presses the power button so the operating system shuts down.
func (Adapter) Shutdown(ctx context.Context, req adapter.Request) error {
	status, body, err := call(ctx, req, "/shutdown", "force", "hard")
	if err != nil {
		return err
	}
	return check(status, body)
}

func call(ctx context.Context, req adapter.Request, path string, params ...string) (int, string, error) {
	name, dev, err := req.Device()
	if err != nil {
		return 0, "", err
	}
	base, err := adapter.DeviceURL(name, dev)
	if err != nil {
		return 0, "", err
	}
	query := url.Values{}
	for _, p := range params {
		if v, ok := req.Options[p]; ok {
			query.Set(p, fmt.Sprint(v))
		}
	}
	target := base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, "", err
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(httpReq)
	if err != nil {
		return 0, "", fmt.Errorf("sparkplug %s: %w", name, err)
	}
	defer func() { _ = resp.Body.Close() }()
	text, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return resp.StatusCode, strings.TrimSpace(string(text)), nil
}

func check(status int, body string) error {
	switch {
	case status >= 200 && status < 300:
		return nil
	case status == http.StatusTooManyRequests:
		return fmt.Errorf("the sparkplug is busy or cooling down: %s", body)
	}
	return fmt.Errorf("the sparkplug answered %d: %s", status, body)
}
