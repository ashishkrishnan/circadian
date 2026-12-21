import { h, add, clear, clock } from './dom.js';
import { icon } from './icons.js';
import { storyState, progress, elapsed } from './progress.js';

const titles = { drill: 'Drill', shutdown: 'Shutdown', restore: 'Restore' };
const phaseNames = { shutdown: 'Shutting down', restore: 'Restoring' };
const glyphs = { done: 'check', skipped: 'minus', failed: 'x', blocked: 'lock' };
const words = { pending: 'waiting', running: 'in progress', done: 'done', skipped: 'skipped', failed: 'failed', blocked: 'blocked' };

function logLine(rec) {
  let text = rec.event;
  const detail = [rec.outcome, rec.method && rec.outcome === 'done' ? 'via ' + rec.method : '', rec.error].filter(Boolean).join(' ');
  if (rec.event === 'run_start') text = (rec.plan && rec.plan.kind) + ' started' + (rec.reason ? ': ' + rec.reason : '');
  else if (rec.event === 'run_resume') text = 'resumed';
  else if (rec.event === 'node') text = rec.node + ' ' + detail;
  else if (rec.event === 'note') text = rec.node + ' note: ' + rec.message;
  else if (rec.event === 'cut') text = 'outlets of ' + rec.group + ' ' + detail;
  else if (rec.event === 'run_end') text = 'ended: ' + rec.outcome + (rec.error ? ' ' + rec.error : '');
  const kind = rec.outcome === 'failed' || rec.outcome === 'blocked' ? 'bad' : rec.outcome === 'done' ? 'good' : '';
  return h('div', { class: 'line ' + kind }, h('span', { class: 'time' }, clock(rec.time)), ' ', text);
}

