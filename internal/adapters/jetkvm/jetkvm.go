// Package jetkvm wakes a node by asking a JetKVM on the same network to
// send the Wake-on-LAN packet.
package jetkvm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"time"

	"circadian/internal/adapter"
	"circadian/internal/adapters/wol"
)

// Name is the adapter name used in the model.
const Name = "jetkvm"

// Adapter implements adapter.Waker.
//
// Options of the wake entry:
//
//	device  required; a device with adapter jetkvm
//	mac     required; the MAC address to wake
//
// Options of the device:
//
//	address   the JetKVM's address
//	password  its local password; leave out when the device has none
type Adapter struct{}

// Wake logs in to the JetKVM and has it send the magic packet.
func (Adapter) Wake(ctx context.Context, req adapter.Request) error {
	name, dev, err := req.Device()
	if err != nil {
		return err
	}
	base, err := adapter.DeviceURL(name, dev)
	if err != nil {
		return err
	}
	mac, err := wol.MAC(req.Options)
	if err != nil {
		return err
	}
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 15 * time.Second}

	if password, _ := dev.Options["password"].(string); password != "" {
		body, _ := json.Marshal(map[string]string{"password": password})
		if err := post(ctx, client, base+"/auth/login-local", body); err != nil {
			return fmt.Errorf("log in to %s: %w", name, err)
		}
	}
	if err := post(ctx, client, base+"/device/send-wol/"+mac.String(), nil); err != nil {
		return fmt.Errorf("send wake packet from %s: %w", name, err)
	}
	return nil
}

func post(ctx context.Context, client *http.Client, url string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		text, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(text)))
	}
	return nil
}
