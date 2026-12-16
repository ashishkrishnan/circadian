package model

import (
	"fmt"
	"strings"
	"testing"
)

const examplePath = "../../examples/two-ups-homelab/circadian.yml"

func TestExampleIsValid(t *testing.T) {
	m, problems, err := LoadFile(examplePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 0 {
		t.Fatalf("problems: %v", problems)
	}
	if got := len(m.Nodes); got != 4 {
		t.Errorf("nodes = %d, want 4", got)
	}
	gpu := m.Nodes["gpu-box"]
	if gpu.Shutdown.Adapter != "sshdocker" || len(gpu.Shutdown.Options) != 1 || fmt.Sprint(gpu.Shutdown.Options["docker_stop_timeout"]) != "120" {
		t.Errorf("gpu-box shutdown = %+v", gpu.Shutdown)
	}
	if len(gpu.Wake) != 4 || gpu.Wake[1].Options["mac"] != "02:00:00:00:00:18" {
		t.Errorf("gpu-box wake = %+v", gpu.Wake)
	}
	if !m.Sequence.Restore.Order.FromDependsOn {
		t.Error("restore order should be from_depends_on")
	}
	if !m.PowerGroups["ups-servers"].CanCutOutlets {
		t.Error("ups-servers should be able to cut outlets")
	}
}

const minimal = `power_groups:
  ups: {can_cut_outlets: true}
nodes:
  app:
    address: 192.0.2.10
    power_group: ups
    depends_on: [nas]
  nas:
    address: 192.0.2.80
    power_group: ups
sequence:
  shutdown:
    order:
      - [app]
      - [nas]
    then: cut_outlets
  restore:
    order: from_depends_on
`

func TestMinimalIsValid(t *testing.T) {
	if _, problems, err := Parse([]byte(minimal)); err != nil || len(problems) != 0 {
		t.Fatalf("err=%v problems=%v", err, problems)
	}
}

func TestProblems(t *testing.T) {
	cases := []struct {
		name     string
		old, new string
		line     int
		path     string
		contains string
	}{
		{"yaml syntax", "nodes:", "nodes: [", 0, "", ""},
		{"unknown top-level key", "sequence:", "extra: 1\nsequence:", 1, "", "extra"},
		{"missing address", "    address: 192.0.2.80\n", "", 8, "nodes.nas", "address"},
		{"bad node name", "  nas:", "  NAS:", 8, "nodes", "NAS"},
		{"bad then", "then: cut_outlets", "then: explode", 16, "sequence.shutdown.then", ""},
		{"restore order keyword", "order: from_depends_on", "order: alphabetical", 18, "sequence.restore.order", ""},
		{"unknown power group", "    power_group: ups\n    depends_on", "    power_group: nope\n    depends_on", 6, "nodes.app.power_group", `"nope"`},
		{"unknown dependency", "depends_on: [nas]", "depends_on: [nas, ghost]", 7, "nodes.app.depends_on[1]", `"ghost"`},
		{"self dependency", "depends_on: [nas]", "depends_on: [app]", 7, "nodes.app.depends_on[0]", "itself"},
		{"unknown node in order", "- [nas]", "- [nas, ghost]", 15, "sequence.shutdown.order[1][1]", `"ghost"`},
		{"node twice in order", "- [nas]", "- [nas]\n      - [app]", 16, "sequence.shutdown.order[2][0]", "more than once"},
		{"dependency shut down first", "      - [app]\n      - [nas]", "      - [nas]\n      - [app]", 15, "sequence.shutdown.order[1][0]", "earlier tier"},
		{"dependency in same tier", "      - [app]\n      - [nas]", "      - [app, nas]", 14, "sequence.shutdown.order[0][0]", "earlier tier"},
		{"restore before dependency", "order: from_depends_on", "order: [[app], [nas]]", 18, "sequence.restore.order[0][0]", "later tier"},
		{"cut without a capable group", "{can_cut_outlets: true}", "{}", 16, "sequence.shutdown.then", "can_cut_outlets"},
		{"unknown trigger group", "    order:\n      - [app]", "    trigger: {group: nope, event: onbatt}\n    order:\n      - [app]", 13, "sequence.shutdown.trigger.group", `"nope"`},
		{"query without prometheus", "address: 192.0.2.10", "address: 192.0.2.10\n    watts_query: up", 6, "nodes.app.watts_query", "observe.prometheus"},
		{"unknown controller group", "sequence:", "controller: {power_group: nope}\nsequence:", 11, "controller.power_group", `"nope"`},
		{"timer follows nothing", "{can_cut_outlets: true}", "{can_cut_outlets: true, sense: {adapter: timer, follows: nope, runtime_min: 5}}", 2, "power_groups.ups.sense.follows", `"nope"`},
		{"timer follows itself", "{can_cut_outlets: true}", "{can_cut_outlets: true, sense: {adapter: timer, follows: ups, runtime_min: 5}}", 2, "power_groups.ups.sense.follows", "itself"},
		{"unknown device", "    power_group: ups\n    depends_on", "    wake: [{adapter: jetkvm, device: kvm}]\n    power_group: ups\n    depends_on", 6, "nodes.app.wake[0].device", `"kvm"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(minimal, tc.old) {
				t.Fatalf("test bug: %q not in minimal", tc.old)
			}
			m, problems, err := Parse([]byte(strings.Replace(minimal, tc.old, tc.new, 1)))
			if err != nil {
				t.Fatal(err)
			}
			if m != nil || !HasErrors(problems) {
				t.Fatalf("want errors, got model=%v problems=%v", m != nil, problems)
			}
			for _, p := range problems {
				if p.Severity == Error && p.Path == tc.path && strings.Contains(p.Message, tc.contains) &&
					(tc.line == 0 || p.Line == tc.line) {
					return
				}
			}
			t.Errorf("no error at line %d path %q containing %q; got:\n%v", tc.line, tc.path, tc.contains, problems)
		})
	}
}

func TestCycle(t *testing.T) {
	src := strings.Replace(minimal, "    power_group: ups\nsequence", "    power_group: ups\n    depends_on: [app]\nsequence", 1)
	_, problems, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	var cycles []Problem
	for _, p := range problems {
		if strings.Contains(p.Message, "dependency cycle") {
			cycles = append(cycles, p)
		}
	}
	if len(cycles) != 1 {
		t.Fatalf("want one cycle report, got %v", problems)
	}
	if got := cycles[0]; got.Line != 11 || !strings.Contains(got.Message, "app → nas → app") {
		t.Errorf("cycle = %v", got)
	}
}

func TestUnplacedNodeIsAWarning(t *testing.T) {
	src := strings.Replace(minimal, "      - [nas]\n", "", 1)
	m, problems, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if m == nil || len(problems) != 1 || problems[0].Severity != Warning || problems[0].Path != "nodes.nas" {
		t.Fatalf("model=%v problems=%v", m != nil, problems)
	}
}

func TestEmptyFile(t *testing.T) {
	_, problems, err := Parse(nil)
	if err != nil || !HasErrors(problems) {
		t.Fatalf("err=%v problems=%v", err, problems)
	}
}

func TestDuplicateKey(t *testing.T) {
	src := strings.Replace(minimal, "  nas:\n    address: 192.0.2.80", "  app:\n    address: 192.0.2.80", 1)
	_, problems, err := Parse([]byte(src))
	if err != nil || !HasErrors(problems) {
		t.Fatalf("err=%v problems=%v", err, problems)
	}
}
