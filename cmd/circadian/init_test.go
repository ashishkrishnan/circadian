package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"circadian/internal/discover"
	"circadian/internal/model"
)

func runInit(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var out, errs bytes.Buffer
	code := run(context.Background(), append([]string{"init"}, args...), &out, &errs)
	return out.String(), errs.String(), code
}

func TestInitWritesAFileThatValidates(t *testing.T) {
	file := filepath.Join(t.TempDir(), "circadian.yml")
	out, errs, code := runInit(t, "-f", file)
	if code != 0 {
		t.Fatal(errs)
	}
	m, problems, err := model.LoadFile(file)
	if err != nil || model.HasErrors(problems) || len(m.PowerGroups) != 1 {
		t.Fatalf("model = %+v, %v, %v", m, problems, err)
	}
	if !strings.Contains(out, "no UPS was found") {
		t.Errorf("out = %s", out)
	}
}

func TestInitBuildsTheModelFromAScan(t *testing.T) {
	old := scanNetwork
	t.Cleanup(func() { scanNetwork = old })
	scanNetwork = func(context.Context, string, *model.Model) ([]discover.Candidate, error) {
		linux := func(addr string) map[string]any {
			return map[string]any{"address": addr, "shutdown": map[string]any{"adapter": "sshsystemd"}, "ready": []any{map[string]any{"tcp": 22}}}
		}
		return []discover.Candidate{
			{As: "node", Key: "tower", Suggest: linux("192.0.2.5")},
			{As: "node", Key: "tower", Suggest: linux("192.0.2.6")},
			{As: "device", Key: "kvm", Note: "needs the local password in JETKVM_PASSWORD",
				Suggest: map[string]any{"adapter": "jetkvm", "address": "192.0.2.22", "password": "env://JETKVM_PASSWORD"}},
			{As: "power_group", Key: "ups-servers", Suggest: map[string]any{"sense": map[string]any{"adapter": "nut", "ups": "servers@192.0.2.2"}}},
			{Kind: "unknown", Address: "192.0.2.9"},
		}, nil
	}
	file := filepath.Join(t.TempDir(), "circadian.yml")
	out, errs, code := runInit(t, "-f", file, "192.0.2.0/24")
	if code != 0 {
		t.Fatal(errs)
	}
	m, problems, err := model.LoadFile(file)
	if err != nil || model.HasErrors(problems) {
		t.Fatal(problems, err)
	}
	if len(m.Nodes) != 2 || m.Nodes["tower-2"].PowerGroup != "ups-servers" || m.Devices["kvm"].Adapter != "jetkvm" {
		t.Errorf("model = %+v", m)
	}
	if got := m.Sequence.Shutdown.Order; len(got) != 1 || len(got[0]) != 2 {
		t.Errorf("order = %v", got)
	}
	if !strings.Contains(out, "kvm needs the local password") {
		t.Errorf("out = %s", out)
	}
}

func TestInitLeavesAnExistingFileAlone(t *testing.T) {
	file := filepath.Join(t.TempDir(), "circadian.yml")
	if err := os.WriteFile(file, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, errs, code := runInit(t, "-f", file); code != 2 || !strings.Contains(errs, "already exists") {
		t.Errorf("code = %d, %s", code, errs)
	}
	if data, _ := os.ReadFile(file); string(data) != "mine" {
		t.Errorf("file = %s", data)
	}
}
