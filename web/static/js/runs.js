import { api } from './api.js';
import { h, add, clear, badge, when, duration, button } from './dom.js';
import { recordLine } from './overview.js';

const outcomeKind = { done: 'good', failed: 'bad', blocked: 'bad', started: 'warn', skipped: '' };

export function runsView(main, ctx, id) {
  if (id) return runDetail(main, ctx, decodeURIComponent(id));
  let onlyDrills = false;
  const body = h('div');
  const filter = h('label', { class: 'check' }, h('input', { type: 'checkbox', onchange: (e) => {
    onlyDrills = e.target.checked;
    draw();
  } }), ' Drills only');
  let runs = [];
  add(main, h('h1', null, 'Runs'), filter, body);

  function draw() {
    const shown = runs.filter((r) => !onlyDrills || r.drill);
    clear(body);
    if (!shown.length) {
      add(body, h('p', { class: 'muted' }, 'No runs yet.'));
      return;
    }
    add(body, h('div', { class: 'scroll' }, h('table', null,
      h('thead', null, h('tr', null, ['Started', 'Kind', 'Reason', 'Outcome', 'Took', 'Problems'].map((t) => h('th', null, t)))),
      h('tbody', null, shown.map((r) => {
        const problems = Object.entries({ ...r.nodes, ...Object.fromEntries(Object.entries(r.cuts).map(([g, s]) => ['outlets of ' + g, s])) })
          .filter(([, s]) => s.outcome === 'failed' || s.outcome === 'blocked').map(([n]) => n);
        return h('tr', { class: 'link', onclick: () => ctx.go('/runs/' + encodeURIComponent(r.run)) },
          h('td', null, when(r.started)),
          h('td', null, r.kind, ' ', r.drill ? badge('drill') : null),
          h('td', null, r.reason),
          h('td', null, badge(r.ended ? r.outcome : 'unfinished', r.ended ? outcomeKind[r.outcome] : 'warn')),
          h('td', null, r.ended ? duration((new Date(r.ended) - new Date(r.started)) / 1000) : ''),
          h('td', null, problems.join(', ')));
      })))));
  }

  async function load() {
    try {
      runs = await api('GET', '/api/runs');
      draw();
    } catch (err) {
      ctx.fail(err);
    }
  }
  load();
  return { onState: load };
}

function runDetail(main, ctx, id) {
  const body = h('div');
  add(main, h('p', null, button('← All runs', () => ctx.go('/runs'), 'quiet')), h('h1', null, 'Run ', h('span', { class: 'mono' }, id)), body);
  async function load() {
    try {
      const [records, runs] = await Promise.all([api('GET', '/api/runs/' + encodeURIComponent(id)), api('GET', '/api/runs')]);
      const run = runs.find((r) => r.run === id);
      clear(body);
      if (run) {
        add(body, h('dl', { class: 'facts' },
          h('dt', null, 'Kind'), h('dd', null, run.kind, ' ', run.drill ? badge('drill') : null),
          h('dt', null, 'Reason'), h('dd', null, run.reason || '—'),
          h('dt', null, 'Started'), h('dd', null, when(run.started)),
          h('dt', null, 'Outcome'), h('dd', null, badge(run.ended ? run.outcome : 'unfinished', run.ended ? outcomeKind[run.outcome] : 'warn'), run.error ? ' ' + run.error : ''),
          run.ended ? [h('dt', null, 'Took'), h('dd', null, duration((new Date(run.ended) - new Date(run.started)) / 1000))] : null),
        h('h2', null, 'Nodes'),
        h('div', { class: 'scroll' }, h('table', null,
          h('thead', null, h('tr', null, ['Node', 'Outcome', 'Method', 'Error'].map((t) => h('th', null, t)))),
          h('tbody', null, Object.entries(run.nodes).map(([n, s]) => h('tr', null,
            h('td', null, n), h('td', null, badge(s.outcome, outcomeKind[s.outcome])), h('td', null, s.method || ''), h('td', null, s.error || '')))))));
      }
      add(body, h('h2', null, 'Journal'), h('div', { class: 'log' }, records.map(recordLine)));
    } catch (err) {
      add(clear(body), h('p', { class: 'error' }, err.message));
    }
  }
  load();
  return { onRecord: (rec) => rec.run === id && load() };
}
