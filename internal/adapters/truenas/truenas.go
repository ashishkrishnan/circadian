// Package truenas talks to TrueNAS over its JSON-RPC 2.0 WebSocket API.
package truenas

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/coder/websocket"

	"circadian/internal/adapter"
)

// Name is the adapter name used in the model.
const Name = "truenas"

// Config is how to reach one TrueNAS system.
//
// Options in the model:
//
//	api_key       required; use an env:// or file:// reference
//	username      the user the key belongs to; when set, auth.login_ex is
//	              used, otherwise the older auth.login_with_api_key
//	insecure_tls  accept a self-signed certificate
//	url           override wss://<address>/api/current
type Config struct {
	URL         string
	APIKey      string
	Username    string
	InsecureTLS bool
}

// ConfigFromOptions reads a Config from adapter options.
func ConfigFromOptions(address string, opts map[string]any) (Config, error) {
	c := Config{URL: "wss://" + address + "/api/current"}
	if v, ok := opts["url"].(string); ok && v != "" {
		c.URL = v
	}
	c.APIKey, _ = opts["api_key"].(string)
	if c.APIKey == "" {
		return c, errors.New("api_key is required")
	}
	c.Username, _ = opts["username"].(string)
	c.InsecureTLS, _ = opts["insecure_tls"].(bool)
	return c, nil
}

// Pool is one storage pool as reported by pool.query.
type Pool struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

// Client is an authenticated connection.
type Client struct {
	conn *websocket.Conn
	next int
}

// Dial connects and logs in.
func Dial(ctx context.Context, cfg Config) (*Client, error) {
	opts := &websocket.DialOptions{}
	if cfg.InsecureTLS {
		opts.HTTPClient = &http.Client{Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		}}
	}
	conn, resp, err := websocket.Dial(ctx, cfg.URL, opts)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", cfg.URL, err)
	}
	conn.SetReadLimit(16 << 20)
	c := &Client{conn: conn}
	if err := c.login(ctx, cfg); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *Client) login(ctx context.Context, cfg Config) error {
	if cfg.Username == "" {
		var ok bool
		if err := c.Call(ctx, "auth.login_with_api_key", []any{cfg.APIKey}, &ok); err != nil {
			return fmt.Errorf("login: %w", err)
		}
		if !ok {
			return errors.New("login: the API key was rejected")
		}
		return nil
	}
	var res struct {
		ResponseType string `json:"response_type"`
	}
	params := []any{map[string]any{"mechanism": "API_KEY_PLAIN", "username": cfg.Username, "api_key": cfg.APIKey}}
	if err := c.Call(ctx, "auth.login_ex", params, &res); err != nil {
		return fmt.Errorf("login: %w", err)
	}
	if res.ResponseType != "SUCCESS" {
		return fmt.Errorf("login: the server answered %s", res.ResponseType)
	}
	return nil
}

// Call makes one request and decodes its result into out, which may be nil.
func (c *Client) Call(ctx context.Context, method string, params []any, out any) error {
	c.next++
	id := c.next
	if params == nil {
		params = []any{}
	}
	req, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		return err
	}
	if err := c.conn.Write(ctx, websocket.MessageText, req); err != nil {
		return err
	}
	for {
		_, data, err := c.conn.Read(ctx)
		if err != nil {
			return err
		}
		var msg struct {
			ID     *int            `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
				Data    struct {
					Reason string `json:"reason"`
				} `json:"data"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &msg) != nil || msg.ID == nil || *msg.ID != id {
			continue
		}
		if msg.Error != nil {
			text := msg.Error.Message
			if msg.Error.Data.Reason != "" {
				text += ": " + msg.Error.Data.Reason
			}
			return fmt.Errorf("%s: %s", method, strings.TrimSpace(text))
		}
		if out == nil || len(msg.Result) == 0 {
			return nil
		}
		return json.Unmarshal(msg.Result, out)
	}
}

// Shutdown asks the system to shut down.
func (c *Client) Shutdown(ctx context.Context, reason string) error {
	return c.Call(ctx, "system.shutdown", []any{reason}, nil)
}

// Pools lists the storage pools.
func (c *Client) Pools(ctx context.Context) ([]Pool, error) {
	var pools []Pool
	err := c.Call(ctx, "pool.query", nil, &pools)
	return pools, err
}

// Close ends the connection.
func (c *Client) Close() {
	_ = c.conn.Close(websocket.StatusNormalClosure, "")
}

// Adapter implements adapter.Shutdowner.
type Adapter struct{}

// Shutdown logs in and asks the system to shut down.
func (Adapter) Shutdown(ctx context.Context, req adapter.Request) error {
	cfg, err := ConfigFromOptions(req.Address, req.Options)
	if err != nil {
		return err
	}
	c, err := Dial(ctx, cfg)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.Shutdown(ctx, "circadian")
}

// PoolsOnline reports whether the system has at least one pool and all of
// them are in the wanted status.
func PoolsOnline(ctx context.Context, cfg Config, want string) (bool, error) {
	c, err := Dial(ctx, cfg)
	if err != nil {
		return false, err
	}
	defer c.Close()
	pools, err := c.Pools(ctx)
	if err != nil {
		return false, err
	}
	for _, p := range pools {
		if p.Status != want {
			return false, nil
		}
	}
	return len(pools) > 0, nil
}
