// Package engine is the long-running heart of circadian: it holds the
// model, watches the power groups and the nodes, runs the sequences one at
// a time, and saves changes to the model.
package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/goccy/go-yaml"

	"circadian/internal/adapter"
	"circadian/internal/model"
	"circadian/internal/notify"
	"circadian/internal/sense"
	"circadian/internal/sequencer"
	"circadian/internal/trigger"
)

// Errors returned by Start and Save.
var (
	ErrBusy    = errors.New("another run is in progress")
	ErrNoModel = errors.New("the model file has errors; fix them first")
)

// Config is what an engine needs. File is required; everything else has a
// default.
type Config struct {
	File        string
	JournalPath string
	Registry    func() adapter.Registry
	Notifiers   func() map[string]notify.Notifier
	Options     sequencer.Options
	Halt        func(ctx context.Context) error
	Alarm       func(ctx context.Context, at time.Time) error
	Tick        time.Duration
	ProbeEvery  time.Duration
	WatchEvery  time.Duration
	Now         func() time.Time
}

// Request asks for a run. Kind is shutdown, restore or drill; a drill is a
// shutdown followed by a restore, with no outlet cut.
type Request struct {
	Kind   string
	Only   []string
	Reason string
	Actor  string
}

// Current describes the run in progress.
type Current struct {
	Kind    string    `json:"kind"`
	Reason  string    `json:"reason"`
	Actor   string    `json:"actor"`
	Started time.Time `json:"started"`
	Run     string    `json:"run,omitempty"`
}

// NodeState is the last probed state of a node.
type NodeState struct {
	State adapter.State `json:"state"`
	At    time.Time     `json:"at"`
}

// GroupState is the latest reading of a power group.
type GroupState struct {
	Mains     sense.Mains       `json:"mains"`
	Low       bool              `json:"low"`
	At        time.Time         `json:"at"`
	Estimates map[string]string `json:"estimates,omitempty"`
	Findings  []string          `json:"findings,omitempty"`
}

// Snapshot is the state of the engine at one moment. Model is the model
// file as plain data, in the shape of the file. Sensing says why the
// power groups are not being watched, when they are not.
type Snapshot struct {
	Source    string                `json:"source"`
	Model     any                   `json:"model"`
	Problems  []model.Problem       `json:"problems"`
	Valid     bool                  `json:"valid"`
	Sensing   string                `json:"sensing_error,omitempty"`
	Phase     trigger.Phase         `json:"phase"`
	GraceEnds *time.Time            `json:"grace_ends,omitempty"`
	Groups    map[string]GroupState `json:"groups"`
	Nodes     map[string]NodeState  `json:"nodes"`
	Current   *Current              `json:"current"`
}

// Event is something subscribers are told about: a journal record, a log
// line, or just that the snapshot changed.
type Event struct {
	Record *sequencer.Record `json:"record,omitempty"`
	Log    *LogLine          `json:"log,omitempty"`
}

// LogLine is a line the engine logged about the power groups.
type LogLine struct {
	Time time.Time `json:"time"`
	Text string    `json:"text"`
}

// SaveResult says what a save did. Problems with errors mean nothing was
// written.
type SaveResult struct {
	Problems  []model.Problem `json:"problems"`
	Saved     bool            `json:"saved"`
	Rewritten bool            `json:"rewritten"`
	Committed bool            `json:"committed"`
	GitError  string          `json:"git_error,omitempty"`
}

// Engine is safe for concurrent use.
type Engine struct {
	cfg     Config
	journal *sequencer.Journal
	ctx     context.Context
	stop    context.CancelFunc
	runs    sync.WaitGroup

	mu        sync.Mutex
	source    []byte
	model     *model.Model
	problems  []model.Problem
	modTime   time.Time
	daemon    *trigger.Daemon
	reload    context.CancelFunc
	nodes     map[string]NodeState
	current   *Current
	cancelRun context.CancelFunc
	runDone   chan struct{}
	subs      map[chan Event]bool
	logs      []LogLine
	senseErr  string
}

