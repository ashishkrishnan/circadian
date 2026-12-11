// Package truenastest is a pretend TrueNAS for tests.
package truenastest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/coder/websocket"
)

// Server is a running pretend TrueNAS. Set the fields before use.
type Server struct {
	// URL is the WebSocket address of the API.
	URL string
	// APIKey and Username are the credentials that are accepted.
	APIKey   string
	Username string
	// Pools is the result of pool.query, as name to status.
	Pools map[string]string
	// ShutdownError, when set, is the error system.shutdown answers.
	ShutdownError string

	mu    sync.Mutex
	calls []string
}

// Calls returns the methods called so far, with the shutdown reason
// appended to system.shutdown.
func (s *Server) Calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

// Start runs the server until the test ends.
func Start(t *testing.T) *Server {
	t.Helper()
	s := &Server{APIKey: "key-123", Pools: map[string]string{"tank": "ONLINE"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/current" {
			http.NotFound(w, r)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		s.serve(r.Context(), conn)
	}))
	t.Cleanup(srv.Close)
	s.URL = "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/current"
	return s
}

func (s *Server) serve(ctx context.Context, conn *websocket.Conn) {
	authed := false
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var req struct {
			ID     int               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		if json.Unmarshal(data, &req) != nil {
			return
		}
		call := req.Method
		var result any
		var failure string
		switch {
		case req.Method == "auth.login_with_api_key":
			var key string
			if len(req.Params) == 1 {
				_ = json.Unmarshal(req.Params[0], &key)
			}
			authed = s.Username == "" && key == s.APIKey
			result = authed
		case req.Method == "auth.login_ex":
			var p struct {
				Mechanism string `json:"mechanism"`
				Username  string `json:"username"`
				APIKey    string `json:"api_key"`
			}
			if len(req.Params) == 1 {
				_ = json.Unmarshal(req.Params[0], &p)
			}
			authed = p.Mechanism == "API_KEY_PLAIN" && p.Username == s.Username && p.APIKey == s.APIKey
			if authed {
				result = map[string]any{"response_type": "SUCCESS"}
			} else {
				result = map[string]any{"response_type": "AUTH_ERR"}
			}
		case !authed:
			failure = "Not authenticated"
		case req.Method == "system.shutdown":
			var reason string
			if len(req.Params) > 0 {
				_ = json.Unmarshal(req.Params[0], &reason)
			}
			call += " " + reason
			failure = s.ShutdownError
		case req.Method == "pool.query":
			pools := []map[string]string{}
			for name, status := range s.Pools {
				pools = append(pools, map[string]string{"name": name, "status": status})
			}
			result = pools
		default:
			failure = "Method does not exist"
		}
		s.mu.Lock()
		s.calls = append(s.calls, call)
		s.mu.Unlock()

		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"jsonrpc":"2.0","method":"collection_update","params":{}}`))
		resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		if failure != "" {
			resp["error"] = map[string]any{"code": -32001, "message": "Method call error", "data": map[string]any{"reason": failure}}
		} else {
			resp["result"] = result
		}
		out, _ := json.Marshal(resp)
		if conn.Write(ctx, websocket.MessageText, out) != nil {
			return
		}
	}
}
