package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "bad.yml")
	if err := os.WriteFile(bad, []byte("nodes: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		args   []string
		code   int
		stdout string
		stderr string
	}{
		{"no args", nil, 2, "", "Usage:"},
		{"version", []string{"version"}, 0, "circadian dev", ""},
		{"unknown", []string{"explode"}, 2, "", "unknown command"},
		{"valid example", []string{"validate", "-f", "../../examples/two-ups-homelab/circadian.yml"}, 0, "valid (2 power groups, 4 nodes, 3 devices)", ""},
		{"invalid model", []string{"validate", "-f", bad}, 1, "", "line 1: error"},
		{"missing file", []string{"validate", "-f", "does-not-exist.yml"}, 2, "", "does-not-exist.yml"},
		{"stray argument", []string{"validate", "x"}, 2, "", "unexpected argument"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			if code := run(context.Background(), tc.args, &out, &errb); code != tc.code {
				t.Errorf("code = %d, want %d (stderr: %s)", code, tc.code, errb.String())
			}
			if !strings.Contains(out.String(), tc.stdout) {
				t.Errorf("stdout = %q, want it to contain %q", out.String(), tc.stdout)
			}
			if !strings.Contains(errb.String(), tc.stderr) {
				t.Errorf("stderr = %q, want it to contain %q", errb.String(), tc.stderr)
			}
		})
	}
}
