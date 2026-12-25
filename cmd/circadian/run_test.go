package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"circadian/internal/adapter"
	"circadian/internal/adapter/fake"
	"circadian/internal/model"
	"circadian/internal/notify"
	"circadian/internal/sequencer"
)

type inbox struct {
	mu     sync.Mutex
	events []notify.Event
}

func (i *inbox) Notify(_ context.Context, _ map[string]any, e notify.Event) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.events = append(i.events, e)
	return nil
}

type bench struct {
	file    string
	journal string
	lab     *fake.Lab
	inbox   *inbox
}

func newBench(t *testing.T, start adapter.State) *bench {
	t.Helper()
	t.Setenv("TRUENAS_API_KEY", "example-key")
	t.Setenv("JETKVM_PASSWORD", "example-password")
	t.Setenv("NUT_PASSWORD", "example-password")
	t.Setenv("SLACK_WEBHOOK", "http://192.0.2.9/hook")
	data, err := os.ReadFile(exampleFile)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	b := &bench{
		file:    filepath.Join(dir, "circadian.yml"),
		journal: filepath.Join(dir, ".circadian", "journal.jsonl"),
		inbox:   &inbox{},
	}
	if err := os.WriteFile(b.file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	m, _, err := model.LoadFile(b.file)
	if err != nil || m == nil {
		t.Fatal(err)
	}
	b.lab = fake.NewLab(m, start)

	oldRegistry, oldNotifiers, oldOptions := newRegistry, newNotifiers, runOptions
	t.Cleanup(func() { newRegistry, newNotifiers, runOptions = oldRegistry, oldNotifiers, oldOptions })
	newRegistry = func() adapter.Registry {
		return b.lab.Registry(
			[]string{"sshdocker", "truenas"},
			[]string{"autopoweron", "wol", "jetkvm", "smartplug"},
			[]string{"nut"},
		)
	}
	newNotifiers = func() map[string]notify.Notifier {
		return map[string]notify.Notifier{"slack": b.inbox}
	}
	runOptions = sequencer.Options{
		ShutdownTimeout: 40 * time.Millisecond,
		WakeTimeout:     40 * time.Millisecond,
		PollInterval:    time.Millisecond,
		Sleep:           func(context.Context, time.Duration) error { return nil },
	}
	return b
}

func (b *bench) run(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	full := append([]string{args[0], "-f", b.file}, args[1:]...)
	code := run(context.Background(), full, &out, &errb)
	return code, out.String(), errb.String()
}

func TestDrillOfOneNode(t *testing.T) {
	b := newBench(t, adapter.Up)
	code, out, errOut := b.run("drill", "-only", "gpu-box")
	if code != 0 {
		t.Fatalf("code = %d\n%s\n%s", code, out, errOut)
	}
	if got := b.lab.Calls(); !reflect.DeepEqual(got, []string{"shutdown gpu-box", "wake gpu-box via autopoweron"}) {
		t.Errorf("calls = %v", got)
	}
	for _, want := range []string{"drill shutdown", "drill restore", "gpu-box      done via sshdocker", "gpu-box      done via autopoweron", "run done"} {
		if !strings.Contains(out, want) {
			t.Errorf("output does not contain %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "cut") {
		t.Errorf("a drill mentioned an outlet cut:\n%s", out)
	}
	var phases []string
	for _, e := range b.inbox.events {
		if !e.Drill || e.Reason != "drill" {
			t.Errorf("event = %+v", e)
		}
		phases = append(phases, e.Kind+" "+e.Phase)
	}
	if want := []string{"shutdown start", "shutdown end", "restore start", "restore end"}; !reflect.DeepEqual(phases, want) {
		t.Errorf("notified %v, want %v", phases, want)
	}
	if strings.Contains(errOut, "alertmanager") == false {
		t.Errorf("an unavailable notifier should be reported: %q", errOut)
	}
}

func TestShutdownThenRestore(t *testing.T) {
	b := newBench(t, adapter.Up)
	code, out, _ := b.run("shutdown", "-reason", "maintenance")
	if code != 0 || !strings.Contains(out, "cut the outlets of ups-servers: done via nut") {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if e := b.inbox.events[0]; e.Reason != "maintenance" || e.Drill {
		t.Errorf("first event = %+v", e)
	}
	code, out, _ = b.run("restore")
	if code != 0 || !strings.Contains(out, "nas          done via autopoweron") {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if b.lab.State("gpu-box") != adapter.Up {
		t.Error("gpu-box is not up")
	}
}

func TestShutdownNeedsAReason(t *testing.T) {
	b := newBench(t, adapter.Up)
	code, _, errOut := b.run("shutdown")
	if code != 2 || !strings.Contains(errOut, "-reason is required") || len(b.lab.Calls()) != 0 {
		t.Errorf("code = %d stderr = %q calls = %v", code, errOut, b.lab.Calls())
	}
}

func TestFailedRunExitsNonZeroAndSaysWhy(t *testing.T) {
	b := newBench(t, adapter.Up)
	b.lab.ShutdownFails = map[string]bool{"core": true}
	code, out, _ := b.run("shutdown", "-reason", "test")
	if code != 1 || !strings.Contains(out, "core         failed: shutdown of core refused") || !strings.Contains(out, "run failed") {
		t.Errorf("code = %d\n%s", code, out)
	}
	last := b.inbox.events[len(b.inbox.events)-1]
	if last.OK || !strings.Contains(last.Summary, "core: failed") || !strings.Contains(last.Summary, "outlets of ups-servers: skipped") {
		t.Errorf("last event = %+v", last)
	}
}

func TestAResumedDrillRestoresWhatItShutDown(t *testing.T) {
	b := newBench(t, adapter.Up)
	if code, out, _ := b.run("drill", "-only", "gpu-box"); code != 0 {
		t.Fatal(out)
	}
	data, err := os.ReadFile(b.journal)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	if err := os.WriteFile(b.journal, bytes.Join(lines[:2], nil), 0o600); err != nil {
		t.Fatal(err)
	}
	b.lab.Set("gpu-box", adapter.Up)
	before := len(b.lab.Calls())
	if code, out, _ := b.run("resume"); code != 0 {
		t.Fatal(out)
	}
	if got := strings.Join(b.lab.Calls()[before:], ","); got != "shutdown gpu-box,wake gpu-box via autopoweron" {
		t.Errorf("calls = %s", got)
	}
}

func TestInterruptedRunMustBeResumedOrAbandoned(t *testing.T) {
	for _, how := range []string{"resume", "abandon"} {
		t.Run(how, func(t *testing.T) {
			b := newBench(t, adapter.Up)
			if code, out, _ := b.run("shutdown", "-reason", "test"); code != 0 {
				t.Fatal(out)
			}
			data, err := os.ReadFile(b.journal)
			if err != nil {
				t.Fatal(err)
			}
			lines := bytes.SplitAfter(data, []byte("\n"))
			if err := os.WriteFile(b.journal, bytes.Join(lines[:5], nil), 0o600); err != nil {
				t.Fatal(err)
			}
			b.lab.Set("core", adapter.Up)
			b.lab.Set("nas", adapter.Up)

			code, _, errOut := b.run("restore")
			if code != 1 || !strings.Contains(errOut, "did not finish") {
				t.Fatalf("code = %d stderr = %q", code, errOut)
			}
			before := len(b.lab.Calls())
			if how == "resume" {
				code, out, _ := b.run("resume")
				if code != 0 || !strings.Contains(out, "resuming") {
					t.Fatalf("code = %d\n%s", code, out)
				}
				if got := b.lab.Calls()[before:]; !reflect.DeepEqual(got, []string{"shutdown core", "shutdown nas", "cut ups-servers"}) {
					t.Errorf("calls = %v", got)
				}
			} else {
				code, out, _ := b.run("resume", "-abandon")
				if code != 0 || !strings.Contains(out, "abandoned") || len(b.lab.Calls()) != before {
					t.Fatalf("code = %d\n%s", code, out)
				}
			}
			if code, out, _ := b.run("resume"); code != 0 || !strings.Contains(out, "Nothing to resume") {
				t.Errorf("code = %d\n%s", code, out)
			}
		})
	}
}

func TestRunCommandErrors(t *testing.T) {
	b := newBench(t, adapter.Up)
	cases := []struct {
		args   []string
		code   int
		stderr string
	}{
		{[]string{"drill", "-only", "ghost"}, 1, `"ghost"`},
		{[]string{"drill", "-only", "nas"}, 1, "core depends on nas"},
		{[]string{"restore", "extra"}, 2, "unexpected argument"},
	}
	for _, tc := range cases {
		code, _, errOut := b.run(tc.args...)
		if code != tc.code || !strings.Contains(errOut, tc.stderr) {
			t.Errorf("%v: code = %d stderr = %q", tc.args, code, errOut)
		}
	}
	if len(b.lab.Calls()) != 0 {
		t.Errorf("calls = %v", b.lab.Calls())
	}
}
