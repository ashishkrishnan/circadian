package model

import (
	"os"
	"strings"
	"testing"
)

func TestApply(t *testing.T) {
	data, err := os.ReadFile("../../examples/two-ups-homelab/circadian.yml")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name      string
		change    func(m *Model)
		rewritten bool
		contains  []string
		lacks     []string
	}{
		{"nothing", func(*Model) {}, false, []string{string(data)}, nil},
		{"one node", func(m *Model) {
			n := m.Nodes["apps-box"]
			n.Address = "192.0.2.77"
			m.Nodes["apps-box"] = n
		}, false, []string{"address: 192.0.2.77", "# The NAS must be up before this node is woken.", "shutdown: {adapter: truenas",
			"address: 192.0.2.77\n    power_group: ups-servers\n    shutdown: {adapter: sshdocker}\n    wake:\n      - {adapter: autopoweron}"}, []string{"192.0.2.19"}},
		{"one option inside a one-line entry", func(m *Model) {
			m.Nodes["gpu-box"].Shutdown.Options["docker_stop_timeout"] = 90
			n := m.Nodes["nas"]
			n.Watts = 70
			m.Nodes["nas"] = n
		}, false, []string{"shutdown: {adapter: sshdocker, docker_stop_timeout: 90}", "watts: 70", "- {adapter: wol, mac: \"02:00:00:00:00:18\"}"}, nil},
		{"a field added to a node", func(m *Model) {
			n := m.Nodes["core"]
			n.Watts = 40
			m.Nodes["core"] = n
		}, false, []string{"watts: 40", "shutdown: {adapter: truenas"}, nil},
		{"a group option", func(m *Model) {
			m.PowerGroups["ups-servers"].Sense.Options["poll_sec"] = 2
			m.Devices["router"].Options["address"] = "192.0.2.254"
		}, false, []string{"poll_sec: 2", "router: {adapter: ping, address: 192.0.2.254, role: network}", "kvm-gpu: {adapter: jetkvm, address: 192.0.2.22"}, nil},
		{"tiers", func(m *Model) {
			m.Sequence.Shutdown.Order = [][]string{{"gpu-box"}, {"apps-box"}, {"core"}, {"nas"}}
		}, false, []string{"      - [gpu-box]\n      - [apps-box]\n      - [core]\n      - [nas]\n", "# Tiers run in order"}, nil},
		{"explicit restore order", func(m *Model) {
			m.Sequence.Restore.Order = RestoreOrder{Tiers: [][]string{{"nas"}, {"core"}, {"apps-box", "gpu-box"}}}
		}, false, []string{"- [apps-box, gpu-box]"}, []string{"from_depends_on"}},
		{"trigger and settle", func(m *Model) {
			m.Sequence.Shutdown.Trigger.GraceMin = 5
			m.Sequence.Restore.SettleSec = 30
		}, false, []string{"grace_min: 5", "settle_sec: 30", "# Example lab"}, nil},
		{"new node", func(m *Model) {
			m.Nodes["backup"] = Node{Address: "192.0.2.90", PowerGroup: "ups-servers", Shutdown: &Adapter{Adapter: "sshsystemd"}}
			m.Sequence.Shutdown.Order[0] = append(m.Sequence.Shutdown.Order[0], "backup")
		}, false, []string{"backup:", "# The machine circadian runs on."}, nil},
		{"node removed", func(m *Model) {
			delete(m.Nodes, "gpu-box")
			m.Sequence.Shutdown.Order[0] = []string{"apps-box"}
		}, false, []string{"# Things the sequence can use"}, []string{"gpu-box"}},
		{"notify", func(m *Model) { m.Notify = m.Notify[:1] }, false, []string{"slack"}, []string{"alertmanager"}},
		{"controller", func(m *Model) { m.Controller.SelfHalt = false }, false, []string{"power_group: ups-network"}, []string{"self_halt"}},
		{"section removed", func(m *Model) { m.Controller = nil }, true, []string{"ups-network"}, []string{"controller:", "# Example lab"}},
		{"trigger removed", func(m *Model) { m.Sequence.Shutdown.Trigger = nil }, false, []string{"then: cut_outlets"}, []string{"trigger"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want, _, err := Parse(data)
			if err != nil || want == nil {
				t.Fatal(err)
			}
			tc.change(want)
			out, rewritten, problems, err := Apply(data, want)
			if err != nil || HasErrors(problems) {
				t.Fatal(err, problems)
			}
			if rewritten != tc.rewritten {
				t.Errorf("rewritten = %v", rewritten)
			}
			got, problems, err := Parse(out)
			if err != nil || HasErrors(problems) {
				t.Fatalf("the result does not load: %v %v\n%s", err, problems, out)
			}
			if !same(got, want) {
				t.Errorf("the result is a different model:\n%s", out)
			}
			for _, s := range tc.contains {
				if !strings.Contains(string(out), s) {
					t.Errorf("result lacks %q:\n%s", s, out)
				}
			}
			for _, s := range tc.lacks {
				if strings.Contains(string(out), s) {
					t.Errorf("result contains %q:\n%s", s, out)
				}
			}
		})
	}
}

func TestApplyRewritesAFileThatDoesNotLoad(t *testing.T) {
	data, err := os.ReadFile("../../examples/two-ups-homelab/circadian.yml")
	if err != nil {
		t.Fatal(err)
	}
	want, _, _ := Parse(data)
	out, rewritten, problems, err := Apply([]byte("nodes: ["), want)
	if err != nil || HasErrors(problems) || !rewritten {
		t.Fatal(err, problems, rewritten)
	}
	if got, _, _ := Parse(out); got == nil || !same(got, want) {
		t.Errorf("the result is a different model:\n%s", out)
	}
}

func TestApplyRefusesAnInvalidModel(t *testing.T) {
	data, err := os.ReadFile("../../examples/two-ups-homelab/circadian.yml")
	if err != nil {
		t.Fatal(err)
	}
	want, _, _ := Parse(data)
	want.Sequence.Shutdown.Order = [][]string{{"nas"}, {"gpu-box", "apps-box", "core"}}
	out, _, problems, err := Apply(data, want)
	if err != nil || out != nil || !HasErrors(problems) {
		t.Fatalf("out=%q problems=%v err=%v", out, problems, err)
	}
	if !strings.Contains(problems[0].Message, "must shut down in an earlier tier") {
		t.Errorf("problems = %v", problems)
	}
}
