// Package agent is the optional helper a node can run. It lets circadian
// adopt the node with a pairing code instead of an SSH login, shuts the
// node down when told to, keeps Wake-on-LAN armed, can set the hardware
// clock to power the node back on, and shuts the node down by itself when
// it is on battery and has lost contact with circadian.
package agent

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// DefaultPort is the port an agent listens on.
const DefaultPort = 8793

const maxWrongCodes = 5

// NIC is a network interface of the node. WOL says whether it can wake
// the node.
type NIC struct {
	Name string `json:"name"`
	MAC  string `json:"mac"`
	WOL  bool   `json:"wol"`
}

// Info is what an agent says about its node to anyone who asks.
type Info struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	OS      string `json:"os"`
	Paired  bool   `json:"paired"`
	NICs    []NIC  `json:"nics,omitempty"`
}

// Host is what the agent does to the machine it runs on.
type Host struct {
	Halt   func(ctx context.Context) error
	NICs   func(ctx context.Context) []NIC
	ArmWOL func(ctx context.Context, nic string) error
	Alarm  func(ctx context.Context, at time.Time) error
}

// Agent serves one node. Dir holds its certificate and the hash of the
// token it gave the controller that adopted it.
type Agent struct {
	Dir     string
	Name    string
	Version string
	Host    Host
	Now     func() time.Time
	Log     func(format string, args ...any)

	mu        sync.Mutex
	cert      tls.Certificate
	tokenHash string
	code      string
	wrong     int
	lastBeat  time.Time
	onBattery bool
	deadMan   time.Duration
	halting   bool
}

type saved struct {
	TokenHash string `json:"token_hash"`
}

func (a *Agent) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *Agent) logf(format string, args ...any) {
	if a.Log != nil {
		a.Log(format, args...)
	}
}

// Open loads the agent's state, creating its certificate on first use,
// and returns the pairing code a controller must give to adopt the node.
// The code changes every time the agent starts.
func (a *Agent) Open() (code string, err error) {
	if err := os.MkdirAll(a.Dir, 0o700); err != nil {
		return "", err
	}
	if a.cert, err = loadOrMakeCert(a.Dir, a.Name); err != nil {
		return "", err
	}
	if data, err := os.ReadFile(filepath.Join(a.Dir, "agent.json")); err == nil {
		var s saved
		if err := json.Unmarshal(data, &s); err != nil {
			return "", fmt.Errorf("agent.json: %w", err)
		}
		a.tokenHash = s.TokenHash
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	a.code = randomText(8, "ABCDEFGHJKLMNPQRSTUVWXYZ23456789")
	return a.code, nil
}

// Certificate is the agent's TLS certificate.
func (a *Agent) Certificate() tls.Certificate { return a.cert }

// Fingerprint identifies the agent's certificate. A controller remembers
// it at adoption and refuses any other.
func (a *Agent) Fingerprint() string { return fingerprint(a.cert.Certificate[0]) }

func fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func randomText(n int, alphabet string) string {
	out := make([]byte, n)
	for i := range out {
		k, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			panic(err)
		}
		out[i] = alphabet[k.Int64()]
	}
	return string(out)
}

func loadOrMakeCert(dir, name string) (tls.Certificate, error) {
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if cert, err := tls.LoadX509KeyPair(certFile, keyFile); err == nil {
		return cert, nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return tls.Certificate{}, err
	}
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "circadian agent " + name},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(30, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return tls.Certificate{}, err
	}
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		return tls.Certificate{}, err
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return tls.Certificate{}, err
	}
	return tls.LoadX509KeyPair(certFile, keyFile)
}

func (a *Agent) info(ctx context.Context) Info {
	a.mu.Lock()
	paired := a.tokenHash != ""
	a.mu.Unlock()
	info := Info{Name: a.Name, Version: a.Version, OS: runtime.GOOS, Paired: paired}
	if a.Host.NICs != nil {
		info.NICs = a.Host.NICs(ctx)
	}
	return info
}

