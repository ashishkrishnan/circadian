import test from 'node:test';
import assert from 'node:assert/strict';
import { phases, stories, progress, storyState, activity, elapsed, steps } from '../static/js/progress.js';

const at = (s) => new Date(Date.UTC(2026, 0, 1, 0, 0, s)).toISOString();
const start = (run, kind, tiers, extra = {}) => ({ time: at(extra.t ?? 0), run, event: 'run_start', reason: extra.reason, plan: { kind, tiers, drill: extra.drill, cut_groups: extra.cut } });
const node = (run, name, outcome, t, extra = {}) => ({ time: at(t), run, event: 'node', node: name, outcome, ...extra });
const end = (run, outcome, t, error) => ({ time: at(t), run, event: 'run_end', outcome, error });

test('a plan starts with every step pending', () => {
  const [p] = phases([start('r1', 'shutdown', [['app', 'gpu'], ['nas']], { cut: ['ups-a'], reason: 'test' })]);
  assert.equal(p.kind, 'shutdown');
  assert.equal(p.reason, 'test');
  assert.deepEqual(p.tiers.map((t) => t.map((s) => s.name + ':' + s.status)), [['app:pending', 'gpu:pending'], ['nas:pending']]);
  assert.deepEqual(p.cuts.map((s) => s.name + ':' + s.status), ['ups-a:pending']);
  assert.deepEqual(progress(p), { total: 4, finished: 0, running: 0, failed: 0, fraction: 0 });
});

test('steps follow the journal', () => {
  const [p] = phases([
    start('r1', 'shutdown', [['app', 'gpu'], ['nas']], { cut: ['ups-a'] }),
    node('r1', 'app', 'started', 1),
    node('r1', 'gpu', 'started', 1),
    { time: at(2), run: 'r1', event: 'note', node: 'app', message: 'stop db: slow' },
    node('r1', 'app', 'done', 5, { method: 'sshdocker' }),
    node('r1', 'gpu', 'failed', 9, { method: 'sshsystemd', error: 'still up after 5m' }),
    node('r1', 'nas', 'skipped', 9),
    { time: at(10), run: 'r1', event: 'cut', group: 'ups-a', outcome: 'skipped', error: 'not cut: gpu did not shut down' },
  ]);
  const [app, gpu, nas, cut] = steps(p);
  assert.deepEqual([app.status, app.method, app.note, app.started, app.ended], ['done', 'sshdocker', 'stop db: slow', at(1), at(5)]);
  assert.deepEqual([gpu.status, gpu.error], ['failed', 'still up after 5m']);
  assert.equal(nas.status, 'skipped');
  assert.deepEqual([cut.status, cut.error], ['skipped', 'not cut: gpu did not shut down']);
  assert.deepEqual(progress(p), { total: 4, finished: 4, running: 0, failed: 1, fraction: 1 });
  assert.equal(p.ended, null);
});

test('a run ends, and a resumed run is running again', () => {
  const recs = [start('r1', 'restore', [['nas']]), node('r1', 'nas', 'started', 1), end('r1', 'failed', 3, 'cancelled')];
  let [p] = phases(recs);
  assert.deepEqual([p.ended, p.outcome, p.error], [at(3), 'failed', 'cancelled']);
  [p] = phases([...recs, { time: at(8), run: 'r1', event: 'run_resume' }, node('r1', 'nas', 'done', 9)]);
  assert.deepEqual([p.ended, p.outcome, p.tiers[0][0].status], [null, '', 'done']);
});

test('records of runs whose start was not seen are left out, and unplanned nodes are added', () => {
  const list = phases([
    node('old', 'nas', 'done', 0),
    start('r1', 'shutdown', [['app']]),
    node('r1', 'extra', 'started', 1),
  ]);
  assert.equal(list.length, 1);
  assert.deepEqual(list[0].tiers.map((t) => t.map((s) => s.name)), [['app'], ['extra']]);
});

