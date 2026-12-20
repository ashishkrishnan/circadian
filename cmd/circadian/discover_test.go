package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"circadian/internal/discover"
	"circadian/internal/model"
)

func TestDiscover(t *testing.T) {
	oldScan := scanNetwork
	t.Cleanup(func() { scanNetwork = oldScan })
	scanNetwork = func(_ context.Context, network string, m *model.Model) ([]discover.Candidate, error) {
		switch network {
		case "empty":
			return nil, nil
		case "bad":
			return nil, errors.New("not a network")
		}
		known := ""
		if m != nil {
			known = "node nas"
		}
		return []discover.Candidate{
			{Address: "192.0.2.80", Kind: "truenas", Name: "nas.example.org", Known: known, As: "node", Key: "nas", Evidence: []string{"443: TrueNAS"}},
			{Address: "192.0.2.90", Kind: "linux", MAC: "02:00:00:00:00:90", As: "node", Key: "host-192-0-2-90"},
		}, nil
	}
	var out, errb bytes.Buffer
	if code := run(context.Background(), []string{"discover", "-f", exampleFile, "192.0.2.0/24"}, &out, &errb); code != 0 {
		t.Fatalf("code = %d %s", code, errb.String())
	}
	for _, want := range []string{
		"192.0.2.80      truenas        nas.example.org  (already in the model as node nas)",
		"    443: TrueNAS",
		"192.0.2.90      linux          02:00:00:00:00:90",
		`could be added as node "host-192-0-2-90"`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), `could be added as node "nas"`) {
		t.Error("a known machine was proposed")
	}
	out.Reset()
	if code := run(context.Background(), []string{"discover", "empty"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "Nothing answered") {
		t.Errorf("empty scan: %d %q", code, out.String())
	}
	if code := run(context.Background(), []string{"discover", "bad"}, &out, &errb); code != 2 {
		t.Errorf("bad network: %d", code)
	}
	if code := run(context.Background(), []string{"discover"}, &out, &errb); code != 2 {
		t.Errorf("no network: %d", code)
	}
}
