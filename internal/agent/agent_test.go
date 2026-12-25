package agent

import (
	"context"
	"crypto/tls"
	"net"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type machine struct {
	mu    sync.Mutex
	calls []string
}

func (m *machine) did(call string) {
	m.mu.Lock()
	m.calls = append(m.calls, call)
	m.mu.Unlock()
}

func (m *machine) got() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.calls...)
}

func (m *machine) host() Host {
	return Host{
		Halt: func(context.Context) error { m.did("halt"); return nil },
		NICs: func(context.Context) []NIC {
			return []NIC{{Name: "eth0", MAC: "02:00:00:00:00:05", WOL: true}, {Name: "wlan0", MAC: "02:00:00:00:00:06"}}
		},
		ArmWOL: func(_ context.Context, nic string) error { m.did("arm " + nic); return nil },
		Alarm:  func(_ context.Context, at time.Time) error { m.did("alarm " + at.UTC().Format("15:04")); return nil },
	}
}

func start(t *testing.T, dir string) (*Agent, *machine, *Client, string) {
	t.Helper()
	m := &machine{}
	a := &Agent{Dir: dir, Name: "tower", Version: "test", Host: m.host()}
	code, err := a.Open()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(a.Handler())
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{a.Certificate()}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "https://"))
	n, _ := strconv.Atoi(port)
	return a, m, &Client{Address: host, Port: n}, code
}

func (m *machine) wait(t *testing.T, want ...string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !reflect.DeepEqual(m.got(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("calls = %q, want %q", m.got(), want)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestInfoNeedsNoToken(t *testing.T) {
	a, _, c, _ := start(t, t.TempDir())
	info, err := c.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "tower" || info.Paired || len(info.NICs) != 2 || !info.NICs[0].WOL || c.Seen != a.Fingerprint() {
		t.Errorf("info = %+v seen = %s", info, c.Seen)
	}
}

func TestAdoptionThenShutdown(t *testing.T) {
	a, m, c, code := start(t, t.TempDir())
	ctx := context.Background()
	if _, err := c.Shutdown(ctx, time.Time{}); err == nil {
		t.Fatal("an agent nobody adopted shut its node down")
	}
	if _, err := c.Pair(ctx, "WRONG"); err == nil || !strings.Contains(err.Error(), "not the pairing code") {
		t.Fatalf("err = %v", err)
	}
	token, err := c.Pair(ctx, strings.ToLower(code))
	if err != nil || token == "" || c.Fingerprint != a.Fingerprint() {
		t.Fatalf("token = %q fingerprint = %q, %v", token, c.Fingerprint, err)
	}
	if _, err := c.Pair(ctx, code); err == nil {
		t.Error("the same code adopted the node twice")
	}
	notes, err := c.Shutdown(ctx, time.Date(2026, 1, 2, 3, 30, 0, 0, time.UTC))
	if err != nil || len(notes) != 0 {
		t.Fatalf("notes = %q, %v", notes, err)
	}
	m.wait(t, "arm eth0", "alarm 03:30", "halt")
}

func TestATokenSurvivesARestartAndAWrongOneIsRefused(t *testing.T) {
	dir := t.TempDir()
	_, _, c, code := start(t, dir)
	token, err := c.Pair(context.Background(), code)
	if err != nil {
		t.Fatal(err)
	}
	_, m, again, _ := start(t, dir)
	again.Token, again.Fingerprint = token, c.Fingerprint
	if err := again.Beat(context.Background(), false, 0); err != nil {
		t.Fatalf("after a restart: %v", err)
	}
	again.Token = token + "x"
	if _, err := again.Shutdown(context.Background(), time.Time{}); err == nil {
		t.Error("a wrong token was accepted")
	}
	if len(m.got()) != 0 {
		t.Errorf("calls = %q", m.got())
	}
}

func TestAnotherCertificateIsRefused(t *testing.T) {
	_, _, c, _ := start(t, t.TempDir())
	c.Fingerprint = strings.Repeat("0", 64)
	if _, err := c.Info(context.Background()); err == nil || !strings.Contains(err.Error(), "not the one that was adopted") {
		t.Errorf("err = %v", err)
	}
}

func TestPairingLocksAfterTooManyWrongCodes(t *testing.T) {
	_, _, c, code := start(t, t.TempDir())
	for i := 0; i < maxWrongCodes; i++ {
		_, _ = c.Pair(context.Background(), "NOPE")
	}
	if _, err := c.Pair(context.Background(), code); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Errorf("err = %v", err)
	}
}

func TestDeadManShutsDownOnlyOnBatteryAndOutOfContact(t *testing.T) {
	a, m, c, code := start(t, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := c.Pair(ctx, code); err != nil {
		t.Fatal(err)
	}
	go a.Run(ctx, time.Millisecond)
	m.wait(t, "arm eth0")

	if err := c.Beat(ctx, false, 20*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	m.wait(t, "arm eth0")

	if err := c.Beat(ctx, true, 20*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	m.wait(t, "arm eth0", "arm eth0", "halt")
	time.Sleep(30 * time.Millisecond)
	m.wait(t, "arm eth0", "arm eth0", "halt")
}

func TestDeadManIsHeldOffByHeartbeats(t *testing.T) {
	a, m, c, code := start(t, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := c.Pair(ctx, code); err != nil {
		t.Fatal(err)
	}
	go a.Run(ctx, time.Millisecond)
	for i := 0; i < 8; i++ {
		if err := c.Beat(ctx, true, 300*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	m.wait(t, "arm eth0")
}
