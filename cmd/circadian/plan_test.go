package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

const exampleFile = "../../examples/two-ups-homelab/circadian.yml"

const wantShutdown = `shutdown
  trigger  ups-servers on battery, after 3 min
  tier 1   gpu-box (sshdocker), apps-box (sshdocker)
  tier 2   core (sshdocker)
  tier 3   nas (truenas)
  then     cut the outlets of ups-servers
`

const wantRestore = `restore
  settle   120 s
  tier 1   nas (autopoweron)
  tier 2   core (autopoweron, then wol)
  tier 3   apps-box (autopoweron, then wol), gpu-box (autopoweron, then wol, jetkvm, smartplug)
`

const wantDrill = `drill: shutdown
  tier 1   gpu-box (sshdocker)
  then     nothing: a drill never commands a UPS

drill: restore
  settle   120 s
  tier 1   gpu-box (autopoweron, then wol, jetkvm, smartplug)
`

const footer = "\nThis is a plan. Nothing was done.\n"

func TestPlan(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"both by default", nil, wantShutdown + "\n" + wantRestore + footer},
		{"shutdown", []string{"shutdown"}, wantShutdown + footer},
		{"restore", []string{"restore"}, wantRestore + footer},
		{"drill of one node", []string{"-only", "gpu-box", "drill"}, wantDrill + footer},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			args := append([]string{"plan", "-f", exampleFile}, tc.args...)
			if code := run(context.Background(), args, &out, &errb); code != 0 {
				t.Fatalf("code = %d, stderr: %s", code, errb.String())
			}
			if out.String() != tc.want {
				t.Errorf("got:\n%s\nwant:\n%s", out.String(), tc.want)
			}
		})
	}
}

func TestPlanErrors(t *testing.T) {
	cases := []struct {
		name   string
		args   []string
		code   int
		stderr string
	}{
		{"unknown kind", []string{"-f", exampleFile, "sideways"}, 2, "want shutdown, restore or drill"},
		{"two kinds", []string{"-f", exampleFile, "shutdown", "restore"}, 2, "unexpected argument"},
		{"unknown node", []string{"-f", exampleFile, "-only", "ghost"}, 1, `"ghost"`},
		{"dependency alone", []string{"-f", exampleFile, "-only", "nas", "shutdown"}, 1, "core depends on nas"},
		{"missing file", []string{"-f", "does-not-exist.yml"}, 2, "does-not-exist.yml"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			if code := run(context.Background(), append([]string{"plan"}, tc.args...), &out, &errb); code != tc.code {
				t.Errorf("code = %d, want %d", code, tc.code)
			}
			if !strings.Contains(errb.String(), tc.stderr) {
				t.Errorf("stderr = %q, want it to contain %q", errb.String(), tc.stderr)
			}
			if out.Len() != 0 {
				t.Errorf("stdout = %q", out.String())
			}
		})
	}
}
