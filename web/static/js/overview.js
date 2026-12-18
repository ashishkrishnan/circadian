import { api } from './api.js';
import { h, add, clear, badge, button, field, input, dialog, clock, when } from './dom.js';

const mainsText = { online: 'on mains', on_battery: 'on battery', unknown: 'unknown' };
const mainsKind = { online: 'good', on_battery: 'warn', unknown: '' };
const stateKind = { up: 'good', down: 'bad', unknown: '' };

export function recordLine(rec) {
  const detail = () => {
    let text = rec.outcome || '';
    if (rec.method && rec.outcome === 'done') text += ' via ' + rec.method;
    if (rec.error) text += ': ' + rec.error;
    return text;
  };
  const kind = rec.outcome === 'failed' || rec.outcome === 'blocked' ? 'bad' : rec.outcome === 'done' ? 'good' : '';
  let text;
  switch (rec.event) {
    case 'run_start': text = (rec.plan && rec.plan.drill ? 'drill ' : '') + (rec.plan ? rec.plan.kind : 'run') + ' ' + rec.run + (rec.reason ? ' (' + rec.reason + ')' : ''); break;
    case 'run_resume': text = 'resuming ' + rec.run; break;
    case 'node': text = '  ' + rec.node.padEnd(14) + detail(); break;
    case 'note': text = '  ' + rec.node.padEnd(14) + 'note: ' + rec.message; break;
    case 'cut': text = '  cut the outlets of ' + rec.group + ': ' + detail(); break;
    case 'run_end': text = 'run ' + rec.outcome + (rec.error ? ': ' + rec.error : ''); break;
    default: text = rec.event;
  }
  return h('div', { class: 'line ' + kind }, h('span', { class: 'time' }, clock(rec.time)), ' ', text);
}

export function tierBoard(tiers, label) {
  if (!tiers || !tiers.length) return h('p', { class: 'muted' }, 'No nodes.');
  return h('ol', { class: 'tiers' }, tiers.map((tier, i) =>
    h('li', { class: 'tier' }, h('span', { class: 'tier-name' }, (label || 'Tier') + ' ' + (i + 1)),
      tier.map((n) => h('span', { class: 'chip' }, n)))));
}

