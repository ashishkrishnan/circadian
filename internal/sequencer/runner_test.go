package sequencer

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"circadian/internal/adapter"
	"circadian/internal/adapter/fake"
	"circadian/internal/model"
)

type rig struct {
	model   *model.Model
	lab     *fake.Lab
	runner  *Runner
	journal string
	slept   []time.Duration
}

func newRig(t *testing.T, start adapter.State) *rig {
	t.Helper()
	t.Setenv("TRUENAS_API_KEY", "example-key")
	t.Setenv("JETKVM_PASSWORD", "example-password")
	t.Setenv("NUT_PASSWORD", "example-password")
	m := exampleModel(t)
	g := &rig{model: m, journal: filepath.Join(t.TempDir(), "journal.jsonl")}
	g.runner = &Runner{
		Model:   m,
		Journal: openJournal(t, g.journal),
		Options: Options{
			ShutdownTimeout: 40 * time.Millisecond,
			WakeTimeout:     40 * time.Millisecond,
			PollInterval:    time.Millisecond,
			Sleep: func(_ context.Context, d time.Duration) error {
				g.slept = append(g.slept, d)
				return nil
			},
		},
	}
	g.useLab(fake.NewLab(m, start))
	return g
}

func (g *rig) useLab(lab *fake.Lab) {
	g.lab = lab
	g.runner.Adapters = lab.Registry(
		[]string{"sshdocker", "truenas"},
		[]string{"autopoweron", "wol", "jetkvm", "smartplug"},
		[]string{"nut"},
	)
}

func (g *rig) run(t *testing.T, kind Kind, opts BuildOptions) Result {
	t.Helper()
	plan, err := Build(g.model, kind, opts)
	if err != nil {
		t.Fatal(err)
	}
	res, err := g.runner.Run(context.Background(), plan, "test")
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func outcomes(res Result) map[string]Outcome {
	out := map[string]Outcome{}
	for node, r := range res.Nodes {
		out[node] = r.Outcome
	}
	return out
}

func sorted(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}

func TestShutdownRunsTiersInOrderThenCutsOutlets(t *testing.T) {
	g := newRig(t, adapter.Up)
	res := g.run(t, Shutdown, BuildOptions{})

	calls := g.lab.Calls()
	if len(calls) != 5 {
		t.Fatalf("calls = %v", calls)
	}
	if got := sorted(calls[:2]); !reflect.DeepEqual(got, []string{"shutdown apps-box", "shutdown gpu-box"}) {
		t.Errorf("first tier = %v", got)
	}
	if got := calls[2:]; !reflect.DeepEqual(got, []string{"shutdown core", "shutdown nas", "cut ups-servers"}) {
		t.Errorf("rest = %v", got)
	}
	if !res.OK || res.Nodes["nas"].Method != "truenas" || res.Cut["ups-servers"].Outcome != Done {
		t.Errorf("result = %+v", res)
	}
	for node := range g.model.Nodes {
		if g.lab.State(node) != adapter.Down {
			t.Errorf("%s is still up", node)
		}
	}
}

func TestNodesInATierRunInParallel(t *testing.T) {
	g := newRig(t, adapter.Up)
	g.lab.Hold = make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		g.run(t, Shutdown, BuildOptions{})
	}()
	deadline := time.Now().Add(5 * time.Second)
	for g.lab.MaxParallel() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	close(g.lab.Hold)
	<-done
	if got := g.lab.MaxParallel(); got != 2 {
		t.Errorf("max parallel = %d, want 2", got)
	}
}

func TestShutdownSkipsANodeThatIsAlreadyDown(t *testing.T) {
	g := newRig(t, adapter.Up)
	g.lab.Set("core", adapter.Down)
	res := g.run(t, Shutdown, BuildOptions{})
	if res.Nodes["core"].Outcome != Skipped || !res.OK {
		t.Errorf("result = %+v", res)
	}
	for _, call := range g.lab.Calls() {
		if call == "shutdown core" {
			t.Error("core was shut down again")
		}
	}
}

