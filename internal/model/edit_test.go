package model

import (
	"os"
	"strings"
	"testing"
)

func changedLines(t *testing.T, before, after string) []string {
	t.Helper()
	b, a := strings.Split(before, "\n"), strings.Split(after, "\n")
	if len(b) != len(a) {
		t.Fatalf("line count changed from %d to %d:\n%s", len(b), len(a), after)
	}
	var out []string
	for i := range b {
		if b[i] != a[i] {
			out = append(out, a[i])
		}
	}
	return out
}

func TestEditKeepsEverythingElse(t *testing.T) {
	data, err := os.ReadFile(examplePath)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name  string
		path  string
		value any
		want  []string
	}{
		{"same value", "$.sequence.restore.settle_sec", 120, nil},
		{"scalar", "$.sequence.restore.settle_sec", 300, []string{"    settle_sec: 300"}},
		{"scalar inside a flow mapping", "$.sequence.shutdown.trigger.grace_min", 5,
			[]string{"    trigger: {group: ups-servers, event: onbatt, grace_min: 5}"}},
		{"one tier", "$.sequence.shutdown.order[0]", []string{"apps-box", "gpu-box"},
			[]string{"      - [apps-box, gpu-box]"}},
		{"dependencies", "$.nodes.core.depends_on", []string{"nas"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := Edit(data, tc.path, tc.value)
			if err != nil {
				t.Fatal(err)
			}
			got := changedLines(t, string(data), string(out))
			if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Errorf("changed lines = %q, want %q", got, tc.want)
			}
			if _, problems, err := Parse(out); err != nil || len(problems) != 0 {
				t.Errorf("edited file no longer valid: err=%v problems=%v", err, problems)
			}
		})
	}
}

func TestEditErrors(t *testing.T) {
	data, err := os.ReadFile(examplePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"$.sequence.nope", "not a path"} {
		if _, err := Edit(data, path, 1); err == nil {
			t.Errorf("Edit(%q) succeeded", path)
		}
	}
	if _, err := Edit([]byte("nodes: ["), "$.nodes", 1); err == nil {
		t.Error("Edit of broken YAML succeeded")
	}
}