// Open loads the model and opens the journal. A model file with errors
// does not stop the engine from opening: it can still be fixed and saved.
func Open(cfg Config) (*Engine, error) {
	if cfg.JournalPath == "" {
		cfg.JournalPath = filepath.Join(filepath.Dir(cfg.File), ".circadian", "journal.jsonl")
	}
	if cfg.Tick <= 0 {
		cfg.Tick = time.Second
	}
	if cfg.ProbeEvery <= 0 {
		cfg.ProbeEvery = 30 * time.Second
	}
	if cfg.WatchEvery <= 0 {
		cfg.WatchEvery = 2 * time.Second
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if err := os.MkdirAll(filepath.Dir(cfg.JournalPath), 0o700); err != nil {
		return nil, err
	}
	j, err := sequencer.OpenJournal(cfg.JournalPath)
	if err != nil {
		return nil, fmt.Errorf("journal: %w", err)
	}
	e := &Engine{cfg: cfg, journal: j, nodes: map[string]NodeState{}, subs: map[chan Event]bool{}}
	e.ctx, e.stop = context.WithCancel(context.Background())
	if err := e.load(); err != nil {
		_ = j.Close()
		return nil, err
	}
	return e, nil
}

// Close stops any run and closes the journal.
func (e *Engine) Close() {
	e.stop()
	e.runs.Wait()
	_ = e.journal.Close()
}

func (e *Engine) load() error {
	data, err := os.ReadFile(e.cfg.File)
	if err != nil {
		return err
	}
	info, err := os.Stat(e.cfg.File)
	if err != nil {
		return err
	}
	m, problems, err := model.Parse(data)
	if err != nil {
		return err
	}
	e.mu.Lock()
	e.source, e.model, e.problems, e.modTime = data, m, problems, info.ModTime()
	reload := e.reload
	e.mu.Unlock()
	if reload != nil {
		reload()
	}
	e.publish(Event{})
	return nil
}

// Model returns the model in use, or nil while the file has errors.
func (e *Engine) Model() *model.Model {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.model
}

// Snapshot returns the current state.
func (e *Engine) Snapshot() Snapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := Snapshot{
		Source:   string(e.source),
		Problems: append([]model.Problem{}, e.problems...),
		Valid:    e.model != nil,
		Phase:    trigger.Idle,
		Groups:   map[string]GroupState{},
		Nodes:    map[string]NodeState{},
	}
	s.Sensing = e.senseErr
	_ = yaml.Unmarshal(e.source, &s.Model)
	if e.daemon != nil {
		s.Phase = e.daemon.Phase()
		if ends := e.daemon.GraceEnds(); !ends.IsZero() {
			s.GraceEnds = &ends
		}
		for name, r := range e.daemon.States() {
			s.Groups[name] = GroupState{Mains: r.Mains, Low: r.Low, At: r.At, Estimates: r.Estimates, Findings: r.Findings}
		}
	}
	if e.model != nil {
		for name := range e.model.Nodes {
			if st, ok := e.nodes[name]; ok {
				s.Nodes[name] = st
			} else {
				s.Nodes[name] = NodeState{State: adapter.Unknown}
			}
		}
	}
	if e.current != nil {
		c := *e.current
		s.Current = &c
	}
	return s
}

// Records returns every journal record, oldest first.
func (e *Engine) Records() []sequencer.Record { return e.journal.Records() }

// Logs returns the most recent log lines, oldest first.
func (e *Engine) Logs() []LogLine {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]LogLine{}, e.logs...)
}

// Subscribe returns a channel of events and a function that ends the
// subscription. A subscriber that falls behind misses events.
func (e *Engine) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 256)
	e.mu.Lock()
	e.subs[ch] = true
	e.mu.Unlock()
	return ch, func() {
		e.mu.Lock()
		delete(e.subs, ch)
		e.mu.Unlock()
	}
}

