package sequencer

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"circadian/internal/adapter"
	"circadian/internal/model"
	"circadian/internal/secret"
)

// Options tune a Runner. Zero values take the defaults: ten minutes for a
// node to go down, five minutes per wake method for it to come up, a probe
// every five seconds. An adapter's timeout_sec option overrides the
// timeout for that step.
//
// CutWithFailures cuts a power group's outlets even when one of its nodes
// did not shut down. It is for a real outage, where the battery will cut
// the power anyway and only an ordered cut lets the nodes boot when mains
// returns.
type Options struct {
	ShutdownTimeout time.Duration
	WakeTimeout     time.Duration
	PollInterval    time.Duration
	CutWithFailures bool
	Now             func() time.Time
	Sleep           func(ctx context.Context, d time.Duration) error
	Observe         func(Record)
}

// StepResult is how one node or one outlet cut ended. Method is the adapter
// that did the work.
type StepResult struct {
	Outcome Outcome
	Method  string
	Error   string
}

// Result is the summary of a run. OK is true when every node ended done or
// skipped and every planned outlet cut was made.
type Result struct {
	Run   string
	Plan  Plan
	Nodes map[string]StepResult
	Cut   map[string]StepResult
	OK    bool
}

// Runner executes plans against a model with a set of adapters. Journal
// may be nil, in which case nothing is recorded and nothing can be resumed.
type Runner struct {
	Model    *model.Model
	Adapters adapter.Registry
	Journal  *Journal
	Options  Options
}

// Run executes a plan from the start. The error reports a failure to
// record the run; failures of nodes are in the result.
func (r *Runner) Run(ctx context.Context, plan Plan, reason string) (Result, error) {
	e := r.execution(plan)
	e.result.Run = r.newRunID(e.now().UTC().Format("20060102T150405Z") + "-" + string(plan.Kind))
	e.emit(Record{Event: EventRunStart, Reason: reason, Plan: &plan})
	return e.run(ctx, true)
}

func (r *Runner) newRunID(base string) string {
	if r.Journal == nil {
		return base
	}
	taken := map[string]bool{}
	for _, rec := range r.Journal.Records() {
		taken[rec.Run] = true
	}
	id := base
	for n := 2; taken[id]; n++ {
		id = fmt.Sprintf("%s.%d", base, n)
	}
	return id
}

// Resume continues the run that the journal shows as started and not
// ended. Steps recorded as done or skipped are not repeated. The second
// result is false when there is nothing to resume.
func (r *Runner) Resume(ctx context.Context) (Result, bool, error) {
	if r.Journal == nil {
		return Result{}, false, nil
	}
	u, ok := r.Journal.Unfinished()
	if !ok {
		return Result{}, false, nil
	}
	e := r.execution(u.Plan)
	e.result.Run = u.Run
	for node, rec := range u.Nodes {
		if rec.Outcome == Done || rec.Outcome == Skipped {
			e.result.Nodes[node] = StepResult{Outcome: rec.Outcome, Method: rec.Method}
		}
	}
	for group, rec := range u.Cut {
		if rec.Outcome == Done {
			e.result.Cut[group] = StepResult{Outcome: Done, Method: rec.Method}
		}
	}
	e.emit(Record{Event: EventRunResume, Reason: u.Reason})
	res, err := e.run(ctx, len(u.Nodes) == 0)
	return res, true, err
}