test('a drill is one story of two phases', () => {
  const list = phases([
    start('r0', 'shutdown', [['nas']], { reason: 'power: ups on battery' }), end('r0', 'done', 1),
    start('r1', 'shutdown', [['app']], { drill: true, t: 2 }), node('r1', 'app', 'done', 3), end('r1', 'done', 4),
    start('r2', 'restore', [['app']], { drill: true, t: 5 }), node('r2', 'app', 'started', 6),
    start('r3', 'restore', [['nas']], { t: 20 }),
  ]);
  const all = stories(list);
  assert.deepEqual(all.map((s) => s.kind + ':' + s.phases.map((p) => p.run).join('+')), ['shutdown:r0', 'drill:r1+r2', 'restore:r3']);
});

test('the state of a story', () => {
  const drillDown = [start('r1', 'shutdown', [['a', 'b']], { drill: true }), node('r1', 'a', 'done', 1), node('r1', 'b', 'started', 1)];
  let [story] = stories(phases(drillDown));
  let st = storyState(story);
  assert.deepEqual([st.status, st.current.run, st.fraction, st.ended], ['running', 'r1', 0.25, null]);

  [story] = stories(phases([...drillDown, node('r1', 'b', 'done', 2), end('r1', 'done', 3)]));
  st = storyState(story);
  assert.deepEqual([st.status, st.current, st.fraction], ['running', null, 0.5]);

  const up = [...drillDown, node('r1', 'b', 'done', 2), end('r1', 'done', 3), start('r2', 'restore', [['a', 'b']], { drill: true, t: 4 }), node('r2', 'a', 'done', 5)];
  [story] = stories(phases(up));
  st = storyState(story);
  assert.deepEqual([st.status, st.current.run, st.fraction], ['running', 'r2', 0.75]);

  [story] = stories(phases([...up, node('r2', 'b', 'done', 6), end('r2', 'done', 7)]));
  st = storyState(story);
  assert.deepEqual([st.status, st.fraction, st.started, st.ended], ['done', 1, at(0), at(7)]);

  [story] = stories(phases([...drillDown, node('r1', 'b', 'failed', 2), end('r1', 'failed', 3)]));
  st = storyState(story);
  assert.deepEqual([st.status, st.ended], ['failed', at(3)]);

  [story] = stories(phases([start('r9', 'shutdown', [['a']]), node('r9', 'a', 'done', 1), end('r9', 'done', 2)]));
  assert.equal(storyState(story).status, 'done');
});

test('what a run is doing to each node', () => {
  const [story] = stories(phases([
    start('r1', 'shutdown', [['a', 'b', 'c']], { drill: true }),
    node('r1', 'a', 'started', 1), node('r1', 'b', 'started', 1), node('r1', 'b', 'failed', 2), node('r1', 'c', 'done', 2),
  ]));
  assert.deepEqual(activity(story), { a: 'stopping', b: 'failed' });
  assert.deepEqual(activity(null), {});

  const [waking] = stories(phases([
    start('r1', 'shutdown', [['a']], { drill: true }), node('r1', 'a', 'done', 1), end('r1', 'done', 2),
    start('r2', 'restore', [['a']], { drill: true, t: 3 }), node('r2', 'a', 'started', 4),
  ]));
  assert.deepEqual(activity(waking), { a: 'waking' });

  const [over] = stories(phases([start('r1', 'shutdown', [['a']]), node('r1', 'a', 'failed', 1), end('r1', 'failed', 2)]));
  assert.deepEqual(activity(over), {});
});

test('elapsed time', () => {
  assert.equal(elapsed(at(0), at(5)), '0:05');
  assert.equal(elapsed(at(0), at(59)), '0:59');
  assert.equal(elapsed(at(0), new Date(Date.UTC(2026, 0, 1, 0, 12, 7))), '12:07');
  assert.equal(elapsed(at(5), at(0)), '');
  assert.equal(elapsed('nonsense', at(0)), '');
});
