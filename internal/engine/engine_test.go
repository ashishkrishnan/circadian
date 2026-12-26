package engine

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"circadian/internal/adapter"
	"circadian/internal/adapter/fake"
	"circadian/internal/model"
	"circadian/internal/notify"
	"circadian/internal/nut/nuttest"
	"circadian/internal/sequencer"
	"circadian/internal/trigger"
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
	t      *testing.T
	engine *Engine
	file   string
	lab    *fake.Lab
	ups    *nuttest.Server
	inbox  *inbox
}

func newBench(t *testing.T) *bench {
	t.Helper()
	for _, name := range []string{"TRUENAS_API_KEY", "JETKVM_PASSWORD", "NUT_PASSWORD"} {
		t.Setenv(name, "example")
	}
	t.Setenv("SLACK_WEBHOOK", "http://192.0.2.9/hook")
	data, err := os.ReadFile("../../examples/two-ups-homelab/circadian.yml")
	if err != nil {
		t.Fatal(err)
	}
	ups := nuttest.Start(t)
	ups.Set("servers", "ups.status", "OL")
	text := string(data)
	for old, new := range map[string]string{
		"ups: servers@192.0.2.2":        "ups: servers@" + ups.Addr + "\n      poll_sec: 0.005",
		"broker: mqtt://192.0.2.2:1883": "broker: mqtt://127.0.0.1:1",
		"grace_min: 3":                  "grace_min: 0.0005",
	} {
		if !strings.Contains(text, old) {
			t.Fatalf("the example no longer contains %q", old)
		}
		text = strings.Replace(text, old, new, 1)
	}
	b := &bench{t: t, file: filepath.Join(t.TempDir(), "circadian.yml"), ups: ups, inbox: &inbox{}}
	if err := os.WriteFile(b.file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	m, _, err := model.LoadFile(b.file)
	if err != nil || m == nil {
		t.Fatal(err)
	}
	b.lab = fake.NewLab(m, adapter.Up)
	b.open()
	return b
}

func (b *bench) open() {
	b.t.Helper()
	e, err := Open(Config{
		File: b.file,
		Registry: func() adapter.Registry {
			return b.lab.Registry(
				[]string{"sshdocker", "truenas", "sshsystemd"},
				[]string{"autopoweron", "wol", "jetkvm", "smartplug"},
				[]string{"nut"},
			)
		},
		Notifiers: func() map[string]notify.Notifier { return map[string]notify.Notifier{"slack": b.inbox} },
		Options: sequencer.Options{
			ShutdownTimeout: time.Second,
			WakeTimeout:     time.Second,
			PollInterval:    time.Millisecond,
			Sleep:           func(context.Context, time.Duration) error { return nil },
		},
		Halt:       func(context.Context) error { return nil },
		Tick:       time.Millisecond,
		ProbeEvery: 5 * time.Millisecond,
		WatchEvery: 5 * time.Millisecond,
	})
	if err != nil {
		b.t.Fatal(err)
	}
	b.engine = e
	b.t.Cleanup(e.Close)
}

func (b *bench) run() (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = b.engine.Run(ctx)
		close(done)
	}()
	stop = func() {
		cancel()
		<-done
	}
	b.t.Cleanup(stop)
	return stop
}

func (b *bench) wait(what string, ok func() bool) {
	b.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	b.t.Fatalf("never saw %s; calls=%v logs=%v", what, b.lab.Calls(), b.engine.Logs())
}

func (b *bench) idle() bool { return b.engine.Snapshot().Current == nil }

func (b *bench) ended() []string {
	var out []string
	for _, rec := range b.engine.Records() {
		if rec.Event == sequencer.EventRunEnd {
			kind, _, _ := strings.Cut(rec.Run[strings.LastIndex(rec.Run, "-")+1:], ".")
			out = append(out, kind+" "+string(rec.Outcome)+" "+rec.Error)
		}
	}
	return out
}

