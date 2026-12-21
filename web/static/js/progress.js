// Turns journal records into what a run looks like: phases, tiers and
// the status of every step. Pure functions; no DOM.

const finished = ['done', 'skipped', 'failed', 'blocked'];

function step(name) {
  return { name, status: 'pending', method: '', error: '', note: '', started: null, ended: null };
}

// phases groups records by run, oldest first. Each phase has the plan's
// tiers with a step per node, and a step per outlet cut.
export function phases(records) {
  const out = [];
  const byRun = new Map();
  for (const rec of records) {
    let p = byRun.get(rec.run);
    if (rec.event === 'run_start' && rec.plan && !p) {
      p = {
        run: rec.run, kind: rec.plan.kind, drill: !!rec.plan.drill, reason: rec.reason || '',
        started: rec.time, ended: null, outcome: '', error: '',
        tiers: (rec.plan.tiers || []).map((tier) => tier.map(step)),
        cuts: (rec.plan.cut_groups || []).map(step),
      };
      byRun.set(rec.run, p);
      out.push(p);
      continue;
    }
    if (!p) continue;
    if (rec.event === 'run_resume') {
      p.ended = null;
      p.outcome = '';
      p.error = '';
    } else if (rec.event === 'run_end') {
      p.ended = rec.time;
      p.outcome = rec.outcome || 'done';
      p.error = rec.error || '';
    } else if (rec.event === 'node' || rec.event === 'note' || rec.event === 'cut') {
      const list = rec.event === 'cut' ? p.cuts : p.tiers.flat();
      const name = rec.event === 'cut' ? rec.group : rec.node;
      let s = list.find((x) => x.name === name);
      if (!s) {
        s = step(name);
        if (rec.event === 'cut') p.cuts.push(s);
        else p.tiers.push([s]);
      }
      if (rec.event === 'note') {
        s.note = rec.message || '';
      } else if (rec.outcome === 'started') {
        s.status = 'running';
        s.started = rec.time;
        s.ended = null;
        s.error = '';
      } else if (finished.includes(rec.outcome)) {
        s.status = rec.outcome;
        s.ended = rec.time;
        s.method = rec.method || '';
        s.error = rec.error || '';
      }
    }
  }
  return out;
}

// stories joins a drill's shutdown and the restore that follows it; any
// other run is a story by itself. Oldest first.
export function stories(list) {
  const out = [];
  for (const p of list) {
    const last = out[out.length - 1];
    if (last && last.kind === 'drill' && last.phases.length === 1 && p.drill && p.kind === 'restore') {
      last.phases.push(p);
      continue;
    }
    out.push({ kind: p.drill ? 'drill' : p.kind, reason: p.reason, phases: [p] });
  }
  return out;
}

export function steps(phase) {
  return [...phase.tiers.flat(), ...phase.cuts];
}

// progress counts the steps of a phase.
export function progress(phase) {
  const all = steps(phase);
  const count = (...which) => all.filter((s) => which.includes(s.status)).length;
  const done = count(...finished);
  return {
    total: all.length, finished: done, running: count('running'),
    failed: count('failed', 'blocked'), fraction: all.length ? done / all.length : phase.ended ? 1 : 0,
  };
}

// storyState says where a story stands: running, done or failed, the
// phase now in progress, and the fraction finished across its phases. A
// drill counts two phases even before its restore has started.
export function storyState(story) {
  const expected = story.kind === 'drill' ? 2 : 1;
  const current = story.phases.find((p) => !p.ended) || null;
  const failed = story.phases.some((p) => p.ended && p.outcome !== 'done');
  const complete = !current && (failed || story.phases.length >= expected);
  let sum = 0;
  for (const p of story.phases) sum += p.ended ? 1 : progress(p).fraction;
  return {
    status: failed && !current ? 'failed' : complete ? 'done' : 'running',
    current, fraction: Math.min(1, sum / expected),
    started: story.phases[0].started,
    ended: complete ? story.phases[story.phases.length - 1].ended : null,
  };
}

// activity says what a run is doing to each node right now: stopping,
// waking or failed. Nodes the run is not acting on are absent.
export function activity(story) {
  const out = {};
  if (!story) return out;
  for (const p of story.phases) {
    for (const s of p.tiers.flat()) {
      if (s.status === 'running') out[s.name] = p.kind === 'restore' ? 'waking' : 'stopping';
      else if ((s.status === 'failed' || s.status === 'blocked') && !p.ended) out[s.name] = 'failed';
      else delete out[s.name];
    }
  }
  return out;
}

// elapsed formats the seconds between two times as m:ss.
export function elapsed(from, to) {
  const ms = new Date(to) - new Date(from);
  if (!(ms >= 0)) return '';
  const s = Math.floor(ms / 1000);
  return Math.floor(s / 60) + ':' + String(s % 60).padStart(2, '0');
}