func TestShutdownFailures(t *testing.T) {
	cases := []struct {
		name      string
		setup     func(g *rig)
		contains  string
		wantCalls []string
		wantCut   Outcome
	}{
		{"node ignores the shutdown", func(g *rig) {
			g.lab.ShutdownIgnored = map[string]bool{"core": true}
		}, "still up after", []string{"shutdown core", "shutdown nas"}, Skipped},
		{"adapter returns an error", func(g *rig) {
			g.lab.ShutdownFails = map[string]bool{"core": true}
		}, "refused", []string{"shutdown core", "shutdown nas"}, Skipped},
		{"adapter is not available", func(g *rig) {
			delete(g.runner.Adapters.Shutdown, "sshdocker")
			g.model.Nodes["gpu-box"] = withShutdown(g.model.Nodes["gpu-box"], "truenas")
			g.model.Nodes["apps-box"] = withShutdown(g.model.Nodes["apps-box"], "truenas")
		}, `"sshdocker" is not available`, []string{"shutdown nas"}, Skipped},
		{"node has no shutdown adapter", func(g *rig) {
			n := g.model.Nodes["core"]
			n.Shutdown = nil
			g.model.Nodes["core"] = n
		}, "no shutdown adapter", []string{"shutdown nas"}, Skipped},
		{"outlets are cut anyway in a real outage", func(g *rig) {
			g.lab.ShutdownIgnored = map[string]bool{"core": true}
			g.runner.Options.CutWithFailures = true
		}, "still up after", []string{"shutdown core", "shutdown nas", "cut ups-servers"}, Done},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := newRig(t, adapter.Up)
			tc.setup(g)
			res := g.run(t, Shutdown, BuildOptions{})
			core := res.Nodes["core"]
			if res.OK || core.Outcome != Failed || !strings.Contains(core.Error, tc.contains) {
				t.Errorf("ok=%v core=%+v", res.OK, core)
			}
			if res.Nodes["nas"].Outcome != Done {
				t.Errorf("nas = %+v; a failure must not stop later tiers", res.Nodes["nas"])
			}
			if got := g.lab.Calls()[2:]; !reflect.DeepEqual(got, tc.wantCalls) {
				t.Errorf("calls after the first tier = %v, want %v", got, tc.wantCalls)
			}
			if got := res.Cut["ups-servers"].Outcome; got != tc.wantCut {
				t.Errorf("cut = %q, want %q", got, tc.wantCut)
			}
		})
	}
}

func withShutdown(n model.Node, name string) model.Node {
	n.Shutdown = &model.Adapter{Adapter: name}
	return n
}

func TestCutFailureFailsTheRun(t *testing.T) {
	g := newRig(t, adapter.Up)
	g.lab.CutFails = map[string]bool{"ups-servers": true}
	res := g.run(t, Shutdown, BuildOptions{})
	if cut := res.Cut["ups-servers"]; res.OK || cut.Outcome != Failed || !strings.Contains(cut.Error, "refused") {
		t.Errorf("ok=%v cut=%+v", res.OK, cut)
	}
}

func TestRestoreWakesInDependencyOrderAfterSettling(t *testing.T) {
	g := newRig(t, adapter.Down)
	res := g.run(t, Restore, BuildOptions{})

	calls := g.lab.Calls()
	want := []string{"wake nas via autopoweron", "wake core via autopoweron"}
	if len(calls) != 4 || !reflect.DeepEqual(calls[:2], want) {
		t.Fatalf("calls = %v", calls)
	}
	if got := sorted(calls[2:]); !reflect.DeepEqual(got, []string{"wake apps-box via autopoweron", "wake gpu-box via autopoweron"}) {
		t.Errorf("last tier = %v", got)
	}
	if !res.OK || res.Nodes["nas"].Method != "autopoweron" {
		t.Errorf("result = %+v", res)
	}
	if !reflect.DeepEqual(g.slept, []time.Duration{120 * time.Second}) {
		t.Errorf("slept = %v, want one settle of 120s", g.slept)
	}
}

