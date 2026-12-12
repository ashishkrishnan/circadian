package nut_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"circadian/internal/nut"
	"circadian/internal/nut/nuttest"
)

func dial(t *testing.T, srv *nuttest.Server) *nut.Client {
	t.Helper()
	c, err := nut.Dial(context.Background(), srv.Addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestReadingAUPS(t *testing.T) {
	srv := nuttest.Start(t)
	srv.Set("servers", "ups.status", "OB LB")
	srv.Set("servers", "ups.model", `Online "1K" \ Plus`)
	srv.Set("network", "ups.status", "OL")
	c := dial(t, srv)
	ctx := context.Background()

	upses, err := c.UPSes(ctx)
	if want := map[string]string{"servers": "pretend servers", "network": "pretend network"}; err != nil || !reflect.DeepEqual(upses, want) {
		t.Errorf("UPSes = %v, %v", upses, err)
	}
	vars, err := c.Vars(ctx, "servers")
	if want := map[string]string{"ups.status": "OB LB", "ups.model": `Online "1K" \ Plus`}; err != nil || !reflect.DeepEqual(vars, want) {
		t.Errorf("Vars = %q, %v", vars, err)
	}
	if got, err := c.Var(ctx, "network", "ups.status"); err != nil || got != "OL" {
		t.Errorf("Var = %q, %v", got, err)
	}
	if got, err := c.Commands(ctx, "servers"); err != nil || !reflect.DeepEqual(got, []string{"shutdown.return", "test.battery.start"}) {
		t.Errorf("Commands = %v, %v", got, err)
	}
}

func TestErrors(t *testing.T) {
	srv := nuttest.Start(t)
	srv.Set("servers", "ups.status", "OL")
	c := dial(t, srv)
	ctx := context.Background()

	if _, err := c.Var(ctx, "ghost", "ups.status"); err == nil || !strings.Contains(err.Error(), "UNKNOWN-UPS") {
		t.Errorf("unknown UPS: %v", err)
	}
	if _, err := c.Var(ctx, "servers", "battery.charge"); err == nil || !strings.Contains(err.Error(), "VAR-NOT-SUPPORTED") {
		t.Errorf("unknown variable: %v", err)
	}
	if _, err := c.Vars(ctx, "ghost"); err == nil || !strings.Contains(err.Error(), "UNKNOWN-UPS") {
		t.Errorf("vars of unknown UPS: %v", err)
	}
	if got, err := c.Var(ctx, "servers", "ups.status"); err != nil || got != "OL" {
		t.Errorf("the connection should survive an error: %q, %v", got, err)
	}
}

func TestInstCmdNeedsALogin(t *testing.T) {
	srv := nuttest.Start(t)
	srv.Set("servers", "ups.status", "OB")
	c := dial(t, srv)
	ctx := context.Background()

	if err := c.InstCmd(ctx, "servers", "shutdown.return"); err == nil || !strings.Contains(err.Error(), "ACCESS-DENIED") {
		t.Errorf("without login: %v", err)
	}
	if err := c.Login(ctx, "circadian", `p"w`); err != nil {
		t.Fatal(err)
	}
	if err := c.InstCmd(ctx, "servers", "shutdown.return"); err == nil {
		t.Error("a wrong password was accepted")
	}
	if err := c.Login(ctx, "circadian", "pw"); err != nil {
		t.Fatal(err)
	}
	if err := c.InstCmd(ctx, "servers", "shutdown.return"); err != nil {
		t.Fatal(err)
	}
	if err := c.InstCmd(ctx, "servers", "load.off"); err == nil || !strings.Contains(err.Error(), "CMD-NOT-SUPPORTED") {
		t.Errorf("unsupported command: %v", err)
	}
	if got := srv.Commands(); !reflect.DeepEqual(got, []string{"servers shutdown.return"}) {
		t.Errorf("commands = %v", got)
	}
}

func TestParseSpec(t *testing.T) {
	cases := []struct {
		spec, ups, addr string
		ok              bool
	}{
		{"servers@controller", "servers", "controller:3493", true},
		{"servers@192.0.2.4:3500", "servers", "192.0.2.4:3500", true},
		{"servers", "", "", false},
		{"@controller", "", "", false},
		{"servers@", "", "", false},
	}
	for _, tc := range cases {
		ups, addr, err := nut.ParseSpec(tc.spec)
		if ups != tc.ups || addr != tc.addr || (err == nil) != tc.ok {
			t.Errorf("ParseSpec(%q) = %q, %q, %v", tc.spec, ups, addr, err)
		}
	}
}

func TestDialFailure(t *testing.T) {
	if _, err := nut.Dial(context.Background(), "127.0.0.1:1"); err == nil {
		t.Error("dialling a closed port succeeded")
	}
}
