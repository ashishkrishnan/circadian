package secret

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLookup(t *testing.T) {
	t.Setenv("CIRCADIAN_TEST_TOKEN", "s3cret")
	t.Setenv("CIRCADIAN_TEST_EMPTY", "")
	dir := t.TempDir()
	file := filepath.Join(dir, "token")
	empty := filepath.Join(dir, "empty")
	if err := os.WriteFile(file, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(empty, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		in      string
		want    string
		isRef   bool
		wantErr bool
	}{
		{"plain", "plain", false, false},
		{"http://192.0.2.4:9093", "http://192.0.2.4:9093", false, false},
		{"env://CIRCADIAN_TEST_TOKEN", "s3cret", true, false},
		{"env://CIRCADIAN_TEST_MISSING", "", true, true},
		{"env://CIRCADIAN_TEST_EMPTY", "", true, true},
		{"file://" + file, "from-file", true, false},
		{"file://" + empty, "", true, true},
		{"file://" + filepath.Join(dir, "missing"), "", true, true},
	}
	for _, tc := range cases {
		got, isRef, err := Lookup(tc.in)
		if got != tc.want || isRef != tc.isRef || (err != nil) != tc.wantErr {
			t.Errorf("Lookup(%q) = %q, %v, %v", tc.in, got, isRef, err)
		}
	}
}

func TestResolveAndScrub(t *testing.T) {
	t.Setenv("CIRCADIAN_TEST_TOKEN", "s3cret")
	t.Setenv("CIRCADIAN_TEST_LONG", "s3cret-and-more")
	opts := map[string]any{
		"url":     "http://192.0.2.4:9093",
		"timeout": 30,
		"token":   "env://CIRCADIAN_TEST_TOKEN",
		"nested":  map[string]any{"list": []any{"env://CIRCADIAN_TEST_LONG", 1}},
	}
	var s Scrubber
	got, err := s.Resolve(opts)
	if err != nil {
		t.Fatal(err)
	}
	if got["token"] != "s3cret" || got["url"] != "http://192.0.2.4:9093" || got["timeout"] != 30 {
		t.Errorf("resolved = %v", got)
	}
	if got["nested"].(map[string]any)["list"].([]any)[0] != "s3cret-and-more" {
		t.Errorf("nested = %v", got["nested"])
	}
	if opts["token"] != "env://CIRCADIAN_TEST_TOKEN" {
		t.Error("Resolve changed its input")
	}
	text := s.Scrub("POST /hook?t=s3cret failed; retried with s3cret-and-more")
	if strings.Contains(text, "s3cret") || text != "POST /hook?t=*** failed; retried with ***" {
		t.Errorf("scrubbed = %q", text)
	}
}

func TestResolveNamesTheFailingOption(t *testing.T) {
	var s Scrubber
	_, err := s.Resolve(map[string]any{"webhook": "env://CIRCADIAN_TEST_MISSING"})
	if err == nil || !strings.Contains(err.Error(), "webhook") {
		t.Errorf("err = %v", err)
	}
}

func TestZeroScrubberLeavesTextAlone(t *testing.T) {
	var s Scrubber
	if got := s.Scrub("nothing to hide"); got != "nothing to hide" {
		t.Errorf("got %q", got)
	}
}