func TestRestoreFallsBackThroughWakeMethods(t *testing.T) {
	cases := []struct {
		name       string
		setup      func(g *rig)
		wantMethod string
		wantCalls  []string
	}{
		{"earlier methods have no effect", func(g *rig) {
			g.lab.WakesWith = map[string]string{"gpu-box": "jetkvm"}
		}, "jetkvm", []string{"wake gpu-box via autopoweron", "wake gpu-box via wol", "wake gpu-box via jetkvm"}},
		{"a method returns an error", func(g *rig) {
			g.lab.WakeFails = map[string]bool{"autopoweron": true}
		}, "wol", []string{"wake gpu-box via autopoweron", "wake gpu-box via wol"}},
		{"a method is not available", func(g *rig) {
			delete(g.runner.Adapters.Wake, "autopoweron")
		}, "wol", []string{"wake gpu-box via wol"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := newRig(t, adapter.Up)
			g.lab.Set("gpu-box", adapter.Down)
			tc.setup(g)
			res := g.run(t, Restore, BuildOptions{})
			if got := res.Nodes["gpu-box"]; got.Outcome != Done || got.Method != tc.wantMethod {
				t.Errorf("gpu-box = %+v, want done via %s", got, tc.wantMethod)
			}
			if got := g.lab.Calls(); !reflect.DeepEqual(got, tc.wantCalls) {
				t.Errorf("calls = %v, want %v", got, tc.wantCalls)
			}
			if !res.OK {
				t.Errorf("nodes already up should be skipped: %v", outcomes(res))
			}
		})
	}
}

func TestRestoreFailsWhenEveryWakeMethodIsExhausted(t *testing.T) {
	g := newRig(t, adapter.Up)
	g.lab.Set("gpu-box", adapter.Down)
	g.lab.WakesWith = map[string]string{"gpu-box": "nothing"}
	res := g.run(t, Restore, BuildOptions{})
	got := res.Nodes["gpu-box"]
	if res.OK || got.Outcome != Failed {
		t.Fatalf("gpu-box = %+v", got)
	}
	for _, method := range []string{"autopoweron", "wol", "jetkvm", "smartplug"} {
		if !strings.Contains(got.Error, method+": not up after") {
			t.Errorf("error %q does not report %s", got.Error, method)
		}
	}
}

func TestRestoreBlocksNodesWhoseDependencyDidNotComeUp(t *testing.T) {
	g := newRig(t, adapter.Down)
	g.lab.WakesWith = map[string]string{"nas": "nothing"}
	res := g.run(t, Restore, BuildOptions{})
	want := map[string]Outcome{"nas": Failed, "core": Blocked, "gpu-box": Blocked, "apps-box": Blocked}
	if got := outcomes(res); !reflect.DeepEqual(got, want) || res.OK {
		t.Errorf("outcomes = %v, want %v", got, want)
	}
	if got := g.lab.Calls(); !reflect.DeepEqual(got, []string{"wake nas via autopoweron"}) {
		t.Errorf("calls = %v", got)
	}
	if !strings.Contains(res.Nodes["core"].Error, "dependency nas") {
		t.Errorf("core error = %q", res.Nodes["core"].Error)
	}
}

func TestRestoreWaitsForANodeWithNoWakeMethod(t *testing.T) {
	g := newRig(t, adapter.Up)
	nas := g.model.Nodes["nas"]
	nas.Wake = nil
	g.model.Nodes["nas"] = nas
	g.lab.Set("nas", adapter.Down)
	g.runner.Options.Observe = func(rec Record) {
		if rec.Node == "nas" && rec.Outcome == Started {
			time.AfterFunc(5*time.Millisecond, func() { g.lab.Set("nas", adapter.Up) })
		}
	}
	res := g.run(t, Restore, BuildOptions{})
	if got := res.Nodes["nas"]; got.Outcome != Done || got.Method != "" || len(g.lab.Calls()) != 0 {
		t.Errorf("nas = %+v calls = %v", got, g.lab.Calls())
	}
	g.runner.Options.Observe = nil

	g.lab.Set("nas", adapter.Down)
	res = g.run(t, Restore, BuildOptions{})
	if got := res.Nodes["nas"]; got.Outcome != Failed || !strings.Contains(got.Error, "no wake method") {
		t.Errorf("nas = %+v", got)
	}
}

