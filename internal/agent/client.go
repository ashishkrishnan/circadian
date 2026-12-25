package agent

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"
)

// Client talks to an agent. Fingerprint, when set, is the only
// certificate accepted; Seen is filled with the one the agent presented.
type Client struct {
	Address     string
	Port        int
	Fingerprint string
	Token       string
	Timeout     time.Duration
	Seen        string
}

func (c *Client) call(ctx context.Context, method, path string, body, into any) error {
	port := c.Port
	if port == 0 {
		port = DefaultPort
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	client := &http.Client{Timeout: timeout, Transport: &http.Transport{
		DisableKeepAlives: true,
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true,
			VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
				if len(raw) == 0 {
					return errors.New("the agent sent no certificate")
				}
				c.Seen = fingerprint(raw[0])
				if c.Fingerprint != "" && c.Seen != c.Fingerprint {
					return errors.New("the agent's certificate is not the one that was adopted")
				}
				return nil
			},
		},
	}}
	var payload io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(data)
	}
	target := "https://" + net.JoinHostPort(c.Address, strconv.Itoa(port)) + path
	req, err := http.NewRequestWithContext(ctx, method, target, payload)
	if err != nil {
		return err
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("agent: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 300 {
		var failure struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &failure) == nil && failure.Error != "" {
			return fmt.Errorf("agent: %s", failure.Error)
		}
		return fmt.Errorf("agent answered %s", resp.Status)
	}
	if into != nil {
		if err := json.Unmarshal(data, into); err != nil {
			return errors.New("agent answered with something that is not JSON")
		}
	}
	return nil
}

// Info asks the agent about its node. It needs no token.
func (c *Client) Info(ctx context.Context) (Info, error) {
	var info Info
	err := c.call(ctx, http.MethodGet, "/v1/info", nil, &info)
	return info, err
}

// Pair adopts the node with the code its agent printed. It returns the
// token to keep and sets Fingerprint to the certificate that was seen, so
// that later calls accept no other.
func (c *Client) Pair(ctx context.Context, code string) (token string, err error) {
	if _, err := c.Info(ctx); err != nil {
		return "", err
	}
	c.Fingerprint = c.Seen
	var out struct {
		Token string `json:"token"`
	}
	if err := c.call(ctx, http.MethodPost, "/v1/pair", map[string]string{"code": code}, &out); err != nil {
		return "", err
	}
	if out.Token == "" {
		return "", errors.New("agent gave no token")
	}
	c.Token = out.Token
	return out.Token, nil
}

// Shutdown tells the agent to shut its node down. A wake time, if not
// zero, is set on the node's hardware clock first. It returns what the
// agent could not prepare.
func (c *Client) Shutdown(ctx context.Context, wake time.Time) ([]string, error) {
	body := map[string]int64{}
	if !wake.IsZero() {
		body["wake_at"] = wake.Unix()
	}
	var out struct {
		Notes []string `json:"notes"`
	}
	err := c.call(ctx, http.MethodPost, "/v1/shutdown", body, &out)
	return out.Notes, err
}

// Beat tells the agent whether its node is on battery and how long it may
// go without hearing from circadian before it shuts the node down. A zero
// limit turns that off.
func (c *Client) Beat(ctx context.Context, onBattery bool, deadMan time.Duration) error {
	body := map[string]any{"on_battery": onBattery, "dead_man_sec": deadMan.Seconds()}
	return c.call(ctx, http.MethodPost, "/v1/heartbeat", body, nil)
}
