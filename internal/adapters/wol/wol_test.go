package wol_test

import (
	"bytes"
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"circadian/internal/adapter"
	"circadian/internal/adapters/wol"
)

func TestWakeSendsTheMagicPacket(t *testing.T) {
	listener, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()

	req := adapter.Request{Options: map[string]any{"mac": "02:00:00:00:00:18", "broadcast": listener.LocalAddr().String()}}
	if err := (wol.Adapter{}).Wake(context.Background(), req); err != nil {
		t.Fatal(err)
	}

	want := append(bytes.Repeat([]byte{0xff}, 6), bytes.Repeat([]byte{0x02, 0, 0, 0, 0, 0x18}, 16)...)
	buf := make([]byte, 200)
	for i := 0; i < 3; i++ {
		_ = listener.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, _, err := listener.ReadFrom(buf)
		if err != nil {
			t.Fatalf("packet %d: %v", i+1, err)
		}
		if !bytes.Equal(buf[:n], want) {
			t.Errorf("packet %d = %x", i+1, buf[:n])
		}
	}
}

func TestWakeErrors(t *testing.T) {
	cases := []struct {
		opts     map[string]any
		contains string
	}{
		{map[string]any{}, "mac is required"},
		{map[string]any{"mac": "not-a-mac"}, "not a 48-bit MAC"},
		{map[string]any{"mac": "02:00:00:00:00:00:00:18"}, "not a 48-bit MAC"},
		{map[string]any{"mac": "02:00:00:00:00:18", "broadcast": "nowhere"}, "missing port"},
	}
	for _, tc := range cases {
		err := (wol.Adapter{}).Wake(context.Background(), adapter.Request{Options: tc.opts})
		if err == nil || !strings.Contains(err.Error(), tc.contains) {
			t.Errorf("%v: err = %v", tc.opts, err)
		}
	}
}