// Summary lists, one per line, the nodes and outlet cuts that did not go
// well. It is empty for a clean run.
func (r Result) Summary() string {
	var lines []string
	add := func(name string, s StepResult) {
		if s.Outcome == Done || s.Outcome == Skipped && s.Error == "" {
			return
		}
		line := name + ": " + string(s.Outcome)
		if s.Error != "" {
			line += ": " + s.Error
		}
		lines = append(lines, line)
	}
	for name, s := range r.Nodes {
		add(name, s)
	}
	for group, s := range r.Cut {
		add("outlets of "+group, s)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

type execution struct {
	*Runner
	plan       Plan
	scrub      secret.Scrubber
	mu         sync.Mutex
	result     Result
	journalErr error
}

func (r *Runner) execution(plan Plan) *execution {
	return &execution{
		Runner: r,
		plan:   plan,
		result: Result{Plan: plan, Nodes: map[string]StepResult{}, Cut: map[string]StepResult{}},
	}
}

func (e *execution) now() time.Time {
	if e.Options.Now != nil {
		return e.Options.Now()
	}
	return time.Now()
}

func (e *execution) sleep(ctx context.Context, d time.Duration) error {
	if e.Options.Sleep != nil {
		return e.Options.Sleep(ctx, d)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func (e *execution) emit(rec Record) {
	rec.Time = e.now().UTC()
	rec.Run = e.result.Run
	rec.Error = e.scrub.Scrub(rec.Error)
	rec.Message = e.scrub.Scrub(rec.Message)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.Journal != nil {
		if err := e.Journal.Append(rec); err != nil && e.journalErr == nil {
			e.journalErr = fmt.Errorf("journal: %w", err)
		}
	}
	if e.Options.Observe != nil {
		e.Options.Observe(rec)
	}
}

func (e *execution) run(ctx context.Context, settle bool) (Result, error) {
	if settle && e.plan.Kind == Restore && e.plan.Settle > 0 {
		_ = e.sleep(ctx, e.plan.Settle)
	}
	for _, tier := range e.plan.Tiers {
		var wg sync.WaitGroup
		for _, node := range tier {
			if _, resolved := e.node(node); resolved {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				e.emit(Record{Event: EventNode, Node: node, Outcome: Started})
				res := e.step(ctx, node)
				res.Error = e.scrub.Scrub(res.Error)
				e.mu.Lock()
				e.result.Nodes[node] = res
				e.mu.Unlock()
				e.emit(Record{Event: EventNode, Node: node, Outcome: res.Outcome, Method: res.Method, Error: res.Error})
			}()
		}
		wg.Wait()
	}
	e.cut(ctx)

	e.result.OK = true
	for _, tier := range e.plan.Tiers {
		for _, node := range tier {
			if res := e.result.Nodes[node]; res.Outcome != Done && res.Outcome != Skipped {
				e.result.OK = false
			}
		}
	}
	for _, group := range e.cutGroups() {
		if e.result.Cut[group].Outcome != Done {
			e.result.OK = false
		}
	}
	end := Record{Event: EventRunEnd, Outcome: Done}
	if !e.result.OK {
		end.Outcome = Failed
	}
	e.emit(end)
	return e.result, e.journalErr
}

func (e *execution) node(name string) (StepResult, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	res, ok := e.result.Nodes[name]
	return res, ok
}

func (e *execution) step(ctx context.Context, name string) StepResult {
	node, ok := e.Model.Nodes[name]
	if !ok {
		return StepResult{Outcome: Failed, Error: "node is not in the model"}
	}
	if e.Adapters.Prober == nil {
		return StepResult{Outcome: Failed, Error: "no prober is configured"}
	}
	if e.plan.Kind == Shutdown {
		return e.shutdown(ctx, name, node)
	}
	return e.wake(ctx, name, node)
}

func (e *execution) shutdown(ctx context.Context, name string, node model.Node) StepResult {
	if e.probe(ctx, name, node) == adapter.Down {
		return StepResult{Outcome: Skipped}
	}
	if node.Shutdown == nil {
		return StepResult{Outcome: Failed, Error: "node has no shutdown adapter"}
	}
	method := node.Shutdown.Adapter
	impl, ok := e.Adapters.Shutdown[method]
	if !ok {
		return StepResult{Outcome: Failed, Method: method, Error: fmt.Sprintf("shutdown adapter %q is not available", method)}
	}
	req, err := e.request(name, node, node.Shutdown)
	if err != nil {
		return StepResult{Outcome: Failed, Method: method, Error: err.Error()}
	}
	timeout := timeoutOf(node.Shutdown, e.Options.ShutdownTimeout, 10*time.Minute)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := impl.Shutdown(ctx, req); err != nil {
		return StepResult{Outcome: Failed, Method: method, Error: err.Error()}
	}
	if err := e.waitFor(ctx, name, node, adapter.Down); err != nil {
		return StepResult{Outcome: Failed, Method: method, Error: fmt.Sprintf("still up after %s", timeout)}
	}
	return StepResult{Outcome: Done, Method: method}
}

func (e *execution) wake(ctx context.Context, name string, node model.Node) StepResult {
	for _, dep := range node.DependsOn {
		if res, ok := e.node(dep); ok && (res.Outcome == Failed || res.Outcome == Blocked) {
			return StepResult{Outcome: Blocked, Error: fmt.Sprintf("dependency %s is not up", dep)}
		}
	}
	if e.probe(ctx, name, node) == adapter.Up {
		return StepResult{Outcome: Skipped}
	}
	if len(node.Wake) == 0 {
		timeout := timeoutOf(nil, e.Options.WakeTimeout, 5*time.Minute)
		if err := e.waitUp(ctx, name, node, timeout); err != nil {
			return StepResult{Outcome: Failed, Error: fmt.Sprintf("no wake method, and not up after %s", timeout)}
		}
		return StepResult{Outcome: Done}
	}
	var tried []string
	for i := range node.Wake {
		method := node.Wake[i].Adapter
		if ctx.Err() != nil {
			break
		}
		impl, ok := e.Adapters.Wake[method]
		if !ok {
			tried = append(tried, method+": not available")
			continue
		}
		req, err := e.request(name, node, &node.Wake[i])
		if err != nil {
			tried = append(tried, method+": "+err.Error())
			continue
		}
		if err := impl.Wake(ctx, req); err != nil {
			tried = append(tried, method+": "+err.Error())
			continue
		}
		timeout := timeoutOf(&node.Wake[i], e.Options.WakeTimeout, 5*time.Minute)
		if err := e.waitUp(ctx, name, node, timeout); err != nil {
			tried = append(tried, fmt.Sprintf("%s: not up after %s", method, timeout))
			continue
		}
		return StepResult{Outcome: Done, Method: method}
	}
	return StepResult{Outcome: Failed, Error: "not up after trying " + strings.Join(tried, "; ")}
}

func (e *execution) waitUp(ctx context.Context, name string, node model.Node, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return e.waitFor(ctx, name, node, adapter.Up)
}

func (e *execution) probe(ctx context.Context, name string, node model.Node) adapter.State {
	state, err := e.Adapters.Prober.Probe(ctx, name, node)
	if err != nil {
		return adapter.Unknown
	}
	return state
}

func (e *execution) waitFor(ctx context.Context, name string, node model.Node, want adapter.State) error {
	interval := e.Options.PollInterval
	if interval <= 0 {
		interval = 5 * time.Second
	}
	for {
		if e.probe(ctx, name, node) == want {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}

func (e *execution) request(name string, node model.Node, a *model.Adapter) (adapter.Request, error) {
	opts, err := e.scrub.Resolve(a.Options)
	if err != nil {
		return adapter.Request{}, err
	}
	devices := e.Model.Devices
	if ref, ok := opts["device"].(string); ok {
		if dev, found := devices[ref]; found {
			resolved, err := e.scrub.Resolve(dev.Options)
			if err != nil {
				return adapter.Request{}, fmt.Errorf("device %s: %w", ref, err)
			}
			devices = map[string]model.Adapter{ref: {Adapter: dev.Adapter, Options: resolved}}
		}
	}
	return adapter.Request{
		Node:    name,
		Address: node.Address,
		Options: opts,
		Devices: devices,
		Note: func(message string) {
			e.emit(Record{Event: EventNote, Node: name, Method: a.Adapter, Message: message})
		},
	}, nil
}

func (e *execution) cutGroups() []string {
	if e.plan.Kind != Shutdown || e.plan.Drill {
		return nil
	}
	return e.plan.CutGroups
}

func (e *execution) cut(ctx context.Context) {
	for _, group := range e.cutGroups() {
		if e.result.Cut[group].Outcome == Done {
			continue
		}
		res := e.cutGroup(ctx, group)
		res.Error = e.scrub.Scrub(res.Error)
		e.result.Cut[group] = res
		e.emit(Record{Event: EventCut, Group: group, Outcome: res.Outcome, Method: res.Method, Error: res.Error})
	}
}

func (e *execution) cutGroup(ctx context.Context, group string) StepResult {
	if up := e.stillUp(group); len(up) > 0 && !e.Options.CutWithFailures {
		return StepResult{Outcome: Skipped, Error: "not cut: " + strings.Join(up, ", ") + " did not shut down"}
	}
	g, ok := e.Model.PowerGroups[group]
	if !ok || !g.CanCutOutlets || g.Sense == nil {
		return StepResult{Outcome: Failed, Error: "power group cannot cut its outlets"}
	}
	method := g.Sense.Adapter
	impl, ok := e.Adapters.Outlets[method]
	if !ok {
		return StepResult{Outcome: Failed, Method: method, Error: fmt.Sprintf("adapter %q cannot cut outlets", method)}
	}
	opts, err := e.scrub.Resolve(g.Sense.Options)
	if err != nil {
		return StepResult{Outcome: Failed, Method: method, Error: err.Error()}
	}
	if err := impl.CutOutlets(ctx, group, model.Adapter{Adapter: method, Options: opts}); err != nil {
		return StepResult{Outcome: Failed, Method: method, Error: err.Error()}
	}
	return StepResult{Outcome: Done, Method: method}
}

func (e *execution) stillUp(group string) []string {
	var up []string
	for _, tier := range e.plan.Tiers {
		for _, name := range tier {
			if e.Model.Nodes[name].PowerGroup != group {
				continue
			}
			if res := e.result.Nodes[name]; res.Outcome != Done && res.Outcome != Skipped {
				up = append(up, name)
			}
		}
	}
	sort.Strings(up)
	return up
}

func timeoutOf(a *model.Adapter, configured, fallback time.Duration) time.Duration {
	if a != nil {
		if sec, ok := seconds(a.Options["timeout_sec"]); ok && sec > 0 {
			return time.Duration(sec * float64(time.Second))
		}
	}
	if configured > 0 {
		return configured
	}
	return fallback
}

func seconds(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	case float64:
		return n, true
	}
	return 0, false
}