func TestDrillRunsOneAtATimeAndPublishesRecords(t *testing.T) {
	b := newBench(t)
	b.lab.Hold = make(chan struct{})
	events, cancel := b.engine.Subscribe()
	defer cancel()

	if err := b.engine.Start(Request{Kind: "drill", Only: []string{"gpu-box"}, Actor: "ada"}); err != nil {
		t.Fatal(err)
	}
	if err := b.engine.Start(Request{Kind: "restore"}); !errors.Is(err, ErrBusy) {
		t.Errorf("second run: %v", err)
	}
	if c := b.engine.Snapshot().Current; c == nil || c.Kind != "drill" || c.Actor != "ada" || c.Reason != "drill" {
		t.Errorf("current = %+v", c)
	}
	close(b.lab.Hold)
	b.wait("the drill to end", b.idle)
	if got := b.ended(); len(got) != 2 || got[0] != "shutdown done " || got[1] != "restore done " {
		t.Errorf("runs = %q", got)
	}
	if got := strings.Join(b.lab.Calls(), ","); got != "shutdown gpu-box,wake gpu-box via autopoweron" {
		t.Errorf("calls = %s", got)
	}
	records := 0
	for len(events) > 0 {
		if ev := <-events; ev.Record != nil {
			records++
		}
	}
	if records != len(b.engine.Records()) {
		t.Errorf("%d records published, %d in the journal", records, len(b.engine.Records()))
	}
	if n := len(b.inbox.events); n != 4 {
		t.Errorf("%d notifications", n)
	}
}

func TestStartRefusesBadRequests(t *testing.T) {
	b := newBench(t)
	for _, req := range []Request{
		{Kind: "sideways"},
		{Kind: "shutdown"},
		{Kind: "drill", Only: []string{"ghost"}},
		{Kind: "shutdown", Reason: "test", Only: []string{"nas"}},
	} {
		if err := b.engine.Start(req); err == nil || errors.Is(err, ErrBusy) {
			t.Errorf("%+v: %v", req, err)
		}
	}
	if len(b.lab.Calls()) != 0 || !b.idle() {
		t.Errorf("calls = %v", b.lab.Calls())
	}
}

func TestPowerFailureShutsDownAndMainsRestores(t *testing.T) {
	b := newBench(t)
	b.run()
	b.wait("the UPS to read online", func() bool { return b.engine.Snapshot().Groups["ups-servers"].Mains == "online" })
	b.wait("the nodes to be probed", func() bool { return b.engine.Snapshot().Nodes["nas"].State == adapter.Up })

	b.ups.Set("servers", "ups.status", "OB")
	b.wait("the shutdown", func() bool { return len(b.ended()) == 1 && b.idle() })
	snap := b.engine.Snapshot()
	if snap.Phase != trigger.Down || snap.Nodes["nas"].State != adapter.Down {
		t.Errorf("phase=%s nas=%+v", snap.Phase, snap.Nodes["nas"])
	}
	if !strings.Contains(strings.Join(b.lab.Calls(), ","), "cut ups-servers") {
		t.Errorf("calls = %v", b.lab.Calls())
	}

	b.ups.Set("servers", "ups.status", "OL")
	b.wait("the restore", func() bool { return len(b.ended()) == 2 && b.idle() })
	b.wait("idle phase", func() bool { return b.engine.Snapshot().Phase == trigger.Idle })
	if got := b.ended(); got[0] != "shutdown done " || got[1] != "restore done " {
		t.Errorf("runs = %q", got)
	}
}

func TestAPowerChangeIsAnnounced(t *testing.T) {
	b := newBench(t)
	b.run()
	b.wait("the UPS to read online", func() bool { return b.engine.Snapshot().Groups["ups-servers"].Mains == "online" })
	events, cancel := b.engine.Subscribe()
	defer cancel()

	b.ups.Set("servers", "ups.status", "OB")
	deadline := time.After(10 * time.Second)
	said := false
	for {
		select {
		case ev := <-events:
			switch {
			case said:
				if ev.Record != nil || ev.Log != nil {
					t.Errorf("after the reading came %+v, not a state event", ev)
				}
				return
			case ev.Log != nil && ev.Log.Text == "ups-servers: on_battery":
				said = true
			}
		case <-deadline:
			t.Fatalf("no reading; logs=%v", b.engine.Logs())
		}
	}
}