// Handler serves the agent's API.
func (a *Agent) Handler() http.Handler {
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	refuse := func(w http.ResponseWriter, status int, message string) {
		reply(w, status, map[string]string{"error": message})
	}
	authed := func(next func(w http.ResponseWriter, r *http.Request)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			a.mu.Lock()
			want := a.tokenHash
			a.mu.Unlock()
			if want == "" || subtle.ConstantTimeCompare([]byte(hashToken(token)), []byte(want)) != 1 {
				refuse(w, http.StatusUnauthorized, "this agent has not been adopted with that token")
				return
			}
			next(w, r)
		}
	}
	read := func(w http.ResponseWriter, r *http.Request, into any) bool {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(into); err != nil {
			refuse(w, http.StatusBadRequest, "the request is not JSON")
			return false
		}
		return true
	}

	mux.HandleFunc("GET /v1/info", func(w http.ResponseWriter, r *http.Request) {
		reply(w, http.StatusOK, a.info(r.Context()))
	})
	mux.HandleFunc("POST /v1/pair", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Code string `json:"code"`
		}
		if !read(w, r, &req) {
			return
		}
		token, err := a.pair(req.Code)
		if err != nil {
			refuse(w, http.StatusForbidden, err.Error())
			return
		}
		reply(w, http.StatusOK, map[string]string{"token": token})
	})
	mux.HandleFunc("POST /v1/heartbeat", authed(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			OnBattery  bool    `json:"on_battery"`
			DeadManSec float64 `json:"dead_man_sec"`
		}
		if !read(w, r, &req) {
			return
		}
		a.mu.Lock()
		a.lastBeat, a.onBattery = a.now(), req.OnBattery
		a.deadMan = time.Duration(req.DeadManSec * float64(time.Second))
		a.mu.Unlock()
		reply(w, http.StatusOK, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("POST /v1/shutdown", authed(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			WakeAt int64 `json:"wake_at"`
		}
		if !read(w, r, &req) {
			return
		}
		var wake time.Time
		if req.WakeAt > 0 {
			wake = time.Unix(req.WakeAt, 0)
		}
		notes := a.prepare(r.Context(), wake)
		reply(w, http.StatusAccepted, map[string]any{"notes": notes})
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		go a.halt("circadian asked for it")
	}))
	return mux
}

func (a *Agent) pair(code string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.wrong >= maxWrongCodes {
		return "", errors.New("too many wrong codes; restart the agent for a new one")
	}
	if subtle.ConstantTimeCompare([]byte(strings.ToUpper(strings.TrimSpace(code))), []byte(a.code)) != 1 {
		a.wrong++
		return "", errors.New("that is not the pairing code the agent printed")
	}
	token := randomText(48, "abcdefghijklmnopqrstuvwxyz0123456789")
	data, err := json.Marshal(saved{TokenHash: hashToken(token)})
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(a.Dir, "agent.json"), data, 0o600); err != nil {
		return "", err
	}
	a.tokenHash = hashToken(token)
	a.code = randomText(8, "ABCDEFGHJKLMNPQRSTUVWXYZ23456789")
	a.logf("adopted; any earlier token no longer works")
	return token, nil
}

// prepare arms Wake-on-LAN and, if wake is set, the clock alarm. It
// returns what could not be done; none of it stops a shutdown.
func (a *Agent) prepare(ctx context.Context, wake time.Time) []string {
	notes := []string{}
	if a.Host.NICs != nil && a.Host.ArmWOL != nil {
		for _, nic := range a.Host.NICs(ctx) {
			if !nic.WOL {
				continue
			}
			if err := a.Host.ArmWOL(ctx, nic.Name); err != nil {
				notes = append(notes, fmt.Sprintf("wake-on-LAN was not armed on %s: %v", nic.Name, err))
			}
		}
	}
	if !wake.IsZero() {
		if a.Host.Alarm == nil {
			notes = append(notes, "this machine cannot set a wake alarm")
		} else if err := a.Host.Alarm(ctx, wake); err != nil {
			notes = append(notes, fmt.Sprintf("the wake alarm was not set: %v", err))
		}
	}
	for _, n := range notes {
		a.logf("%s", n)
	}
	return notes
}

func (a *Agent) halt(why string) {
	a.mu.Lock()
	if a.halting || a.Host.Halt == nil {
		a.mu.Unlock()
		return
	}
	a.halting = true
	a.mu.Unlock()
	a.logf("shutting down: %s", why)
	if err := a.Host.Halt(context.Background()); err != nil {
		a.logf("shutdown failed: %v", err)
		a.mu.Lock()
		a.halting = false
		a.mu.Unlock()
	}
}

// Run arms Wake-on-LAN and then watches for the dead-man condition: the
// controller last said the node is on battery, set a limit, and has not
// been heard from for longer than that limit.
func (a *Agent) Run(ctx context.Context, tick time.Duration) {
	a.prepare(ctx, time.Time{})
	if tick <= 0 {
		tick = time.Second
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(tick):
		}
		a.mu.Lock()
		silent := a.now().Sub(a.lastBeat)
		due := !a.halting && a.onBattery && a.deadMan > 0 && silent > a.deadMan
		a.mu.Unlock()
		if due {
			a.prepare(ctx, time.Time{})
			a.halt(fmt.Sprintf("on battery and no word from circadian for %s", silent.Round(time.Second)))
		}
	}
}