// runStage shows a run as it happens: its phases, tiers and steps. Call
// update with a story and its records whenever they change, and tick once
// a second while it runs. Elements are kept between updates, so only what
// changed animates.
export function runStage(options) {
  const opts = options || {};
  const title = h('h2', { class: 'stage-title' });
  const sub = h('p', { class: 'stage-sub' });
  const mark = h('div', { class: 'stage-mark' });
  const fill = h('div', { class: 'bar-fill' });
  const tracks = h('div', { class: 'tracks' });
  const log = h('div', { class: 'log small' });
  const close = opts.onClose ? h('button', { type: 'button', class: 'quiet', 'aria-label': 'Hide this run', onclick: opts.onClose }, icon('x')) : null;
  const el = h('section', { class: 'stage', 'aria-live': 'polite' },
    h('header', { class: 'stage-head' }, mark, h('div', { class: 'grow' }, title, sub), close),
    h('div', { class: 'bar', role: 'progressbar', 'aria-valuemin': '0', 'aria-valuemax': '100' }, fill),
    tracks,
    h('details', { class: 'stage-log' }, h('summary', null, 'Log'), log));

  let shape = '';
  let story = null;
  let logged = -1;
  const stepEls = new Map();
  const trackEls = [];

  function build() {
    stepEls.clear();
    trackEls.length = 0;
    clear(tracks);
    const expected = story.kind === 'drill' ? ['shutdown', 'restore'] : [story.phases[0].kind];
    expected.forEach((kind, i) => {
      const phase = story.phases[i];
      const head = h('div', { class: 'track-head' }, icon(kind === 'restore' ? 'up' : 'down'), h('span', null, kind === 'restore' ? 'Restore' : 'Shut down'), h('span', { class: 'track-count' }));
      const cols = h('ol', { class: 'cols' });
      const track = h('div', { class: 'track' }, head, cols);
      trackEls.push({ track, head, cols, index: i });
      if (!phase) {
        track.dataset.status = 'next';
        add(cols, h('li', { class: 'col ghost' }, 'After the shutdown'));
      } else {
        phase.tiers.forEach((tier, t) => add(cols, column(phase, String(t + 1), tier, 'node')));
        if (phase.cuts.length) add(cols, column(phase, 'Cut', phase.cuts, 'cut'));
      }
      add(tracks, track);
    });
  }

  function column(phase, label, list, type) {
    const col = h('li', { class: 'col' + (type === 'cut' ? ' cut' : '') }, h('span', { class: 'col-name' }, type === 'cut' ? icon('power') : null, label));
    for (const s of list) {
      const glyph = h('span', { class: 'glyph' });
      const time = h('span', { class: 'step-time' });
      const error = h('span', { class: 'step-error' });
      const item = h('div', { class: 'run-step' }, glyph, h('span', { class: 'step-name' }, s.name), time, error);
      stepEls.set(phase.run + '/' + type + '/' + s.name, { item, glyph, time, error, status: '' });
      add(col, item);
    }
    return col;
  }

  function paint(now) {
    const st = storyState(story);
    el.dataset.status = st.status;
    el.dataset.kind = story.kind;
    title.textContent = titles[story.kind] || story.kind;
    const doing = st.current ? phaseNames[st.current.kind] : st.status === 'running' ? 'Starting restore' : st.status === 'done' ? 'Finished' : 'Failed';
    const took = elapsed(st.started, st.ended || now);
    const failure = story.phases.map((p) => p.error).filter(Boolean).pop();
    sub.textContent = [doing, took, st.status === 'failed' ? failure : ''].filter(Boolean).join(' · ');
    if (mark.dataset.status !== st.status) {
      mark.dataset.status = st.status;
      add(clear(mark), st.status === 'running' ? h('span', { class: 'spinner big' }) : icon(st.status === 'done' ? 'check' : 'x'));
    }
    fill.style.setProperty('--p', (st.fraction * 100).toFixed(1) + '%');
    fill.parentElement.setAttribute('aria-valuenow', String(Math.round(st.fraction * 100)));

    for (const el of trackEls) {
      const t = { ...el, phase: story.phases[el.index] };
      if (!t.phase) continue;
      const pr = progress(t.phase);
      t.track.dataset.status = !t.phase.ended ? 'running' : t.phase.outcome === 'done' ? 'done' : 'failed';
      t.head.querySelector('.track-count').textContent = pr.finished + '/' + pr.total;
      let active = !t.phase.ended;
      const cols = [...t.phase.tiers.map((tier) => tier), ...(t.phase.cuts.length ? [t.phase.cuts] : [])];
      cols.forEach((list, i) => {
        const open = list.some((s) => s.status === 'pending' || s.status === 'running');
        t.cols.children[i].classList.toggle('active', active && open);
        if (open) active = false;
      });
      for (const [type, list] of [['node', t.phase.tiers.flat()], ['cut', t.phase.cuts]]) {
        for (const s of list) {
          const e = stepEls.get(t.phase.run + '/' + type + '/' + s.name);
          if (!e) continue;
          if (e.status !== s.status) {
            e.status = s.status;
            e.item.dataset.status = s.status;
            add(clear(e.glyph), s.status === 'running' ? h('span', { class: 'spinner' }) : glyphs[s.status] ? icon(glyphs[s.status]) : h('span', { class: 'dot' }));
            e.item.title = [words[s.status], s.method ? 'via ' + s.method : '', s.note].filter(Boolean).join(' · ');
          }
          e.time.textContent = s.started ? elapsed(s.started, s.ended || (t.phase.ended ? t.phase.ended : now)) : '';
          e.error.textContent = s.status === 'failed' || s.status === 'blocked' || (s.status === 'skipped' && s.error) ? s.error : '';
        }
      }
    }
  }

  return {
    el,
    update(next, records, now) {
      story = next;
      const sig = JSON.stringify(story.phases.map((p) => [p.run, p.tiers.map((t) => t.map((s) => s.name)), p.cuts.map((s) => s.name)])) + story.kind;
      if (sig !== shape) {
        shape = sig;
        build();
      }
      paint(now || new Date());
      const runs = new Set(story.phases.map((p) => p.run));
      const mine = (records || []).filter((r) => runs.has(r.run));
      if (mine.length !== logged) {
        logged = mine.length;
        add(clear(log), mine.map(logLine));
        log.scrollTop = log.scrollHeight;
      }
    },
    tick(now) {
      if (story && storyState(story).status === 'running') paint(now || new Date());
    },
  };
}