func TestPowerFailureInterruptsADrill(t *testing.T) {
	b := newBench(t)
	b.run()
	b.wait("the UPS to read online", func() bool { return b.engine.Snapshot().Groups["ups-servers"].Mains == "online" })
	b.lab.ShutdownIgnored = map[string]bool{"gpu-box": true}
	if err := b.engine.Start(Request{Kind: "drill", Only: []string{"gpu-box"}}); err != nil {
		t.Fatal(err)
	}
	b.wait("the drill to start", func() bool { return len(b.lab.Calls()) == 1 })
	b.lab.ShutdownIgnored = nil

	b.ups.Set("servers", "ups.status", "OB")
	b.wait("the power shutdown", func() bool { return len(b.ended()) == 2 && b.idle() })
	got := b.ended()
	if !strings.HasPrefix(got[0], "shutdown failed") || got[1] != "shutdown done " {
		t.Errorf("runs = %q", got)
	}
	if b.engine.Snapshot().Phase != trigger.Down {
		t.Errorf("phase = %s", b.engine.Snapshot().Phase)
	}
}

func TestARunCutShortByACrashIsContinuedOnStart(t *testing.T) {
	b := newBench(t)
	if err := b.engine.Start(Request{Kind: "shutdown", Reason: "moving the rack"}); err != nil {
		t.Fatal(err)
	}
	b.wait("the run to end", func() bool { return len(b.ended()) == 1 && b.idle() })
	b.engine.Close()

	journal := filepath.Join(filepath.Dir(b.file), ".circadian", "journal.jsonl")
	data, err := os.ReadFile(journal)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	if err := os.WriteFile(journal, bytes.Join(lines[:5], nil), 0o600); err != nil {
		t.Fatal(err)
	}
	b.lab.Set("core", adapter.Up)
	b.lab.Set("nas", adapter.Up)
	before := len(b.lab.Calls())

	b.open()
	if len(b.ended()) != 0 {
		t.Fatalf("the journal still shows the run as ended: %q", b.ended())
	}
	b.run()
	b.wait("the run to end", func() bool { return len(b.ended()) == 1 && b.idle() })
	if got := b.ended(); got[0] != "shutdown done " {
		t.Errorf("runs = %q", got)
	}
	if got := strings.Join(b.lab.Calls()[before:], ","); got != "shutdown core,shutdown nas,cut ups-servers" {
		t.Errorf("calls after the restart = %s", got)
	}
}

func TestADrillCutShortByACrashStillRestores(t *testing.T) {
	b := newBench(t)
	if err := b.engine.Start(Request{Kind: "drill", Only: []string{"gpu-box"}}); err != nil {
		t.Fatal(err)
	}
	b.wait("the drill to end", func() bool { return len(b.ended()) == 2 && b.idle() })
	b.engine.Close()

	journal := filepath.Join(filepath.Dir(b.file), ".circadian", "journal.jsonl")
	data, err := os.ReadFile(journal)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	if err := os.WriteFile(journal, bytes.Join(lines[:2], nil), 0o600); err != nil {
		t.Fatal(err)
	}
	b.lab.Set("gpu-box", adapter.Up)
	before := len(b.lab.Calls())

	b.open()
	b.run()
	b.wait("both halves to end", func() bool { return len(b.ended()) == 2 && b.idle() })
	if got := strings.Join(b.lab.Calls()[before:], ","); got != "shutdown gpu-box,wake gpu-box via autopoweron" {
		t.Errorf("calls after the restart = %s", got)
	}
}

func TestSave(t *testing.T) {
	b := newBench(t)
	dir := filepath.Dir(b.file)
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Skipf("git is not usable: %s", out)
	}
	before := b.engine.Snapshot().Source

	res, err := b.engine.Save([]byte(strings.Replace(before, "depends_on: [nas]", "depends_on: [ghost]", 1)), "ada", "")
	if err != nil || res.Saved || !model.HasErrors(res.Problems) {
		t.Fatalf("invalid save: %+v %v", res, err)
	}
	if b.engine.Snapshot().Source != before {
		t.Error("an invalid file was loaded")
	}

	res, err = b.engine.Save([]byte(strings.Replace(before, "settle_sec: 120", "settle_sec: 45", 1)), "ada", "shorter settle")
	if err != nil || !res.Saved || !res.Committed || res.GitError != "" {
		t.Fatalf("save: %+v %v", res, err)
	}
	if b.engine.Model().Sequence.Restore.SettleSec != 45 {
		t.Error("the saved model is not in use")
	}
	log, _ := exec.Command("git", "-C", dir, "log", "--format=%an|%s").CombinedOutput()
	if strings.TrimSpace(string(log)) != "ada|shorter settle" {
		t.Errorf("git log = %q", log)
	}
	tracked, _ := exec.Command("git", "-C", dir, "ls-files").CombinedOutput()
	if strings.TrimSpace(string(tracked)) != "circadian.yml" {
		t.Errorf("tracked files = %q", tracked)
	}

	res, err = b.engine.Save([]byte(b.engine.Snapshot().Source), "ada", "")
	if err != nil || !res.Saved || res.Committed || res.GitError != "" {
		t.Errorf("saving the same file again: %+v %v", res, err)
	}
}