func (e *Engine) publish(ev Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for ch := range e.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (e *Engine) logf(format string, args ...any) {
	line := LogLine{Time: e.cfg.Now().UTC(), Text: fmt.Sprintf(format, args...)}
	e.mu.Lock()
	e.logs = append(e.logs, line)
	if len(e.logs) > 500 {
		e.logs = e.logs[len(e.logs)-500:]
	}
	e.mu.Unlock()
	e.publish(Event{Log: &line})
}

// Plan builds the plan a request would run. For a drill it is the
// shutdown half.
func (e *Engine) Plan(kind string, only []string) (sequencer.Plan, error) {
	m := e.Model()
	if m == nil {
		return sequencer.Plan{}, ErrNoModel
	}
	switch kind {
	case "shutdown":
		return sequencer.Build(m, sequencer.Shutdown, sequencer.BuildOptions{Only: only})
	case "restore":
		return sequencer.Build(m, sequencer.Restore, sequencer.BuildOptions{Only: only})
	case "drill":
		return sequencer.Build(m, sequencer.Shutdown, sequencer.BuildOptions{Only: only, Drill: true})
	}
	return sequencer.Plan{}, fmt.Errorf("unknown kind %q: want shutdown, restore or drill", kind)
}

// Start begins a run and returns at once. It fails when the request is
// not valid or another run is in progress.
func (e *Engine) Start(req Request) error {
	if _, err := e.Plan(req.Kind, req.Only); err != nil {
		return err
	}
	if req.Kind == "drill" {
		if _, err := sequencer.Build(e.Model(), sequencer.Restore, sequencer.BuildOptions{Only: req.Only, Drill: true}); err != nil {
			return err
		}
		if req.Reason == "" {
			req.Reason = "drill"
		}
	}
	if req.Kind == "shutdown" && req.Reason == "" {
		return errors.New("a shutdown needs a reason")
	}
	ctx, done, err := e.claim(req, false)
	if err != nil {
		return err
	}
	go func() {
		defer done()
		e.execute(ctx, req)
	}()
	return nil
}

func (e *Engine) claim(req Request, preempt bool) (context.Context, func(), error) {
	for {
		e.mu.Lock()
		if e.ctx.Err() != nil {
			e.mu.Unlock()
			return nil, nil, e.ctx.Err()
		}
		if e.current == nil {
			break
		}
		cancel, wait := e.cancelRun, e.runDone
		e.mu.Unlock()
		if !preempt {
			return nil, nil, ErrBusy
		}
		cancel()
		<-wait
		if u, ok := e.journal.Unfinished(); ok {
			_ = e.journal.Append(sequencer.Record{
				Time: e.cfg.Now().UTC(), Run: u.Run, Event: sequencer.EventRunEnd,
				Outcome: sequencer.Failed, Error: "interrupted: " + req.Reason,
			})
		}
	}
	ctx, cancel := context.WithCancel(e.ctx)
	finished := make(chan struct{})
	e.current = &Current{Kind: req.Kind, Reason: req.Reason, Actor: req.Actor, Started: e.cfg.Now().UTC()}
	e.cancelRun, e.runDone = cancel, finished
	e.runs.Add(1)
	e.mu.Unlock()
	e.publish(Event{})
	return ctx, func() {
		cancel()
		e.mu.Lock()
		e.current, e.cancelRun, e.runDone = nil, nil, nil
		e.mu.Unlock()
		close(finished)
		e.runs.Done()
		e.publish(Event{})
	}, nil
}

func (e *Engine) execute(ctx context.Context, req Request) bool {
	switch req.Kind {
	case "shutdown":
		return e.sequence(ctx, sequencer.Shutdown, false, req)
	case "restore":
		return e.sequence(ctx, sequencer.Restore, false, req)
	}
	down := e.sequence(ctx, sequencer.Shutdown, true, req)
	if ctx.Err() != nil {
		return false
	}
	up := e.sequence(ctx, sequencer.Restore, true, req)
	return down && up
}

func (e *Engine) runner(m *model.Model, power bool, kind sequencer.Kind) *sequencer.Runner {
	r := &sequencer.Runner{Model: m, Adapters: e.cfg.Registry(), Journal: e.journal, Options: e.cfg.Options}
	r.Options.CutWithFailures = power
	r.Options.Observe = func(rec sequencer.Record) {
		if rec.Event == sequencer.EventRunStart || rec.Event == sequencer.EventRunResume {
			e.mu.Lock()
			if e.current != nil {
				e.current.Run = rec.Run
			}
			e.mu.Unlock()
		}
		if rec.Event == sequencer.EventNode && (rec.Outcome == sequencer.Done || rec.Outcome == sequencer.Skipped) {
			e.mu.Lock()
			if kind == sequencer.Shutdown {
				e.nodes[rec.Node] = NodeState{State: adapter.Down, At: rec.Time}
			} else {
				e.nodes[rec.Node] = NodeState{State: adapter.Up, At: rec.Time}
			}
			e.mu.Unlock()
		}
		e.publish(Event{Record: &rec})
	}
	return r
}

func (e *Engine) sequence(ctx context.Context, kind sequencer.Kind, drill bool, req Request) bool {
	m := e.Model()
	if m == nil {
		return false
	}
	plan, err := sequencer.Build(m, kind, sequencer.BuildOptions{Only: req.Only, Drill: drill})
	if err != nil {
		e.logf("%s: %v", kind, err)
		return false
	}
	e.notify(ctx, m, notify.Event{Kind: string(kind), Phase: notify.Start, Drill: drill, Reason: req.Reason})
	res, err := e.runner(m, isPower(req.Reason), kind).Run(ctx, plan, req.Reason)
	return e.finish(ctx, m, res, req.Reason, err)
}

func (e *Engine) finish(ctx context.Context, m *model.Model, res sequencer.Result, reason string, err error) bool {
	if err != nil {
		e.logf("run %s: %v", res.Run, err)
	}
	e.notify(ctx, m, notify.Event{
		Run: res.Run, Kind: string(res.Plan.Kind), Phase: notify.End, Drill: res.Plan.Drill,
		OK: res.OK, Reason: reason, Summary: res.Summary(),
	})
	return res.OK && err == nil
}

func (e *Engine) notify(ctx context.Context, m *model.Model, ev notify.Event) {
	for _, err := range notify.Send(ctx, m.Notify, e.cfg.Notifiers(), ev) {
		e.logf("notify: %v", err)
	}
}

func isPower(reason string) bool { return strings.HasPrefix(reason, "power: ") }

func (e *Engine) power(kind string) func(ctx context.Context, reason string) bool {
	return func(_ context.Context, reason string) bool {
		req := Request{Kind: kind, Reason: reason, Actor: "circadian"}
		ctx, done, err := e.claim(req, true)
		if err != nil {
			return false
		}
		defer done()
		return e.execute(ctx, req)
	}
}

// Run watches the power groups and the nodes until the context ends. A
// run that was interrupted when the engine last stopped is continued
// first; if it was the shutdown half of a drill, the restore half follows.
func (e *Engine) Run(ctx context.Context) error {
	if u, ok := e.journal.Unfinished(); ok && e.Model() != nil {
		req := Request{Kind: string(u.Plan.Kind), Reason: u.Reason, Actor: "circadian"}
		if runCtx, done, err := e.claim(req, false); err == nil {
			m := e.Model()
			res, _, err := e.runner(m, isPower(u.Reason), u.Plan.Kind).Resume(runCtx)
			e.finish(runCtx, m, res, u.Reason, err)
			if u.Plan.Drill && u.Plan.Kind == sequencer.Shutdown && runCtx.Err() == nil {
				req.Only = u.Plan.Nodes()
				e.sequence(runCtx, sequencer.Restore, true, req)
			}
			done()
		}
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		e.probeLoop(ctx)
	}()
	go func() {
		defer wg.Done()
		e.watchFile(ctx)
	}()
	defer wg.Wait()

	for ctx.Err() == nil {
		inner, cancel := context.WithCancel(ctx)
		e.mu.Lock()
		m := e.model
		e.reload = cancel
		e.mu.Unlock()
		if d := e.newDaemon(m); d != nil {
			e.mu.Lock()
			e.daemon = d
			e.mu.Unlock()
			_ = d.Run(inner)
		} else {
			<-inner.Done()
		}
		cancel()
		e.mu.Lock()
		e.daemon = nil
		e.mu.Unlock()
	}
	return ctx.Err()
}

func (e *Engine) newDaemon(m *model.Model) *trigger.Daemon {
	if m == nil {
		return nil
	}
	sensors, timers, err := sense.Build(m)
	e.mu.Lock()
	e.senseErr = ""
	if err != nil {
		e.senseErr = err.Error()
	}
	e.mu.Unlock()
	if err != nil {
		e.logf("sensing is off: %v", err)
		e.publish(Event{})
		return nil
	}
	return &trigger.Daemon{
		Model:          m,
		Sensors:        sensors,
		Timers:         timers,
		Tick:           e.cfg.Tick,
		Halt:           e.cfg.Halt,
		Alarm:          e.cfg.Alarm,
		Shutdown:       e.power("shutdown"),
		Restore:        e.power("restore"),
		PendingRestore: PendingRestore(e.journal.Records()),
		Now:            e.cfg.Now,
		Log: func(format string, args ...any) {
			e.logf(format, args...)
			e.publish(Event{})
		},
	}
}

// PendingRestore reports whether the last finished run was a shutdown
// started by the power trigger, so that the lab is still down and should
// be restored when mains is back.
func PendingRestore(records []sequencer.Record) bool {
	type start struct {
		plan   sequencer.Plan
		reason string
	}
	started := map[string]start{}
	pending := false
	for _, rec := range records {
		switch rec.Event {
		case sequencer.EventRunStart:
			if rec.Plan != nil {
				started[rec.Run] = start{*rec.Plan, rec.Reason}
			}
		case sequencer.EventRunEnd:
			s, ok := started[rec.Run]
			if !ok || s.plan.Drill {
				continue
			}
			pending = s.plan.Kind == sequencer.Shutdown && isPower(s.reason)
		}
	}
	return pending
}

func (e *Engine) probeLoop(ctx context.Context) {
	for {
		if m := e.Model(); m != nil {
			prober := e.cfg.Registry().Prober
			var wg sync.WaitGroup
			for name, node := range m.Nodes {
				if prober == nil {
					break
				}
				wg.Add(1)
				go func() {
					defer wg.Done()
					probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
					defer cancel()
					state, err := prober.Probe(probeCtx, name, node)
					if err != nil {
						state = adapter.Unknown
					}
					e.mu.Lock()
					changed := e.nodes[name].State != state
					e.nodes[name] = NodeState{State: state, At: e.cfg.Now().UTC()}
					e.mu.Unlock()
					if changed {
						e.publish(Event{})
					}
				}()
			}
			wg.Wait()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(e.cfg.ProbeEvery):
		}
	}
}

func (e *Engine) watchFile(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(e.cfg.WatchEvery):
		}
		info, err := os.Stat(e.cfg.File)
		if err != nil {
			continue
		}
		e.mu.Lock()
		changed := !info.ModTime().Equal(e.modTime)
		e.mu.Unlock()
		if changed {
			if err := e.load(); err == nil {
				e.logf("the model file changed on disk and was loaded again")
			}
		}
	}
}

