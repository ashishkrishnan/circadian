package ansible

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"circadian/internal/adapter"
)

func TestPlaybookArguments(t *testing.T) {
	var got []string
	a := Adapter{Run: func(_ context.Context, args []string) (string, error) {
		got = args
		return "", nil
	}}
	req := adapter.Request{Node: "tower", Address: "192.0.2.40", Options: map[string]any{
		"playbook": "plays/power.yml", "inventory": "hosts.ini", "extra_vars": map[string]any{"grace": 30},
	}}
	if err := a.Shutdown(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	want := []string{"-i", "hosts.ini", "--limit", "tower",
		"-e", "circadian_action=shutdown", "-e", "circadian_address=192.0.2.40", "-e", "circadian_node=tower", "-e", "grace=30",
		"--", "plays/power.yml"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("args = %q\nwant   %q", got, want)
	}

	req.Options = map[string]any{"playbook": "wake.yml", "limit": "rack-a"}
	if err := a.Wake(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	want = []string{"--limit", "rack-a", "-e", "circadian_action=wake", "-e", "circadian_address=192.0.2.40", "-e", "circadian_node=tower", "--", "wake.yml"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("args = %q\nwant   %q", got, want)
	}
}

func TestFailures(t *testing.T) {
	ran := false
	a := Adapter{Run: func(context.Context, []string) (string, error) {
		ran = true
		return "PLAY [all]\nfatal: [tower]: UNREACHABLE!\n", errors.New("exit status 4")
	}}
	err := a.Shutdown(context.Background(), adapter.Request{Node: "tower", Options: map[string]any{"playbook": "p.yml"}})
	if err == nil || !strings.Contains(err.Error(), "UNREACHABLE") || !strings.Contains(err.Error(), "exit status 4") {
		t.Errorf("err = %v", err)
	}
	ran = false
	for _, opts := range []map[string]any{{}, {"playbook": "--version"}, {"playbook": "p.yml", "extra_vars": "x=1"}} {
		if err := a.Shutdown(context.Background(), adapter.Request{Node: "tower", Options: opts}); err == nil {
			t.Errorf("%v accepted", opts)
		}
	}
	if ran {
		t.Error("ansible ran for a bad request")
	}
}