func TestSaveModelKeepsComments(t *testing.T) {
	b := newBench(t)
	doc := b.engine.Snapshot().Model.(map[string]any)
	doc["sequence"].(map[string]any)["restore"].(map[string]any)["settle_sec"] = 30
	res, err := b.engine.SaveModel(doc, "ada", "")
	if err != nil || !res.Saved || res.Rewritten || res.Committed {
		t.Fatalf("save: %+v %v", res, err)
	}
	source := b.engine.Snapshot().Source
	if !strings.Contains(source, "settle_sec: 30") || !strings.Contains(source, "# Wake methods are tried in order") {
		t.Errorf("source:\n%s", source)
	}

	doc["nodes"].(map[string]any)["nas"].(map[string]any)["power_group"] = "ghost"
	res, err = b.engine.SaveModel(doc, "ada", "")
	if err != nil || res.Saved || !model.HasErrors(res.Problems) || res.Problems[0].Path != "nodes.nas.power_group" {
		t.Errorf("invalid model: %+v %v", res, err)
	}
}

func TestABrokenFileCanBeOpenedAndFixed(t *testing.T) {
	b := newBench(t)
	good := b.engine.Snapshot().Source
	b.engine.Close()
	if err := os.WriteFile(b.file, []byte("nodes: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	b.open()
	snap := b.engine.Snapshot()
	if snap.Valid || len(snap.Problems) == 0 {
		t.Fatalf("snapshot = %+v", snap)
	}
	if err := b.engine.Start(Request{Kind: "restore"}); !errors.Is(err, ErrNoModel) {
		t.Errorf("start: %v", err)
	}
	b.run()
	if res, err := b.engine.Save([]byte(good), "ada", ""); err != nil || !res.Saved {
		t.Fatalf("save: %+v %v", res, err)
	}
	b.wait("sensing to start", func() bool { return b.engine.Snapshot().Groups["ups-servers"].Mains == "online" })
}

func TestAFileChangedOnDiskIsLoaded(t *testing.T) {
	b := newBench(t)
	b.run()
	source := b.engine.Snapshot().Source
	time.Sleep(20 * time.Millisecond)
	if err := os.WriteFile(b.file, []byte(strings.Replace(source, "settle_sec: 120", "settle_sec: 7", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	b.wait("the new file", func() bool { return b.engine.Model().Sequence.Restore.SettleSec == 7 })
}

func TestAMissingSecretTurnsSensingOffAndSaysSo(t *testing.T) {
	b := newBench(t)
	if err := os.Unsetenv("NUT_PASSWORD"); err != nil {
		t.Fatal(err)
	}
	b.run()
	b.wait("the reason", func() bool { return strings.Contains(b.engine.Snapshot().Sensing, "NUT_PASSWORD is not set") })
	if got := b.engine.Snapshot().Groups; len(got) != 0 {
		t.Errorf("groups = %v", got)
	}
	t.Setenv("NUT_PASSWORD", "example")
	source := b.engine.Snapshot().Source
	if _, err := b.engine.Save([]byte(strings.Replace(source, "settle_sec: 120", "settle_sec: 60", 1)), "ada", ""); err != nil {
		t.Fatal(err)
	}
	b.wait("sensing to start", func() bool {
		s := b.engine.Snapshot()
		return s.Sensing == "" && s.Groups["ups-servers"].Mains == "online"
	})
}
