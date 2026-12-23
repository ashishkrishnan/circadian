import { api } from './api.js';
import { icon, svg } from './icons.js';
import { h, add, clear, badge, button, field, input, select, dialog } from './dom.js';
import { ask, confirmBox } from './admin.js';
import * as d from './draft.js';

const sections = [
  ['nodes', 'Nodes', 'server'], ['power_groups', 'Power groups', 'bolt'],
  ['devices', 'Devices', 'chip'], ['sequence', 'Sequence', 'list'], ['controller', 'Controller', 'sliders'],
];
const pages = { map: 'Map', notify: 'Notifications', discover: 'Scan the network', yaml: 'circadian.yml' };
const kinds = { nodes: 'Node', power_groups: 'Power group', devices: 'Device' };
const readyWord = { tcp: 'port', http: 'HTTP', container_health: 'container', truenas_pools: 'pools' };
const readyKinds = [
  ['tcp', 'TCP port answers'], ['http', 'HTTP URL answers'],
  ['container_health', 'container is healthy'], ['truenas_pools', 'TrueNAS pools are'],
];

export function configView(main, ctx, sub) {
  const admin = ctx.can('admin');
  let base = d.blank(ctx.snapshot.model);
  let draft = d.clone(base);
  let source = ctx.snapshot.source;
  let yamlText = source;
  let problems = ctx.snapshot.problems || [];
  const known = (key) => key in pages || sections.some(([k]) => k === key);
  let section = 'nodes';
  let tab = 'nodes';
  let stale = false;
  let checkTimer = null;
  let sel = null;
  let summaries = [];
  const picked = {};
  const opened = new Set();

  function open(path) {
    const [key, name] = (path || '').split('/');
    section = known(key) ? key : 'nodes';
    if (!(section in pages)) tab = section;
    if (name) picked[section] = decodeURIComponent(name);
  }
  open(sub);

  function show(key) {
    open(key);
    history.replaceState(null, '', '/config/' + key);
    drawBar();
    drawTabs();
    drawPanel();
  }

  const bar = h('div', { class: 'savebar' });
  const tabs = h('div', { class: 'tabs', role: 'tablist' });
  const issues = h('div');
  const panel = h('div', { class: 'panel' });
  add(main, h('h1', null, 'Configure'),
    admin ? null : h('p', { class: 'banner' }, 'You can look, but only an admin can save changes.'),
    bar, issues, tabs, panel);

  const dirty = () => !d.same(d.prune(draft), d.prune(base));

  // touch records a change that needs no redraw, such as typing.
  function touch() {
    for (const refresh of summaries) refresh();
    drawBar();
    clearTimeout(checkTimer);
    checkTimer = setTimeout(check, 400);
  }

  // redraw records a change to the structure of the form.
  function redraw() {
    drawTabs();
    drawPanel();
    touch();
  }

  async function check() {
    try {
      const res = await api('POST', '/api/model/check', { model: d.prune(draft) });
      problems = res.problems;
    } catch (err) {
      problems = [{ severity: 'error', message: err.message }];
    }
    drawIssues();
    drawTabs();
  }

  function drawBar() {
    clear(bar);
    const changed = dirty();
    add(bar, 
      h('span', null, changed ? badge('unsaved changes', 'warn') : badge('saved', 'good')),
      stale ? h('span', { class: 'error' }, 'The file changed on disk since you started. Saving replaces it with what is here.') : null,
      h('span', { class: 'grow' }),
      toolButton('map', 'graph', 'Map'),
      admin ? toolButton('discover', 'search', 'Scan network') : null,
      toolButton('yaml', 'file', 'YAML'),
      admin ? button('Discard', () => {
        draft = d.clone(base);
        stale = false;
        redraw();
      }, '', { disabled: !changed }) : null,
      admin ? button('Save…', save, 'primary', { disabled: !changed }) : null);
  }

  function toolButton(key, glyph, text) {
    return h('button', { type: 'button', class: 'tool' + (section === key ? ' here' : ''), onclick: () => show(section === key ? tab : key) }, icon(glyph), text);
  }

  function drawIssues() {
    clear(issues);
    if (!problems.length) return;
    const errors = problems.filter((p) => p.severity === 'error');
    add(issues, h('div', { class: 'banner ' + (errors.length ? 'bad' : 'warn') },
      h('strong', null, errors.length ? 'This cannot be saved yet:' : 'Worth a look:'),
      h('ul', null, problems.map((p) => h('li', null,
        p.path ? h('a', { href: '#', onclick: (e) => {
          e.preventDefault();
          jump(p.path);
        } }, p.path) : null,
        p.path ? ': ' : '', p.message)))));
  }

  function jump(path) {
    const parts = path.split(/[.[]/);
    if (parts[1] && parts[0] in kinds) picked[parts[0]] = parts[1];
    show(parts[0] === 'observe' ? 'controller' : known(parts[0]) ? parts[0] : tab);
  }

  function drawTabs() {
    const sizes = {
      power_groups: Object.keys(draft.power_groups || {}).length, nodes: Object.keys(draft.nodes || {}).length,
      devices: Object.keys(draft.devices || {}).length, sequence: (((draft.sequence || {}).shutdown || {}).order || []).length,
      notify: Object.keys(draft.notify || {}).length,
    };
    add(clear(tabs), sections.map(([key, title, glyph]) => {
      const count = key === 'controller'
        ? d.problemsFor(problems, 'controller').length + d.problemsFor(problems, 'observe').length
        : d.problemsFor(problems, key).length;
      return h('button', { type: 'button', role: 'tab', class: key === section ? 'here' : '', 'aria-selected': key === section ? 'true' : 'false', onclick: () => show(key) },
        icon(glyph), title, key in sizes ? h('span', { class: 'tab-size' }, String(sizes[key])) : null,
        count ? h('span', { class: 'count', title: count + (count === 1 ? ' problem' : ' problems') }, String(count)) : null);
    }));
  }

  function drawPanel() {
    clear(panel);
    summaries = [];
    if (section in pages) {
      add(panel, h('div', { class: 'page-head' }, h('h2', null, pages[section]), h('span', { class: 'grow' }),
        h('button', { type: 'button', class: 'quiet pick', onclick: () => show(tab) }, 'Done')));
    }
    const views = { map: mapPanel, power_groups: groupsPanel, nodes: nodesPanel, devices: devicesPanel, sequence: sequencePanel, notify: notifyPanel, controller: controllerPanel, discover: discoverPanel, yaml: yamlPanel };
    add(panel, views[section]());
    if (!admin) for (const el of panel.querySelectorAll('input, select, textarea, button:not(.pick)')) el.disabled = true;
  }

  async function save() {
    let message = '';
    const ok = await dialog('Save the configuration', (close) => h('form', { onsubmit: (e) => {
      e.preventDefault();
      close(true);
    } },
      h('p', null, 'The file is checked, written, and committed if it is in a git repository. circadian starts using it at once.'),
      field('What changed (optional)', input('', (v) => (message = v), { autofocus: true, placeholder: 'used as the commit message' })),
      h('div', { class: 'dialog-actions' }, button('Cancel', () => close(false)), h('button', { type: 'submit', class: 'primary' }, 'Save'))));
    if (!ok) return;
    try {
      const res = await api('PUT', '/api/model', { model: d.prune(draft), message });
      problems = res.problems || [];
      if (!res.saved) {
        drawIssues();
        drawTabs();
        ctx.toast('Not saved: the configuration has errors.', 'bad');
        return;
      }
      await adopt();
      let note = res.committed ? 'Saved and committed.' : 'Saved.';
      if (res.rewritten) note += ' The file had to be rewritten whole, so its comments are gone.';
      if (res.git_error) note += ' The git commit failed: ' + res.git_error;
      ctx.toast(note, res.git_error || res.rewritten ? 'bad' : 'good');
    } catch (err) {
      ctx.fail(err);
    }
  }

  // adopt takes the server's file as the new starting point.
  async function adopt() {
    await ctx.refresh();
    base = d.blank(ctx.snapshot.model);
    draft = d.clone(base);
    source = ctx.snapshot.source;
    yamlText = source;
    problems = ctx.snapshot.problems || [];
    stale = false;
    drawBar();
    drawIssues();
    drawTabs();
    drawPanel();
  }

  // ---- shared pieces ----

  function rename(kind, key, map, from, fn) {
    return input(from, () => {}, { class: 'name', onchange: (e) => {
      const to = e.target.value.trim();
      if (to === from) return;
      if (!d.NAME.test(to) || to in map) {
        ctx.toast(to in map ? 'There is already a ' + kind + ' called ' + to + '.' : 'A name is lowercase letters, digits and dashes.', 'bad');
        e.target.value = from;
        return;
      }
      fn(draft, from, to);
      picked[key] = to;
      if (sel && sel.key === key && sel.name === from) sel.name = to;
      redraw();
    } });
  }

  async function create(map, kindName, make) {
    const name = await ask('New ' + kindName, 'Name (lowercase letters, digits, dashes)');
    if (!name) return '';
    if (!d.NAME.test(name) || name in map) {
      ctx.toast('That name is taken or not valid.', 'bad');
      return '';
    }
    make(name);
    return name;
  }

  // fold is a section that shows one line until it is opened.
  function fold(key, title, summary, ...body) {
    const sum = h('span', { class: 'fold-sum' }, summary());
    summaries.push(() => (sum.textContent = summary()));
    return h('details', { class: 'fold', open: opened.has(key), ontoggle: (e) => (e.target.open ? opened.add(key) : opened.delete(key)) },
      h('summary', null, h('span', { class: 'fold-title' }, title), sum), h('div', { class: 'fold-body' }, body));
  }

  function master(key, map, kindName, add, form) {
    const names = Object.keys(map);
    if (!names.includes(picked[key])) picked[key] = names[0];
    const list = h('div', { class: 'list' }, names.map((name) =>
      h('button', { type: 'button', class: 'pick' + (name === picked[key] ? ' here' : ''), onclick: () => {
        picked[key] = name;
        drawPanel();
      } }, name, d.problemsFor(problems, key + '.' + name).length ? h('span', { class: 'count' }, '!') : null)),
    admin ? button('+ Add ' + kindName, async () => {
      const name = await create(map, kindName, add);
      if (!name) return;
      picked[key] = name;
      redraw();
    }, 'quiet') : null);
    return h('div', { class: 'master' }, list,
      h('div', { class: 'detail' }, picked[key] ? form(picked[key], map[picked[key]]) : h('p', { class: 'muted' }, 'Nothing here yet.')));
  }

  function adapterEditor(role, get, set, allowNone) {
    const box = h('div', { class: 'adapter' });
    const known = ctx.adapters[role] || [];
    const draw = () => {
      const entry = get();
      const name = entry ? entry.adapter : '';
      const info = known.find((a) => a.name === name);
      const names = known.map((a) => a.name);
      if (name && !names.includes(name)) names.push(name);
      const choices = [...(allowNone ? [['', '— none —']] : []), ...names, ['__other', 'other…']];
      add(clear(box), 
        field('Adapter', select(name, choices, async (picked) => {
          if (picked === '__other') picked = (await ask('Adapter name', 'Name')) || name;
          if (!picked) set(undefined);
          else {
            const keep = (known.find((a) => a.name === picked) || { options: [] }).options.map((o) => o.key);
            const next = { adapter: picked };
            for (const [k, v] of Object.entries(entry || {})) if (keep.includes(k)) next[k] = v;
            set(next);
          }
          draw();
          touch();
        }), info ? info.about : null));
      if (!entry) return;
      const optionRow = (key, about, secret, required, removable) => h('div', { class: 'option' },
        h('label', null, h('span', { class: 'label mono' }, key, required ? ' *' : ''),
          h('input', { type: 'text', value: d.formatValue(entry[key]), placeholder: about || '', spellcheck: 'false', oninput: (e) => {
            const v = d.parseValue(e.target.value, undefined, secret);
            if (v === '') delete entry[key]; else entry[key] = v;
            touch();
          } })),
        removable ? button('✕', () => {
          delete entry[key];
          draw();
          touch();
        }, 'quiet', { title: 'Remove ' + key, 'aria-label': 'Remove ' + key }) : null);
      const listed = info ? info.options : [];
      const shown = listed.filter((o) => o.required || o.key in entry);
      const more = listed.filter((o) => !shown.includes(o));
      add(box, shown.map((o) => optionRow(o.key, o.about, o.secret, o.required, !o.required)));
      const extra = Object.keys(entry).filter((k) => k !== 'adapter' && !listed.some((o) => o.key === k));
      add(box, extra.map((k) => optionRow(k, '', false, false, true)));
      if (shown.some((o) => o.secret)) add(box, h('p', { class: 'hint' }, 'Never type a secret here. Write env://NAME or file://path and keep the secret on the controller.'));
      add(box, select('', [['', '+ option'], ...more.map((o) => [o.key, o.key + (o.about ? ': ' + o.about : '')]), ['__other', 'other…']], async (key) => {
        if (key === '__other') key = await ask('Option name', 'Name');
        if (key && key !== 'adapter') entry[key] = entry[key] ?? '';
        draw();
        const row = [...box.querySelectorAll('.option')].find((el) => el.querySelector('.label').textContent.trim() === key);
        if (row) row.querySelector('input').focus();
      }, { class: 'more', 'aria-label': 'Add an option' }));
    };
    draw();
    return box;
  }

  function tierEditor(getTiers, setTiers, path) {
    const box = h('div');
    const move = (name, to) => {
      setTiers(d.moveNode(getTiers(), name, to).filter((tier) => tier.length));
      draw();
      touch();
    };
    const zone = (index, title, names, extraClass) => {
      const el = h('div', { class: 'tier drop ' + (extraClass || ''), ondragover: (e) => {
        e.preventDefault();
        el.classList.add('over');
      }, ondragleave: () => el.classList.remove('over'), ondrop: (e) => {
        e.preventDefault();
        el.classList.remove('over');
        const name = e.dataTransfer.getData('text/plain');
        if (name in draft.nodes) move(name, index);
      } }, h('span', { class: 'tier-name' }, title),
      names.map((name) => h('span', { class: 'chip', draggable: admin, ondragstart: (e) => e.dataTransfer.setData('text/plain', name) },
        index > 0 ? button('‹', () => move(name, index - 1), 'chipbtn', { title: 'Earlier tier', 'aria-label': 'Move ' + name + ' to an earlier tier' }) : null,
        name,
        index >= 0 ? button('›', () => move(name, index + 1), 'chipbtn', { title: 'Later tier', 'aria-label': 'Move ' + name + ' to a later tier' }) : null,
        index >= 0 ? button('✕', () => move(name, -1), 'chipbtn', { title: 'Take out of the order', 'aria-label': 'Take ' + name + ' out of the order' })
          : button('+', () => move(name, getTiers().length), 'chipbtn', { title: 'Add as a new tier', 'aria-label': 'Add ' + name + ' as a new tier' }))));
      return el;
    };
    const draw = () => {
      const tiers = getTiers();
      const loose = d.unplaced(draft, tiers);
      add(clear(box), 
        h('div', { class: 'board' }, tiers.map((tier, i) => zone(i, 'Tier ' + (i + 1), tier)), zone(tiers.length, 'New tier', [], 'new')),
        loose.length ? zone(-1, 'Not in the order', loose, 'pool') : null,
        d.problemsFor(problems, path).map((p) => h('p', { class: 'error' }, p.message)),
        h('p', { class: 'hint' }, 'Drag a node to another tier, or use its arrows. Tiers run in order; nodes in one tier run together.'));
    };
    draw();
    return box;
  }

  const number = (value, set, attrs) => h('input', { type: 'number', value: value ?? '', min: '0', step: 'any', oninput: (e) => {
    set(e.target.value === '' ? undefined : Number(e.target.value));
    touch();
  }, ...attrs });

  const remove = (text, fn) => (admin ? h('p', { class: 'right' }, button(text, fn, 'quiet danger')) : null);

  // ---- panels ----

  function groupForm(name, group) {
    return h('div', null,
      field('Name', rename('power group', 'power_groups', draft.power_groups, name, d.renameGroup)),
      h('h3', null, 'Sensor'),
      h('p', { class: 'hint' }, 'How circadian learns whether this group has mains power.'),
      adapterEditor('sense', () => group.sense, (v) => (v ? (group.sense = v) : delete group.sense), true),
      h('label', { class: 'check' }, h('input', { type: 'checkbox', checked: !!group.can_cut_outlets, onchange: (e) => {
        group.can_cut_outlets = e.target.checked;
        touch();
      } }), ' The UPS can cut its outlets and restore them when mains returns'),
      remove('Delete this power group', async () => {
        if (!(await confirmBox('Delete ' + name + '?', 'Nodes in it are left without a power group.', 'Delete'))) return;
        d.deleteGroup(draft, name);
        redraw();
      }));
  }

  function groupsPanel() {
    return master('power_groups', draft.power_groups, 'power group', (name) => (draft.power_groups[name] = {}), groupForm);
  }

  function nodeForm(name, node) {
    node.wake ||= [];
    node.ready ||= [];
    node.depends_on ||= [];
    const others = Object.keys(draft.nodes).filter((n) => n !== name);
    const wakeList = h('div');
    const drawWake = () => add(clear(wakeList),
      node.wake.map((entry, i) => h('div', { class: 'step' },
        h('div', { class: 'step-head' }, h('strong', null, node.wake.length > 1 ? 'Try ' + (i + 1) : 'Method'), h('span', { class: 'grow' }),
          node.wake.length > 1 ? button('↑', () => {
            [node.wake[i - 1], node.wake[i]] = [node.wake[i], node.wake[i - 1]];
            drawWake();
            touch();
          }, 'quiet', { disabled: i === 0, 'aria-label': 'Try earlier' }) : null,
          node.wake.length > 1 ? button('↓', () => {
            [node.wake[i + 1], node.wake[i]] = [node.wake[i], node.wake[i + 1]];
            drawWake();
            touch();
          }, 'quiet', { disabled: i === node.wake.length - 1, 'aria-label': 'Try later' }) : null,
          button('✕', () => {
            node.wake.splice(i, 1);
            drawWake();
            touch();
          }, 'quiet', { 'aria-label': 'Remove method ' + (i + 1) })),
        adapterEditor('wake', () => node.wake[i], (v) => (node.wake[i] = v || { adapter: '' }), false))),
      button('+ wake method', () => {
        node.wake.push({ adapter: 'autopoweron' });
        drawWake();
        touch();
      }, 'quiet'));
    drawWake();

    const readyList = h('div');
    const drawReady = () => add(clear(readyList),
      node.ready.map((check, i) => {
        const kind = Object.keys(check)[0] || 'tcp';
        return h('div', { class: 'option' },
          select(kind, readyKinds, (k) => {
            node.ready[i] = { [k]: k === 'truenas_pools' ? 'ONLINE' : k === 'tcp' ? 22 : '' };
            drawReady();
            touch();
          }),
          h('input', { type: kind === 'tcp' ? 'number' : 'text', value: check[kind] ?? '', disabled: kind === 'truenas_pools', 'aria-label': 'Value', oninput: (e) => {
            node.ready[i] = { [kind]: kind === 'tcp' ? Number(e.target.value) || '' : e.target.value };
            touch();
          } }),
          button('✕', () => {
            node.ready.splice(i, 1);
            drawReady();
            touch();
          }, 'quiet', { 'aria-label': 'Remove check' }));
      }),
      button('+ check', () => {
        node.ready.push({ tcp: 22 });
        drawReady();
        touch();
      }, 'quiet'));
    drawReady();

    return h('div', { class: 'form' },
      h('div', { class: 'grid' },
        field('Name', rename('node', 'nodes', draft.nodes, name, d.renameNode)),
        field('Address', input(node.address, (v) => {
          node.address = v;
          touch();
        }, { placeholder: 'IP address or host name' })),
        field('Power group', select(node.power_group || '', [['', '— none —'], ...Object.keys(draft.power_groups)], (v) => {
          node.power_group = v;
          section === 'map' ? redraw() : touch();
        }))),
      fold('shutdown', 'Shutdown', () => (node.shutdown ? node.shutdown.adapter : 'not set'),
        adapterEditor('shutdown', () => node.shutdown, (v) => (v ? (node.shutdown = v) : delete node.shutdown), true)),
      fold('wake', 'Wake', () => node.wake.map((w) => w.adapter).join(', then ') || 'only waits',
        h('p', { class: 'hint' }, 'Tried in order until the node is ready. With none, circadian only waits for the node.'),
        wakeList),
      fold('ready', 'Ready when', () => node.ready.map((c) => {
        const kind = Object.keys(c)[0];
        return readyWord[kind] + ' ' + c[kind];
      }).join(', ') || 'port 22',
        h('p', { class: 'hint' }, 'All of these must pass for the node to count as up. With none, port 22 is checked.'),
        readyList),
      fold('depends', 'Depends on', () => node.depends_on.join(', ') || 'nothing',
        h('p', { class: 'hint' }, 'These are up before this node is woken, and still up while it shuts down.'),
        others.length ? h('div', { class: 'checks' }, others.map((n) => h('label', { class: 'check' }, h('input', { type: 'checkbox', checked: node.depends_on.includes(n), onchange: (e) => {
          if (e.target.checked && d.needs(draft.nodes, n, name)) {
            e.target.checked = false;
            return ctx.toast(n + ' already depends on ' + name + '.', 'bad');
          }
          node.depends_on = e.target.checked ? [...node.depends_on, n] : node.depends_on.filter((x) => x !== n);
          section === 'map' ? redraw() : touch();
        } }), ' ', n))) : h('p', { class: 'muted' }, 'No other nodes.')),
      fold('watts', 'Power draw', () => (node.watts_query ? 'measured' : node.watts ? node.watts + ' W' : 'not set'),
        h('div', { class: 'grid' },
          field('Watts', number(node.watts, (v) => (v === undefined ? delete node.watts : (node.watts = v))), 'Used when nothing is measured.'),
          field('Prometheus query', input(node.watts_query, (v) => {
            node.watts_query = v;
            touch();
          }, { spellcheck: 'false' }), 'A PromQL expression that returns watts.'))),
      remove('Delete this node', async () => {
        if (!(await confirmBox('Delete ' + name + '?', 'It is also taken out of the order and of other nodes\' dependencies.', 'Delete'))) return;
        d.deleteNode(draft, name);
        redraw();
      }));
  }

  function nodesPanel() {
    return master('nodes', draft.nodes, 'node', (name) => (draft.nodes[name] = { address: '' }), nodeForm);
  }

  function deviceForm(name) {
    const users = d.deviceUsers(draft, name);
    return h('div', null,
      h('p', { class: 'hint' }, 'Things a node\'s shutdown or wake goes through, such as a KVM or a smart plug.'),
      field('Name', rename('device', 'devices', draft.devices, name, d.renameDevice)),
      adapterEditor('device', () => draft.devices[name], (v) => (draft.devices[name] = v || { adapter: '' }), false),
      h('p', { class: 'muted' }, users.length ? 'Used by ' + users.join(', ') + '.' : 'Not used by any node.'),
      remove('Delete this device', async () => {
        if (users.length && !(await confirmBox('Delete ' + name + '?', users.join(', ') + ' still use it and will stop validating.', 'Delete'))) return;
        delete draft.devices[name];
        redraw();
      }));
  }

  function devicesPanel() {
    return master('devices', draft.devices, 'device', (name) => (draft.devices[name] = { adapter: 'ping', address: '' }), deviceForm);
  }

  // mapPanel draws the lab as a graph: a lane for each power group, and
  // nodes from left to right in the order they are restored.
  function mapPanel() {
    const nodes = draft.nodes;
    const maps = { nodes, power_groups: draft.power_groups, devices: draft.devices };
    if (sel && !(sel.name in maps[sel.key])) sel = null;
    const pick = (key, name) => {
      sel = sel && sel.key === key && sel.name === name ? null : { key, name };
      drawPanel();
    };
    const here = (key, name) => (sel && sel.key === key && sel.name === name ? ' here' : '');
    const bad = (key, name) => (d.problemsFor(problems, key + '.' + name).length ? h('span', { class: 'count' }, '!') : null);

    const depth = d.depths(nodes);
    const columns = Math.max(1, ...Object.values(depth).map((n) => n + 1));
    const tier = {};
    (draft.sequence.shutdown.order || []).forEach((names, i) => names.forEach((n) => (tier[n] = i + 1)));
    const laneOf = (name) => (nodes[name].power_group in draft.power_groups ? nodes[name].power_group : '');
    const lanes = Object.keys(draft.power_groups);
    if (Object.keys(nodes).some((n) => laneOf(n) === '')) lanes.push('');

    const links = svg('svg', { class: 'topo-links', 'aria-hidden': 'true' });
    const topo = h('div', { class: 'topo' });
    let linking = null;

    const link = (from, to) => {
      if (from === to || nodes[to].depends_on?.includes(from)) return;
      if (d.needs(nodes, from, to)) return ctx.toast(from + ' already depends on ' + to + '.', 'bad');
      nodes[to].depends_on = [...(nodes[to].depends_on || []), from];
      redraw();
    };
    const point = (e) => {
      const box = topo.getBoundingClientRect();
      return [e.clientX - box.left, e.clientY - box.top];
    };
    const curve = (x1, y1, x2, y2) => {
      const bend = Math.max(24, Math.abs(x2 - x1) / 2);
      return `M${x1} ${y1}C${x1 + bend} ${y1} ${x2 - bend} ${y2} ${x2} ${y2}`;
    };
    const card = (name) => topo.querySelector('[data-node="' + name + '"]');
    const edge = (el, side) => {
      const box = topo.getBoundingClientRect();
      const r = el.getBoundingClientRect();
      return [(side === 'right' ? r.right : r.left) - box.left, r.top + r.height / 2 - box.top];
    };
    const drawLinks = () => {
      const box = topo.getBoundingClientRect();
      links.setAttribute('viewBox', `0 0 ${box.width} ${box.height}`);
      links.replaceChildren();
      for (const [name, node] of Object.entries(nodes)) {
        for (const dep of node.depends_on || []) {
          if (!nodes[dep]) continue;
          const [x1, y1] = edge(card(dep), 'right');
          const [x2, y2] = edge(card(name), 'left');
          const on = sel && sel.key === 'nodes' && (sel.name === name || sel.name === dep);
          const path = curve(x1, y1, x2 - 6, y2);
          links.append(svg('path', { class: 'link' + (on ? ' on' : ''), d: path }),
            svg('path', { class: 'link-tip' + (on ? ' on' : ''), d: `M${x2} ${y2}l-8 -4.5v9z` }));
          if (!admin) continue;
          const hit = svg('path', { class: 'link-hit', d: path }, svg('title', null, name + ' depends on ' + dep + '. Click to remove.'));
          hit.addEventListener('click', () => {
            node.depends_on = node.depends_on.filter((n) => n !== dep);
            redraw();
          });
          links.append(hit);
        }
      }
    };

    const nodeCard = (name) => {
      const handle = admin ? h('span', { class: 'handle', title: 'Drag to the node that needs ' + name, onpointerdown: (e) => {
        e.preventDefault();
        e.stopPropagation();
        linking = name;
        handle.setPointerCapture(e.pointerId);
        topo.classList.add('linking');
      }, onpointermove: (e) => {
        if (linking !== name) return;
        const [x, y] = point(e);
        const [x1, y1] = edge(card(name), 'right');
        let wire = links.querySelector('.pull');
        if (!wire) links.append((wire = svg('path', { class: 'link pull' })));
        wire.setAttribute('d', curve(x1, y1, x, y));
      }, onpointerup: (e) => {
        if (linking !== name) return;
        linking = null;
        topo.classList.remove('linking');
        const target = document.elementFromPoint(e.clientX, e.clientY)?.closest('[data-node]');
        if (target) link(name, target.dataset.node); else drawLinks();
      }, onclick: (e) => e.stopPropagation() }) : null;
      return h('button', { type: 'button', class: 'tnode pick' + here('nodes', name), 'data-node': name, draggable: admin,
        ondragstart: (e) => (linking ? e.preventDefault() : e.dataTransfer.setData('text/plain', name)), onclick: () => pick('nodes', name) },
        h('span', { class: 'tnode-name' }, name, bad('nodes', name)),
        h('span', { class: 'tnode-sub mono' }, nodes[name].address || 'no address'),
        tier[name] ? h('span', { class: 'tnode-tier', title: 'Shut down in tier ' + tier[name] }, icon('down'), String(tier[name])) : null,
        handle);
    };

    const lane = (group) => {
      const el = h('div', { class: 'trow', ondragover: (e) => {
        e.preventDefault();
        el.classList.add('over');
      }, ondragleave: () => el.classList.remove('over'), ondrop: (e) => {
        e.preventDefault();
        const name = e.dataTransfer.getData('text/plain');
        if (!(name in nodes) || laneOf(name) === group) return el.classList.remove('over');
        if (group) nodes[name].power_group = group; else delete nodes[name].power_group;
        redraw();
      } },
      group ? h('button', { type: 'button', class: 'tups pick' + here('power_groups', group), onclick: () => pick('power_groups', group) },
        icon('battery'), h('span', { class: 'tnode-name' }, group, bad('power_groups', group)),
        h('span', { class: 'tnode-sub' }, (draft.power_groups[group].sense || {}).adapter || 'no sensor'))
        : h('div', { class: 'tups none' }, h('span', { class: 'tnode-sub' }, 'No power group')),
      h('div', { class: 'tcells' }, Array.from({ length: columns }, (_, i) =>
        h('div', { class: 'tcell' }, Object.keys(nodes).filter((n) => laneOf(n) === group && depth[n] === i).map(nodeCard)))));
      return el;
    };

    const adder = (key, kindName, make) => (admin ? button('+ ' + kindName, async () => {
      const name = await create(maps[key], kindName.toLowerCase(), make);
      if (!name) return;
      sel = { key, name };
      redraw();
    }, 'quiet') : null);

    add(topo,
      h('div', { class: 'topo-head' }, h('span', null, 'Power'), h('span', { class: 'topo-order' }, 'Wakes first', icon('arrow'), 'wakes last')),
      lanes.map(lane),
      lanes.length ? null : h('p', { class: 'muted' }, 'Nothing here yet. Add a power group, then the nodes it feeds.'),
      h('div', { class: 'trow devices' }, h('div', { class: 'tups none' }, h('span', { class: 'tnode-sub' }, 'Devices')),
        h('div', { class: 'chips' }, Object.keys(draft.devices).map((name) =>
          h('button', { type: 'button', class: 'tdev pick' + here('devices', name), onclick: () => pick('devices', name) },
            icon('chip'), name, bad('devices', name))),
        Object.keys(draft.devices).length ? null : h('span', { class: 'muted small' }, 'No KVMs or plugs.'))),
      links);
    new ResizeObserver(drawLinks).observe(topo);

    const forms = { nodes: nodeForm, power_groups: groupForm, devices: deviceForm };
    return h('div', { class: 'topo-wrap' + (sel ? ' split' : '') },
      h('div', { class: 'topo-side' },
        h('div', { class: 'topo-scroll' }, topo),
        h('div', { class: 'topo-foot' },
          adder('nodes', 'Node', (name) => (nodes[name] = { address: '', power_group: Object.keys(draft.power_groups)[0] })),
          adder('power_groups', 'Power group', (name) => (draft.power_groups[name] = {})),
          adder('devices', 'Device', (name) => (draft.devices[name] = { adapter: 'ping', address: '' })),
          h('span', { class: 'grow' }),
          admin ? h('span', { class: 'hint' }, 'Drag a node\'s dot to the node that needs it. Click a line to remove it.') : null)),
      sel ? h('aside', { class: 'inspector' },
        h('div', { class: 'page-head' }, h('span', { class: 'label' }, kinds[sel.key]), h('span', { class: 'grow' }),
          h('button', { type: 'button', class: 'quiet pick', 'aria-label': 'Close', onclick: () => pick(sel.key, sel.name) }, '✕')),
        forms[sel.key](sel.name, maps[sel.key][sel.name])) : null);
  }

  function sequencePanel() {
    const sd = draft.sequence.shutdown;
    const rs = draft.sequence.restore;
    const groups = Object.keys(draft.power_groups);
    const explicit = Array.isArray(rs.order);
    return h('div', null,
      h('h3', null, 'When the power fails'),
      h('label', { class: 'check' }, h('input', { type: 'checkbox', checked: !!sd.trigger, onchange: (e) => {
        if (e.target.checked) sd.trigger = { group: groups[0] || '', event: 'onbatt', grace_min: 3 }; else delete sd.trigger;
        redraw();
      } }), ' Start the shutdown by itself'),
      sd.trigger ? h('div', { class: 'grid' },
        field('Watch power group', select(sd.trigger.group, groups, (v) => {
          sd.trigger.group = v;
          touch();
        })),
        field('Start when', select(sd.trigger.event, [['onbatt', 'it has been on battery for the grace period'], ['lowbatt', 'its battery is low']], (v) => {
          sd.trigger.event = v;
          redraw();
        })),
        sd.trigger.event === 'onbatt' ? field('Grace period (minutes)', number(sd.trigger.grace_min, (v) => (sd.trigger.grace_min = v)), 'A low battery ends the wait at once.') : null) : null,
      h('h3', null, 'Shutdown order'),
      tierEditor(() => sd.order, (t) => (sd.order = t), 'sequence.shutdown.order'),
      h('label', { class: 'check' }, h('input', { type: 'checkbox', checked: sd.then === 'cut_outlets', onchange: (e) => {
        if (e.target.checked) sd.then = 'cut_outlets'; else delete sd.then;
        touch();
      } }), ' Then cut the UPS outlets, so that every node sees AC return'),
      h('h3', null, 'Restore order'),
      h('label', { class: 'check' }, h('input', { type: 'radio', name: 'restore', checked: !explicit, onchange: () => {
        rs.order = 'from_depends_on';
        redraw();
      } }), ' Work it out from what each node depends on'),
      h('label', { class: 'check' }, h('input', { type: 'radio', name: 'restore', checked: explicit, onchange: () => {
        rs.order = d.clone(sd.order).reverse();
        redraw();
      } }), ' Use the tiers below'),
      explicit ? tierEditor(() => rs.order, (t) => (rs.order = t), 'sequence.restore.order') : null,
      h('div', { class: 'grid' }, field('Settle time (seconds)', number(rs.settle_sec, (v) => (rs.settle_sec = v), { step: '1' }), 'Waited after mains returns, in case it drops again.')));
  }

  function notifyPanel() {
    const box = h('div');
    const draw = () => add(clear(box), 
      h('p', { class: 'hint' }, 'Told when a run starts and when it ends.'),
      draft.notify.map((entry, i) => h('div', { class: 'step' },
        h('div', { class: 'step-head' }, h('strong', null, entry.adapter || 'notification'), h('span', { class: 'grow' }),
          button('✕', () => {
            draft.notify.splice(i, 1);
            draw();
            touch();
          }, 'quiet', { 'aria-label': 'Remove notification' })),
        adapterEditor('notify', () => draft.notify[i], (v) => (draft.notify[i] = v || { adapter: '' }), false))),
      button('+ notification', () => {
        draft.notify.push({ adapter: 'slack' });
        draw();
        touch();
      }, 'quiet'));
    draw();
    return box;
  }

  function controllerPanel() {
    const groups = Object.keys(draft.power_groups);
    draft.observe ||= {};
    const ctl = draft.controller || {};
    return h('div', null,
      h('h3', null, 'Controller'),
      h('p', { class: 'hint' }, 'The machine circadian runs on.'),
      h('div', { class: 'grid' }, field('Its power group', select(ctl.power_group || '', [['', '— not set —'], ...groups], (v) => {
        if (v) draft.controller = { ...ctl, power_group: v }; else delete draft.controller;
        redraw();
      }))),
      draft.controller ? h('label', { class: 'check' }, h('input', { type: 'checkbox', checked: !!ctl.self_halt, onchange: (e) => {
        draft.controller.self_halt = e.target.checked;
        touch();
      } }), ' Power the controller off when its own battery runs low') : null,
      h('h3', null, 'Costs'),
      h('div', { class: 'grid' },
        field('Prometheus address', input(draft.observe.prometheus, (v) => {
          draft.observe.prometheus = v;
          touch();
        }, { placeholder: 'http://host:9090' }), 'Where node power queries are answered.'),
        field('Price per kWh', number(draft.observe.price_per_kwh, (v) => (draft.observe.price_per_kwh = v))),
        field('Currency', input(draft.observe.currency, (v) => {
          draft.observe.currency = v;
          touch();
        }, { placeholder: 'GBP' }))));
  }

  function discoverPanel() {
    let network = '';
    const results = h('div');
    const scan = async (e) => {
      e.preventDefault();
      add(clear(results), h('p', { class: 'muted' }, 'Scanning… this takes a few seconds.'));
      try {
        const res = await api('POST', '/api/discover', { network });
        clear(results);
        if (!res.candidates.length) return add(results, h('p', { class: 'muted' }, 'Nothing answered.'));
        add(results, h('div', { class: 'scroll' }, h('table', null,
          h('thead', null, h('tr', null, ['Address', 'Looks like', 'Name', 'MAC', 'Seen', ''].map((t) => h('th', null, t)))),
          h('tbody', null, res.candidates.map((c) => h('tr', null,
            h('td', { class: 'mono' }, c.address), h('td', null, c.kind), h('td', null, c.name || ''), h('td', { class: 'mono' }, c.mac || ''),
            h('td', { class: 'small' }, (c.evidence || []).map((x) => h('div', null, x))),
            h('td', { class: 'right' }, c.known ? h('span', { class: 'muted' }, 'already ' + c.known)
              : c.as ? button('Add as ' + c.as.replace('_', ' '), () => {
                const added = d.addCandidate(draft, c);
                if (!added) return;
                section = added.section;
                picked[added.section] = added.key;
                redraw();
                ctx.toast('Added ' + added.key + '. Review it, then save.');
              }) : h('span', { class: 'muted' }, 'nothing to add'))))))));
      } catch (err) {
        add(clear(results), h('p', { class: 'error' }, err.message));
      }
    };
    return h('div', null,
      h('p', { class: 'hint' }, 'Scans a network from the controller and proposes entries. Nothing is changed until you add and save.'),
      h('form', { class: 'inline', onsubmit: scan },
        field('Network', input('', (v) => (network = v), { required: true, placeholder: '192.0.2.0/24' })),
        h('button', { type: 'submit' }, 'Scan')),
      results);
  }

  function yamlPanel() {
    const out = h('div');
    const area = h('textarea', { class: 'yaml', spellcheck: 'false', rows: '30', 'aria-label': 'circadian.yml', oninput: (e) => (yamlText = e.target.value) });
    area.value = yamlText;
    const show = (list, okText) => add(clear(out), list.length
      ? h('ul', { class: 'error' }, list.map((p) => h('li', null, (p.line ? 'line ' + p.line + ': ' : '') + (p.path ? p.path + ': ' : '') + p.message)))
      : h('p', { class: 'good' }, okText));
    return h('div', null,
      h('p', { class: 'hint' }, 'The file itself, comments and all. Saving here replaces the whole file' + (dirty() ? ' and drops the unsaved changes made in the other tabs.' : '.')),
      area,
      h('div', { class: 'actions' },
        button('Check', async () => {
          try {
            show((await api('POST', '/api/model/check', { source: yamlText })).problems, 'No problems.');
          } catch (err) {
            ctx.fail(err);
          }
        }),
        admin ? button('Save file', async () => {
          const message = await ask('Save the file', 'What changed', 'text', 'edit circadian.yml');
          if (message === undefined) return;
          try {
            const res = await api('PUT', '/api/model', { source: yamlText, message });
            if (!res.saved) return show(res.problems, '');
            await adopt();
            ctx.toast(res.committed ? 'Saved and committed.' : 'Saved.', 'good');
          } catch (err) {
            ctx.fail(err);
          }
        }, 'primary') : null),
      out);
  }

  drawBar();
  drawIssues();
  drawTabs();
  drawPanel();
  return {
    dirty,
    go: (path) => show(path || 'nodes'),
    leave: () => !dirty() || window.confirm('Leave without saving your changes?'),
    onState: () => {
      if (ctx.snapshot.source === source) return;
      if (dirty()) {
        stale = true;
        drawBar();
      } else {
        base = d.blank(ctx.snapshot.model);
        draft = d.clone(base);
        source = ctx.snapshot.source;
        yamlText = source;
        problems = ctx.snapshot.problems || [];
        drawBar();
        drawIssues();
        drawTabs();
        drawPanel();
      }
    },
  };
}