export function overviewView(main, ctx) {
  const banner = h('div');
  const groups = h('div', { class: 'cards' });
  const nodes = h('div');
  const order = h('div', { class: 'two' });
  const live = h('div', { class: 'log', 'aria-live': 'polite' });
  const liveBox = h('section', { class: 'panel hidden' }, h('h2', null, 'Run'), live);
  const logBox = h('div', { class: 'log small' });
  const actions = h('div', { class: 'actions' });
  let restorePlan = null;

  add(main, banner, actions,
    h('section', null, h('h2', null, 'Power groups'), groups),
    liveBox,
    h('section', null, h('h2', null, 'Nodes'), nodes),
    h('section', null, h('h2', null, 'Sequence'), order),
    h('section', null, h('h2', null, 'Power events'), logBox));

  function draw() {
    const s = ctx.snapshot;
    const model = s.model || {};
    clear(banner);
    if (!s.valid) {
      add(banner, h('div', { class: 'banner bad' }, 'The model file has errors, so nothing is being watched. ',
        h('a', { href: '/config', onclick: (e) => {
          e.preventDefault();
          ctx.go('/config');
        } }, 'Fix it in Configure.'),
        h('ul', null, s.problems.filter((p) => p.severity === 'error').slice(0, 5).map((p) => h('li', null, (p.line ? 'line ' + p.line + ': ' : '') + (p.path ? p.path + ': ' : '') + p.message)))));
    } else if (s.sensing_error) {
      add(banner, h('div', { class: 'banner bad' }, h('strong', null, 'The power groups are not being watched, so a power failure would not start the shutdown. '), s.sensing_error));
    } else if (s.phase === 'grace') {
      add(banner, h('div', { class: 'banner warn' }, 'Mains has failed. The shutdown starts when the grace period ends, unless mains returns.'));
    } else if (s.phase === 'down') {
      add(banner, h('div', { class: 'banner bad' }, 'The lab was shut down for a power failure. It is restored when mains returns.'));
    }

    clear(actions);
    if (ctx.can('operator') && s.valid) {
      const busy = !!s.current;
      add(actions, 
        button('Drill…', () => start('drill'), '', { disabled: busy, title: 'Shut down and restore, without cutting outlets' }),
        button('Restore…', () => start('restore'), '', { disabled: busy }),
        button('Shut down…', () => start('shutdown'), 'danger', { disabled: busy }));
      if (busy) add(actions, h('span', { class: 'muted' }, s.current.kind + ' started by ' + s.current.actor + ' at ' + clock(s.current.started)));
    }

    clear(groups);
    const groupNames = Object.keys(model.power_groups || {});
    if (!groupNames.length) add(groups, h('p', { class: 'muted' }, 'No power groups.'));
    for (const name of groupNames) {
      const g = s.groups[name] || { mains: 'unknown' };
      const sense = (model.power_groups[name] || {}).sense;
      const est = g.estimates || {};
      const members = Object.entries(model.nodes || {}).filter(([, n]) => n.power_group === name).map(([n]) => n);
      add(groups, h('div', { class: 'card' },
        h('h3', null, name),
        h('p', null, badge(mainsText[g.mains] || g.mains, mainsKind[g.mains]), ' ', g.low ? badge('battery low', 'bad') : null),
        h('dl', null,
          h('dt', null, 'Sensor'), h('dd', null, sense ? sense.adapter : 'none'),
          est.charge_pct ? [h('dt', null, 'Charge'), h('dd', null, est.charge_pct + ' % (estimate)')] : null,
          est.runtime_sec ? [h('dt', null, 'Runtime'), h('dd', null, Math.round(est.runtime_sec / 60) + ' min (estimate)')] : null,
          h('dt', null, 'Nodes'), h('dd', null, members.join(', ') || 'none'),
          g.at && when(g.at) ? [h('dt', null, 'Read'), h('dd', null, clock(g.at))] : null),
        (g.findings || []).length ? h('ul', { class: 'findings' }, g.findings.map((f) => h('li', null, f))) : null));
    }

    clear(nodes);
    const rows = Object.entries(model.nodes || {}).map(([name, n]) => {
      const st = (s.nodes[name] || {}).state || 'unknown';
      return h('tr', null,
        h('td', null, h('strong', null, name)),
        h('td', null, badge(st, stateKind[st])),
        h('td', { class: 'mono' }, n.address),
        h('td', null, n.power_group || ''),
        h('td', null, n.shutdown ? n.shutdown.adapter : h('span', { class: 'muted' }, 'none')),
        h('td', null, (n.wake || []).map((w) => w.adapter).join(' → ') || h('span', { class: 'muted' }, 'none: waited for')),
        h('td', null, (n.depends_on || []).join(', ')));
    });
    add(nodes, rows.length ? h('div', { class: 'scroll' }, h('table', null,
      h('thead', null, h('tr', null, ['Node', 'State', 'Address', 'Power group', 'Shutdown', 'Wake', 'Depends on'].map((t) => h('th', null, t)))),
      h('tbody', null, rows))) : h('p', { class: 'muted' }, 'No nodes.'));

    const seq = (model.sequence || {});
    const sd = seq.shutdown || {};
    const trig = sd.trigger;
    add(clear(order), 
      h('div', null, h('h3', null, 'Shutdown'),
        h('p', { class: 'muted' }, trig
          ? 'Starts when ' + trig.group + (trig.event === 'onbatt' ? ' has been on battery for ' + (trig.grace_min || 0) + ' min, or its battery is low.' : ' reports a low battery.')
          : 'No trigger: started by hand only.'),
        tierBoard(sd.order),
        sd.then === 'cut_outlets' ? h('p', null, 'Then the UPS outlets are cut.') : null),
      h('div', null, h('h3', null, 'Restore'),
        h('p', { class: 'muted' }, 'Starts when mains is back' + ((seq.restore || {}).settle_sec ? ', after ' + seq.restore.settle_sec + ' s to settle.' : '.')),
        restorePlan ? tierBoard(restorePlan.tiers) : h('p', { class: 'muted' }, s.valid ? 'Loading…' : '')));
    drawLive();
  }

  function drawLive() {
    const cur = ctx.snapshot.current;
    const lastStart = [...ctx.live].reverse().find((r) => r.event === 'run_start' || r.event === 'run_resume');
    const run = (cur && cur.run) || (lastStart && lastStart.run);
    if (!run) {
      liveBox.classList.add('hidden');
      return;
    }
    liveBox.classList.remove('hidden');
    add(clear(live), ctx.live.filter((r) => r.run === run).map(recordLine));
    live.scrollTop = live.scrollHeight;
  }

  function drawLogs() {
    clear(logBox);
    const lines = ctx.logs.slice(-30);
    if (!lines.length) add(logBox, h('p', { class: 'muted' }, 'Nothing yet.'));
    for (const l of lines) add(logBox, h('div', { class: 'line' }, h('span', { class: 'time' }, clock(l.time)), ' ', l.text));
    logBox.scrollTop = logBox.scrollHeight;
  }

  async function loadRestorePlan() {
    if (!ctx.snapshot.valid) return;
    try {
      restorePlan = await api('GET', '/api/plan?kind=restore');
      draw();
    } catch (err) {
      restorePlan = null;
    }
  }

  async function start(kind) {
    const names = Object.keys((ctx.snapshot.model || {}).nodes || {});
    const req = { kind, only: [], reason: '' };
    const chosen = new Set(names);
    const titles = { drill: 'Drill', restore: 'Restore', shutdown: 'Shut down' };
    const ok = await dialog(titles[kind], (close) => {
      const preview = h('div', { class: 'preview' });
      const error = h('p', { class: 'error', role: 'alert' });
      const go = h('button', { type: 'submit', class: kind === 'shutdown' ? 'danger' : 'primary' }, titles[kind]);
      const only = () => (chosen.size === names.length ? [] : [...chosen]);
      let asked = 0;
      const refresh = async () => {
        const mine = ++asked;
        error.textContent = '';
        go.disabled = chosen.size === 0;
        if (chosen.size === 0) return clear(preview);
        try {
          const plan = await api('GET', '/api/plan?kind=' + kind + '&only=' + encodeURIComponent(only().join(',')));
          if (mine !== asked) return;
          go.disabled = false;
          add(clear(preview), tierBoard(plan.tiers),
            (plan.cut_groups || []).length ? h('p', null, 'Then cut the outlets of ' + plan.cut_groups.join(', ') + '.') : null,
            kind === 'drill' ? h('p', { class: 'muted' }, 'A drill shuts these down, then restores them. Outlets are not cut.') : null);
        } catch (err) {
          if (mine !== asked) return;
          clear(preview);
          error.textContent = err.message;
          go.disabled = true;
        }
      };
      refresh();
      return h('form', { onsubmit: (e) => {
        e.preventDefault();
        req.only = only();
        close(true);
      } },
        h('fieldset', null, h('legend', null, 'Nodes'),
          names.map((n) => h('label', { class: 'check' }, h('input', { type: 'checkbox', checked: true, onchange: (e) => {
            if (e.target.checked) chosen.add(n); else chosen.delete(n);
            refresh();
          } }), ' ', n))),
        field(kind === 'shutdown' ? 'Reason (required)' : 'Reason', input('', (v) => (req.reason = v), { required: kind === 'shutdown', placeholder: kind === 'shutdown' ? 'why the lab is going down' : '' })),
        h('h3', null, 'What will run'), preview, error,
        h('div', { class: 'dialog-actions' }, button('Cancel', () => close(false)), go));
    });
    if (!ok) return;
    try {
      ctx.live = [];
      await api('POST', '/api/runs', req);
      ctx.toast(titles[kind] + ' started');
    } catch (err) {
      ctx.fail(err);
    }
  }

  draw();
  drawLogs();
  loadRestorePlan();
  return {
    onState: () => {
      draw();
      loadRestorePlan();
    },
    onRecord: drawLive,
    onLog: drawLogs,
  };
}