// Save validates a new model file and, if it has no errors, writes it,
// commits it when the file is in a git work tree, and starts using it.
func (e *Engine) Save(data []byte, actor, message string) (SaveResult, error) {
	_, problems, err := model.Parse(data)
	if err != nil {
		return SaveResult{}, err
	}
	res := SaveResult{Problems: append([]model.Problem{}, problems...)}
	if model.HasErrors(problems) {
		return res, nil
	}
	tmp := e.cfg.File + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return res, err
	}
	if info, err := os.Stat(e.cfg.File); err == nil {
		_ = os.Chmod(tmp, info.Mode().Perm())
	}
	if err := os.Rename(tmp, e.cfg.File); err != nil {
		return res, err
	}
	res.Saved = true
	if err := e.load(); err != nil {
		return res, err
	}
	res.Committed, res.GitError = e.commit(actor, message)
	return res, nil
}

// SaveModel saves a model given as plain data in the shape of the file,
// rewriting only the parts of the file that changed.
func (e *Engine) SaveModel(doc any, actor, message string) (SaveResult, error) {
	encoded, err := yaml.Marshal(Plain(doc))
	if err != nil {
		return SaveResult{}, err
	}
	want, problems, err := model.Parse(encoded)
	if err != nil {
		return SaveResult{}, err
	}
	if want == nil {
		for i := range problems {
			problems[i].Line = 0
		}
		return SaveResult{Problems: problems}, nil
	}
	e.mu.Lock()
	source := e.source
	e.mu.Unlock()
	out, rewritten, problems, err := model.Apply(source, want)
	if err != nil {
		return SaveResult{}, err
	}
	if out == nil {
		return SaveResult{Problems: problems}, nil
	}
	res, err := e.Save(out, actor, message)
	res.Rewritten = rewritten
	return res, err
}

func (e *Engine) commit(actor, message string) (bool, string) {
	dir, name := filepath.Dir(e.cfg.File), filepath.Base(e.cfg.File)
	git := func(args ...string) (string, error) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	if out, err := git("rev-parse", "--is-inside-work-tree"); err != nil || out != "true" {
		return false, ""
	}
	if _, err := git("add", "--", name); err != nil {
		return false, "git add failed"
	}
	if _, err := git("diff", "--cached", "--quiet", "--", name); err == nil {
		return false, ""
	}
	if actor == "" {
		actor = "circadian"
	}
	if message == "" {
		message = "circadian: update " + name
	}
	out, err := git("-c", "user.name="+actor, "-c", "user.email="+actor+"@circadian.invalid",
		"commit", "-q", "-m", message, "--", name)
	if err != nil {
		return false, out
	}
	return true, ""
}

// Plain prepares data decoded from JSON to be written as a model: numbers
// with no fraction become integers, as they are in a model file.
func Plain(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = Plain(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = Plain(item)
		}
		return out
	case float64:
		if v == float64(int64(v)) {
			return int64(v)
		}
	}
	return v
}
