// Package wol wakes a node with a Wake-on-LAN magic packet.
package wol

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"circadian/internal/adapter"
)

// Name is the adapter name used in the model.
const Name = "wol"

// DefaultBroadcast is where packets go unless the broadcast option says
// otherwise.
const DefaultBroadcast = "255.255.255.255:9"

// Packet builds the magic packet for a MAC address.
func Packet(mac net.HardwareAddr) ([]byte, error) {
	if len(mac) != 6 {
		return nil, fmt.Errorf("%s is not a 48-bit MAC address", mac)
	}
	return append(bytes.Repeat([]byte{0xff}, 6), bytes.Repeat(mac, 16)...), nil
}

// Send broadcasts the magic packet for mac to addr three times.
func Send(ctx context.Context, mac net.HardwareAddr, addr string) error {
	packet, err := Packet(mac)
	if err != nil {
		return err
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "udp4", addr)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	for i := 0; i < 3; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
		if _, err := conn.Write(packet); err != nil {
			return err
		}
	}
	return nil
}

// Adapter implements adapter.Waker.
//
// Options:
//
//	mac        required; the MAC address of the node's wired interface
//	broadcast  host:port to send to, by default 255.255.255.255:9
type Adapter struct{}

// Wake sends the magic packet.
func (Adapter) Wake(ctx context.Context, req adapter.Request) error {
	mac, err := MAC(req.Options)
	if err != nil {
		return err
	}
	addr, _ := req.Options["broadcast"].(string)
	if addr == "" {
		addr = DefaultBroadcast
	}
	return Send(ctx, mac, addr)
}

// MAC reads the mac option.
func MAC(opts map[string]any) (net.HardwareAddr, error) {
	s, _ := opts["mac"].(string)
	if s == "" {
		return nil, errors.New("mac is required")
	}
	mac, err := net.ParseMAC(s)
	if err != nil || len(mac) != 6 {
		return nil, fmt.Errorf("mac %q is not a 48-bit MAC address", s)
	}
	return mac, nil
}
