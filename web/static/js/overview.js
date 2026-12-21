import { api } from './api.js';
import { h, add, clear, button, field, input, dialog, clock } from './dom.js';
import { icon, battery, ring } from './icons.js';
import { phases, stories, storyState, activity } from './progress.js';
import { runStage } from './stage.js';

const stateWord = { up: 'Up', down: 'Down', unknown: 'Unknown' };
const actWord = { stopping: 'Stopping', waking: 'Waking', failed: 'Failed' };
const mainsWord = { online: 'On mains', on_battery: 'On battery', unknown: 'Unknown' };

function countdown(ms) {
  const s = Math.max(0, Math.ceil(ms / 1000));
  return Math.floor(s / 60) + ':' + String(s % 60).padStart(2, '0');
}

// flow renders an order as chips joined by arrows: start, tiers, end.
export function flow(start, tiers, end) {
  const parts = [];
  if (start) parts.push(h('span', { class: 'flow-end' }, start));
  for (const tier of tiers || []) parts.push(h('span', { class: 'flow-tier' }, tier.map((n) => h('span', { class: 'chip' }, n))));
  if (end) parts.push(h('span', { class: 'flow-end' }, end));
  const out = [];
  parts.forEach((p, i) => {
    if (i) out.push(icon('arrow', 'flow-arrow'));
    out.push(p);
  });
  return h('div', { class: 'flow' }, out);
}