func TestTimeoutOption(t *testing.T) {
	cases := []struct {
		name       string
		adapter    *model.Adapter
		configured time.Duration
		want       time.Duration
	}{
		{"fallback", nil, 0, time.Minute},
		{"configured", &model.Adapter{}, 2 * time.Second, 2 * time.Second},
		{"option as decoded from YAML", &model.Adapter{Options: map[string]any{"timeout_sec": uint64(90)}}, 2 * time.Second, 90 * time.Second},
		{"fractional option", &model.Adapter{Options: map[string]any{"timeout_sec": 0.5}}, 0, 500 * time.Millisecond},
		{"zero option is ignored", &model.Adapter{Options: map[string]any{"timeout_sec": 0}}, 0, time.Minute},
		{"non-numeric option is ignored", &model.Adapter{Options: map[string]any{"timeout_sec": "soon"}}, 0, time.Minute},
	}
	for _, tc := range cases {
		if got := timeoutOf(tc.adapter, tc.configured, time.Minute); got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestDrillNeverCutsOutlets(t *testing.T) {
	g := newRig(t, adapter.Up)
	res := g.run(t, Shutdown, BuildOptions{Drill: true})
	if !res.OK || len(res.Cut) != 0 {
		t.Errorf("result = %+v", res)
	}

	g.lab.Set("gpu-box", adapter.Up)
	tampered := Plan{Kind: Shutdown, Drill: true, Tiers: [][]string{{"gpu-box"}}, CutGroups: []string{"ups-servers"}}
	if _, err := g.runner.Run(context.Background(), tampered, "test"); err != nil {
		t.Fatal(err)
	}
	for _, call := range g.lab.Calls() {
		if strings.HasPrefix(call, "cut") {
			t.Errorf("a drill commanded the UPS: %v", g.lab.Calls())
		}
	}
}

func TestDrillOfOneNode(t *testing.T) {
	g := newRig(t, adapter.Up)
	down := g.run(t, Shutdown, BuildOptions{Only: []string{"gpu-box"}, Drill: true})
	up := g.run(t, Restore, BuildOptions{Only: []string{"gpu-box"}, Drill: true})
	if !down.OK || !up.OK {
		t.Fatalf("down=%+v up=%+v", down, up)
	}
	if got := g.lab.Calls(); !reflect.DeepEqual(got, []string{"shutdown gpu-box", "wake gpu-box via autopoweron"}) {
		t.Errorf("calls = %v", got)
	}
}

func killAfterFirstTier(t *testing.T, g *rig) {
	t.Helper()
	_ = g.runner.Journal.Close()
	data, err := os.ReadFile(g.journal)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	kept := append(bytes.Join(lines[:5], nil), []byte(`{"run":"torn`)...)
	if err := os.WriteFile(g.journal, kept, 0o600); err != nil {
		t.Fatal(err)
	}
	g.runner.Journal = openJournal(t, g.journal)
}

func TestResumeContinuesAtTheRightStep(t *testing.T) {
	g := newRig(t, adapter.Up)
	first := g.run(t, Shutdown, BuildOptions{})
	killAfterFirstTier(t, g)

	g.useLab(fake.NewLab(g.model, adapter.Up))
	res, resumed, err := g.runner.Resume(context.Background())
	if err != nil || !resumed {
		t.Fatalf("resumed=%v err=%v", resumed, err)
	}
	if got := g.lab.Calls(); !reflect.DeepEqual(got, []string{"shutdown core", "shutdown nas", "cut ups-servers"}) {
		t.Errorf("calls = %v; finished steps must not be repeated", got)
	}
	if !res.OK || res.Run != first.Run || res.Nodes["gpu-box"].Outcome != Done {
		t.Errorf("result = %+v", res)
	}

	var events []string
	for _, rec := range g.runner.Journal.Records() {
		if rec.Event != EventNode {
			events = append(events, rec.Event)
		}
	}
	if want := []string{EventRunStart, EventRunResume, EventCut, EventRunEnd}; !reflect.DeepEqual(events, want) {
		t.Errorf("events = %v, want %v", events, want)
	}
	if _, again, _ := g.runner.Resume(context.Background()); again {
		t.Error("a finished run was resumed")
	}
}

func TestResumeDoesNotRepeatTheOutletCut(t *testing.T) {
	g := newRig(t, adapter.Up)
	g.run(t, Shutdown, BuildOptions{})
	_ = g.runner.Journal.Close()
	data, err := os.ReadFile(g.journal)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	if err := os.WriteFile(g.journal, bytes.Join(lines[:len(lines)-2], nil), 0o600); err != nil {
		t.Fatal(err)
	}
	g.runner.Journal = openJournal(t, g.journal)

	g.useLab(fake.NewLab(g.model, adapter.Up))
	res, resumed, err := g.runner.Resume(context.Background())
	if err != nil || !resumed || !res.OK {
		t.Fatalf("resumed=%v err=%v res=%+v", resumed, err, res)
	}
	if got := g.lab.Calls(); len(got) != 0 {
		t.Errorf("calls = %v", got)
	}
}

func TestResumeOfARestoreDoesNotSettleAgain(t *testing.T) {
	g := newRig(t, adapter.Down)
	g.run(t, Restore, BuildOptions{})
	_ = g.runner.Journal.Close()
	data, err := os.ReadFile(g.journal)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	if err := os.WriteFile(g.journal, bytes.Join(lines[:3], nil), 0o600); err != nil {
		t.Fatal(err)
	}
	g.runner.Journal = openJournal(t, g.journal)
	g.slept = nil

	if _, resumed, err := g.runner.Resume(context.Background()); err != nil || !resumed {
		t.Fatalf("resumed=%v err=%v", resumed, err)
	}
	if len(g.slept) != 0 {
		t.Errorf("slept = %v", g.slept)
	}
}

func TestResumeWithNothingToResume(t *testing.T) {
	g := newRig(t, adapter.Up)
	if _, resumed, err := g.runner.Resume(context.Background()); resumed || err != nil {
		t.Errorf("resumed=%v err=%v", resumed, err)
	}
	g.runner.Journal = nil
	if _, resumed, err := g.runner.Resume(context.Background()); resumed || err != nil {
		t.Errorf("without a journal: resumed=%v err=%v", resumed, err)
	}
	if res := g.run(t, Shutdown, BuildOptions{}); !res.OK {
		t.Errorf("a run without a journal failed: %+v", res)
	}
}

func TestSecretsReachTheAdapterAndNothingElse(t *testing.T) {
	t.Setenv("CIRCADIAN_TEST_TOKEN", "hunter2-token")
	g := newRig(t, adapter.Up)
	core := g.model.Nodes["core"]
	core.Shutdown = &model.Adapter{Adapter: "sshdocker", Options: map[string]any{"token": "env://CIRCADIAN_TEST_TOKEN"}}
	g.model.Nodes["core"] = core
	g.lab.ShutdownFails = map[string]bool{"core": true}

	var mu sync.Mutex
	var observed []Record
	g.runner.Options.Observe = func(rec Record) {
		mu.Lock()
		defer mu.Unlock()
		observed = append(observed, rec)
	}
	res := g.run(t, Shutdown, BuildOptions{})

	var got string
	for _, req := range g.lab.Requests() {
		if req.Node == "core" {
			got, _ = req.Options["token"].(string)
		}
	}
	if got != "hunter2-token" {
		t.Errorf("adapter received token %q", got)
	}
	if err := res.Nodes["core"].Error; !strings.Contains(err, "***") || strings.Contains(err, "hunter2") {
		t.Errorf("result error = %q", err)
	}
	journal, err := os.ReadFile(g.journal)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(journal, []byte("hunter2")) {
		t.Error("the journal contains the secret")
	}
	for _, rec := range observed {
		if strings.Contains(rec.Error, "hunter2") {
			t.Errorf("an observed record contains the secret: %+v", rec)
		}
	}
	if observed[0].Event != EventRunStart || observed[len(observed)-1].Event != EventRunEnd {
		t.Errorf("observed %d records, first %q, last %q", len(observed), observed[0].Event, observed[len(observed)-1].Event)
	}
}

func TestAdapterNotesAreJournaledWithoutSecrets(t *testing.T) {
	t.Setenv("CIRCADIAN_TEST_TOKEN", "hunter2-token")
	g := newRig(t, adapter.Up)
	core := g.model.Nodes["core"]
	core.Shutdown = &model.Adapter{Adapter: "sshdocker", Options: map[string]any{"token": "env://CIRCADIAN_TEST_TOKEN"}}
	g.model.Nodes["core"] = core
	g.lab.Notes = map[string]string{"core": "db had to be killed (token hunter2-token)"}
	res := g.run(t, Shutdown, BuildOptions{})
	if !res.OK {
		t.Fatalf("a note must not fail the step: %+v", res.Nodes["core"])
	}
	var notes []Record
	for _, rec := range g.runner.Journal.Records() {
		if rec.Event == EventNote {
			notes = append(notes, rec)
		}
	}
	if len(notes) != 1 || notes[0].Node != "core" || notes[0].Method != "sshdocker" ||
		notes[0].Message != "db had to be killed (token ***)" {
		t.Errorf("notes = %+v", notes)
	}
}

func TestUnresolvableSecretFailsTheStepWithoutCallingTheAdapter(t *testing.T) {
	g := newRig(t, adapter.Up)
	core := g.model.Nodes["core"]
	core.Shutdown = &model.Adapter{Adapter: "sshdocker", Options: map[string]any{"token": "env://CIRCADIAN_TEST_MISSING"}}
	g.model.Nodes["core"] = core
	res := g.run(t, Shutdown, BuildOptions{})
	if got := res.Nodes["core"]; got.Outcome != Failed || !strings.Contains(got.Error, "CIRCADIAN_TEST_MISSING") {
		t.Errorf("core = %+v", got)
	}
	for _, call := range g.lab.Calls() {
		if call == "shutdown core" {
			t.Error("the adapter was called")
		}
	}
}

func TestCancelledRunEndsPromptlyAndFails(t *testing.T) {
	g := newRig(t, adapter.Up)
	g.lab.ShutdownIgnored = map[string]bool{"gpu-box": true, "apps-box": true, "core": true, "nas": true}
	g.runner.Options.ShutdownTimeout = time.Hour
	plan, err := Build(g.model, Shutdown, BuildOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan Result, 1)
	go func() {
		res, _ := g.runner.Run(ctx, plan, "test")
		done <- res
	}()
	select {
	case res := <-done:
		if res.OK {
			t.Error("a cancelled run reported success")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the run did not end")
	}
}

func TestRunsStartedInTheSameSecondGetDifferentIDs(t *testing.T) {
	m := exampleModel(t)
	lab := fake.NewLab(m, adapter.Up)
	j, err := OpenJournal(filepath.Join(t.TempDir(), "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = j.Close() }()
	at := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	r := &Runner{Model: m, Adapters: lab.Registry([]string{"sshdocker", "truenas"}, []string{"autopoweron"}, nil), Journal: j,
		Options: Options{Now: func() time.Time { return at }, PollInterval: time.Millisecond}}
	plan, err := Build(m, Shutdown, BuildOptions{Only: []string{"gpu-box"}, Drill: true})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i := 0; i < 3; i++ {
		res, err := r.Run(context.Background(), plan, "drill")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, res.Run)
	}
	want := []string{"20260101T120000Z-shutdown", "20260101T120000Z-shutdown.2", "20260101T120000Z-shutdown.3"}
	if !reflect.DeepEqual(ids, want) {
		t.Errorf("ids = %v", ids)
	}
}
