// Package proxmox shuts down a Proxmox VE node through its API. Proxmox
// stops the node's guests in their configured order before it powers off.
package proxmox

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"circadian/internal/adapter"
)

// Name is the adapter name used in the model.
const Name = "proxmox"

// Adapter implements adapter.Shutdowner.
//
// Options:
//
//	api_token     required; user@realm!tokenid=secret, with Sys.PowerMgmt
//	              on the node; use an env:// or file:// reference
//	node          the node's name in Proxmox, if not its name in the model
//	url           the API address, if not https://<address>:8006
//	insecure_tls  true to accept a self-signed certificate
type Adapter struct{}

var nodeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)

// Shutdown tells the node to shut down.
func (Adapter) Shutdown(ctx context.Context, req adapter.Request) error {
	token, _ := req.Options["api_token"].(string)
	if !strings.Contains(token, "!") || !strings.Contains(token, "=") {
		return errors.New("api_token is required, as user@realm!tokenid=secret")
	}
	node, _ := req.Options["node"].(string)
	if node == "" {
		node = req.Node
	}
	if !nodeName.MatchString(node) {
		return fmt.Errorf("%q is not a Proxmox node name", node)
	}
	base, _ := req.Options["url"].(string)
	if base == "" {
		base = "https://" + req.Address + ":8006"
	}
	client := &http.Client{Timeout: 20 * time.Second}
	if insecure, _ := req.Options["insecure_tls"].(bool); insecure {
		client.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	}
	target := strings.TrimRight(base, "/") + "/api2/json/nodes/" + node + "/status"
	form := url.Values{"command": {"shutdown"}}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Authorization", "PVEAPIToken="+token)
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("proxmox: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("proxmox answered %s %s", resp.Status, strings.TrimSpace(string(body)))
	}
	return nil
}