export function overviewView(main, ctx) {
  const hero = h('section', { class: 'hero' });
  const stageSlot = h('div');
  const map = h('section', { class: 'map', 'aria-label': 'Power' });
  const order = h('section', { class: 'order' });
  const logBox = h('div', { class: 'log small' });
  add(main, hero, stageSlot, map, order,
    h('details', { class: 'events' }, h('summary', null, 'Power events'), logBox));

  let records = [...ctx.live];
  let restorePlan = null;
  let dismissed = ctx.dismissedRun || '';
  let stage = null;
  let mapShape = '';
  let heroShape = '';
  let heroParts = {};
  const tiles = new Map();
  const lanes = new Map();
  const seen = new Set(records.map(recKey));

  function recKey(r) {
    return [r.time, r.run, r.event, r.node || r.group || '', r.outcome || '', r.message || ''].join('|');
  }

  function merge(list) {
    let added = false;
    for (const r of list) {
      const k = recKey(r);
      if (seen.has(k)) continue;
      seen.add(k);
      records.push(r);
      added = true;
    }
    if (added) records.sort((a, b) => new Date(a.time) - new Date(b.time));
    return added;
  }

  function story() {
    const all = stories(phases(records));
    const last = all[all.length - 1];
    if (!last) return null;
    return last.phases[last.phases.length - 1].run === dismissed ? null : last;
  }

  function shutdownTier(model, name) {
    const tiers = ((model.sequence || {}).shutdown || {}).order || [];
    const i = tiers.findIndex((t) => t.includes(name));
    return i < 0 ? 0 : i + 1;
  }

  function drawHero() {
    const s = ctx.snapshot;
    const model = s.model || {};
    const nodes = Object.keys(model.nodes || {});
    const down = nodes.filter((n) => (s.nodes[n] || {}).state === 'down');
    const groups = Object.values(s.groups || {});
    const st = story();
    const running = s.current || (st && storyState(st).status === 'running');
    let tone = 'good', glyph = 'check', head = 'All on mains', sub = nodes.length + (nodes.length === 1 ? ' node' : ' nodes');
    let fix = null, mode = 'idle';
    if (!s.valid) {
      tone = 'bad'; glyph = 'alert'; head = 'Configuration has errors'; sub = 'Nothing is being watched';
      fix = button('Fix', () => ctx.go('/config'), 'primary');
    } else if (running) {
      const kind = s.current ? s.current.kind : st.kind;
      tone = 'busy'; mode = 'run';
      head = { drill: 'Drill running', shutdown: 'Shutting down', restore: 'Restoring' }[kind] || 'Running';
      sub = s.current ? 'by ' + s.current.actor : '';
    } else if (s.phase === 'grace') {
      tone = 'warn'; mode = 'grace'; head = 'Shutdown in'; sub = 'Mains failed';
    } else if (s.phase === 'down') {
      tone = 'bad'; glyph = 'power'; head = 'Lab is down'; sub = 'Restores when mains returns';
    } else if (s.sensing_error) {
      tone = 'bad'; glyph = 'alert'; head = 'Not watching power'; sub = s.sensing_error;
    } else if (groups.some((g) => g.mains === 'on_battery')) {
      tone = 'warn'; glyph = 'bolt'; head = 'On battery'; sub = '';
    } else if (!groups.length || groups.some((g) => g.mains === 'unknown')) {
      tone = 'idle'; glyph = 'alert'; head = 'Power state unknown'; sub = '';
    }
    if (mode === 'idle' && s.valid && s.phase !== 'down' && down.length) sub = down.length + ' of ' + nodes.length + ' down';

    const shape = [tone, mode, glyph, !!fix, ctx.can('operator'), s.valid].join('|');
    if (shape !== heroShape) {
      heroShape = shape;
      heroParts = { head: h('h1', { class: 'hero-head' }), sub: h('p', { class: 'hero-sub' }), time: h('span', { class: 'hero-time' }), ring: null };
      let badge;
      if (mode === 'grace') {
        heroParts.ring = ring(1);
        badge = h('div', { class: 'hero-badge' }, heroParts.ring, icon('bolt'));
      } else if (mode === 'run') {
        badge = h('div', { class: 'hero-badge' }, h('span', { class: 'spinner big' }));
      } else {
        badge = h('div', { class: 'hero-badge' }, icon(glyph));
      }
      const actions = h('div', { class: 'hero-actions' }, fix);
      if (ctx.can('operator') && s.valid) {
        heroParts.buttons = [
          button([icon('play'), 'Drill'], () => start('drill'), '', { title: 'Shut down and restore, without cutting outlets' }),
          button([icon('up'), 'Restore'], () => start('restore')),
          button([icon('power'), 'Shut down'], () => start('shutdown'), 'danger'),
        ];
        add(actions, heroParts.buttons);
      }
      add(clear(hero), badge, h('div', { class: 'grow' }, h('div', { class: 'hero-line' }, heroParts.head, heroParts.time), heroParts.sub), actions);
      hero.dataset.tone = tone;
    }
    heroParts.head.textContent = head;
    heroParts.sub.textContent = sub;
    for (const b of heroParts.buttons || []) b.disabled = !!s.current;
    tick();
  }

  function tick() {
    const s = ctx.snapshot;
    const now = Date.now();
    if (heroParts.time) {
      if (heroParts.ring && s.grace_ends) {
        const left = new Date(s.grace_ends) - now;
        const trig = (((s.model || {}).sequence || {}).shutdown || {}).trigger || {};
        const total = (trig.grace_min || 0) * 60000;
        heroParts.time.textContent = countdown(left);
        heroParts.ring.set(total > 0 ? left / total : 0);
      } else {
        heroParts.time.textContent = '';
      }
    }
    if (stage) stage.tick(new Date(now));
  }

  function drawStage() {
    const st = story();
    if (!st) {
      if (stage) {
        clear(stageSlot);
        stage = null;
      }
      return;
    }
    if (!stage) {
      stage = runStage({ onClose: () => {
        const cur = story();
        if (cur) dismissed = ctx.dismissedRun = cur.phases[cur.phases.length - 1].run;
        drawStage();
        drawMap();
      } });
      add(clear(stageSlot), stage.el);
    }
    stage.update(st, records, new Date());
  }

  function buildMap(model) {
    tiles.clear();
    lanes.clear();
    clear(map);
    const groupNames = Object.keys(model.power_groups || {});
    const nodes = Object.entries(model.nodes || {}).sort(([a], [b]) => (shutdownTier(model, a) || 99) - (shutdownTier(model, b) || 99));
    const laneFor = (name, members) => {
      const rail = h('div', { class: 'rail' });
      for (const [node] of members) {
        const lamp = h('span', { class: 'lamp' });
        const word = h('span', { class: 'node-word' });
        const tier = shutdownTier(model, node);
        const tile = h('button', { type: 'button', class: 'node', onclick: () => details(node) },
          h('span', { class: 'node-top' }, lamp, tier ? h('span', { class: 'node-tier', title: 'Shutdown tier ' + tier }, String(tier)) : null),
          h('span', { class: 'node-name' }, node), word);
        tiles.set(node, { tile, word });
        add(rail, tile);
      }
      if (!members.length) add(rail, h('span', { class: 'muted' }, 'No nodes'));
      if (name === null) {
        add(map, h('div', { class: 'lane loose' }, h('div', { class: 'lane-label' }, 'No power group'), rail));
        return;
      }
      const cell = battery(1);
      const word = h('span', { class: 'ups-word' });
      const extra = h('span', { class: 'ups-extra' });
      const findings = h('ul', { class: 'findings' });
      const ups = h('div', { class: 'ups' }, cell, h('span', { class: 'ups-name' }, name), word, extra);
      const lane = h('div', { class: 'lane' },
        h('div', { class: 'mains' }, icon('plug'), h('span', null, 'Mains')),
        h('div', { class: 'wire in' }), ups, h('div', { class: 'wire out' }), rail, findings);
      lanes.set(name, { lane, word, extra, findings, charge: cell.querySelector('.charge') });
      add(map, lane);
    };
    for (const g of groupNames) laneFor(g, nodes.filter(([, n]) => n.power_group === g));
    const loose = nodes.filter(([, n]) => !groupNames.includes(n.power_group));
    if (loose.length) laneFor(null, loose);
    if (!groupNames.length && !loose.length) add(map, h('p', { class: 'muted' }, 'Nothing configured yet.'));
  }

  function drawMap() {
    const s = ctx.snapshot;
    const model = s.model || {};
    const shape = JSON.stringify([Object.keys(model.power_groups || {}), Object.entries(model.nodes || {}).map(([n, v]) => [n, v.power_group]), ((model.sequence || {}).shutdown || {}).order]);
    if (shape !== mapShape) {
      mapShape = shape;
      buildMap(model);
    }
    const doing = activity(story());
    for (const [name, t] of tiles) {
      const state = (s.nodes[name] || {}).state || 'unknown';
      const act = doing[name] || '';
      if (t.tile.dataset.state !== state) t.tile.dataset.state = state;
      if ((t.tile.dataset.act || '') !== act) t.tile.dataset.act = act;
      t.word.textContent = actWord[act] || stateWord[state] || state;
    }
    for (const [name, l] of lanes) {
      const g = s.groups[name] || { mains: 'unknown' };
      const est = g.estimates || {};
      const mains = g.mains || 'unknown';
      if (l.lane.dataset.mains !== mains) l.lane.dataset.mains = mains;
      l.lane.dataset.low = g.low ? 'yes' : 'no';
      l.word.textContent = g.low ? 'Battery low' : mainsWord[mains] || mains;
      const pct = parseFloat(est.charge_pct);
      l.charge.setAttribute('width', (isNaN(pct) ? (mains === 'unknown' ? 0 : 13) : Math.max(0, Math.min(100, pct)) / 100 * 13).toFixed(1));
      const bits = [];
      if (!isNaN(pct)) bits.push(Math.round(pct) + ' %');
      if (est.runtime_sec) bits.push(Math.round(est.runtime_sec / 60) + ' min');
      l.extra.textContent = bits.join(' · ');
      add(clear(l.findings), (g.findings || []).map((f) => h('li', null, f)));
    }
  }

  function drawOrder() {
    const s = ctx.snapshot;
    const model = s.model || {};
    const seq = model.sequence || {};
    const sd = seq.shutdown || {};
    const trig = sd.trigger;
    const edit = ctx.can('admin') ? h('button', { type: 'button', class: 'quiet iconbtn', 'aria-label': 'Edit the sequence', title: 'Edit', onclick: () => ctx.go('/config/sequence') }, icon('edit')) : null;
    const when = trig
      ? [icon('bolt'), trig.event === 'onbatt' ? (trig.grace_min || 0) + ' min on battery' : 'battery low']
      : [icon('play'), 'by hand'];
    const back = [icon('plug'), 'mains back' + ((seq.restore || {}).settle_sec ? ' + ' + seq.restore.settle_sec + ' s' : '')];
    add(clear(order),
      h('div', { class: 'order-head' }, h('h2', null, 'Sequence'), edit),
      h('div', { class: 'order-row' }, h('span', { class: 'order-name' }, icon('down'), 'Shut down'),
        flow(when, sd.order, sd.then === 'cut_outlets' ? [icon('power'), 'cut outlets'] : null)),
      h('div', { class: 'order-row' }, h('span', { class: 'order-name' }, icon('up'), 'Restore'),
        flow(back, restorePlan ? restorePlan.tiers : [], null)));
  }

  function drawLogs() {
    clear(logBox);
    const lines = ctx.logs.slice(-40);
    if (!lines.length) add(logBox, h('p', { class: 'muted' }, 'Nothing yet.'));
    for (const l of lines) add(logBox, h('div', { class: 'line' }, h('span', { class: 'time' }, clock(l.time)), ' ', l.text));
    logBox.scrollTop = logBox.scrollHeight;
  }

  function draw() {
    drawHero();
    drawStage();
    drawMap();
    drawOrder();
  }

  async function loadRestorePlan() {
    if (!ctx.snapshot.valid) return;
    try {
      restorePlan = await api('GET', '/api/plan?kind=restore');
    } catch (err) {
      restorePlan = null;
    }
    drawOrder();
  }

  async function loadCurrent() {
    const cur = ctx.snapshot.current;
    if (!cur || !cur.run) return;
    try {
      if (merge(await api('GET', '/api/runs/' + encodeURIComponent(cur.run)))) draw();
    } catch (err) {
      // The run shows up through live records instead.
    }
  }

  function details(name) {
    const s = ctx.snapshot;
    const n = ((s.model || {}).nodes || {})[name] || {};
    const state = (s.nodes[name] || {}).state || 'unknown';
    const tier = shutdownTier(s.model || {}, name);
    dialog(name, (close) => h('div', null,
      h('dl', { class: 'facts' },
        h('dt', null, 'State'), h('dd', null, stateWord[state] || state),
        h('dt', null, 'Address'), h('dd', { class: 'mono' }, n.address || '—'),
        h('dt', null, 'Power group'), h('dd', null, n.power_group || '—'),
        h('dt', null, 'Shuts down'), h('dd', null, n.shutdown ? n.shutdown.adapter : '—', tier ? ' · tier ' + tier : ''),
        h('dt', null, 'Wakes'), h('dd', null, (n.wake || []).map((w) => w.adapter).join(' → ') || 'by itself'),
        (n.depends_on || []).length ? [h('dt', null, 'Needs'), h('dd', null, n.depends_on.join(', '))] : null),
      h('div', { class: 'dialog-actions' },
        button('Close', () => close()),
        ctx.can('admin') ? button([icon('edit'), 'Configure'], () => {
          close();
          ctx.go('/config/nodes/' + encodeURIComponent(name));
        }) : null,
        ctx.can('operator') && s.valid && !s.current ? button([icon('play'), 'Drill this node'], () => {
          close();
          start('drill', [name]);
        }, 'primary') : null)));
  }

  async function start(kind, preset) {
    const names = Object.keys((ctx.snapshot.model || {}).nodes || {});
    const req = { kind, only: [], reason: '' };
    const chosen = new Set(preset || names);
    const titles = { drill: 'Drill', restore: 'Restore', shutdown: 'Shut down' };
    const ok = await dialog(titles[kind], (close) => {
      const preview = h('div', { class: 'preview' });
      const error = h('p', { class: 'error', role: 'alert' });
      const go = h('button', { type: 'submit', class: kind === 'shutdown' ? 'danger solid' : 'primary' }, titles[kind]);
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
          add(clear(preview), flow(null, plan.tiers, (plan.cut_groups || []).length ? [icon('power'), 'cut ' + plan.cut_groups.join(', ')] : null),
            kind === 'drill' ? h('p', { class: 'hint' }, 'Then restored. Outlets are not cut.') : null);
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
        h('div', { class: 'toggles', role: 'group', 'aria-label': 'Nodes' },
          names.map((n) => h('label', { class: 'toggle' }, h('input', { type: 'checkbox', checked: chosen.has(n), onchange: (e) => {
            if (e.target.checked) chosen.add(n); else chosen.delete(n);
            refresh();
          } }), h('span', null, n)))),
        preview, error,
        field(kind === 'shutdown' ? 'Reason' : 'Reason (optional)', input('', (v) => (req.reason = v), { required: kind === 'shutdown' })),
        h('div', { class: 'dialog-actions' }, button('Cancel', () => close(false)), go));
    });
    if (!ok) return;
    try {
      dismissed = '';
      await api('POST', '/api/runs', req);
    } catch (err) {
      ctx.fail(err);
    }
  }

  const timer = setInterval(tick, 1000);
  draw();
  drawLogs();
  loadRestorePlan();
  loadCurrent();
  return {
    onState: () => {
      draw();
      loadRestorePlan();
      loadCurrent();
    },
    onRecord: (rec) => {
      if (rec.event === 'run_start') dismissed = '';
      merge([rec]);
      drawHero();
      drawStage();
      drawMap();
    },
    onLog: drawLogs,
    leave: () => {
      clearInterval(timer);
    },
  };
}
