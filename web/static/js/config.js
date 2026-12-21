import { api } from './api.js';
import { icon } from './icons.js';
import { h, add, clear, badge, button, field, input, select, dialog } from './dom.js';
import { ask, confirmBox } from './admin.js';
import * as d from './draft.js';

const sections = [
  ['power_groups', 'Power groups', 'bolt', 'UPSes and sensors'], ['nodes', 'Nodes', 'server', 'Machines'],
  ['devices', 'Devices', 'chip', 'KVMs and plugs'], ['sequence', 'Sequence', 'list', 'Order and trigger'],
  ['notify', 'Notifications', 'bell', 'Who is told'], ['controller', 'Controller', 'sliders', 'This box and costs'],
  ['discover', 'Discover', 'search', 'Scan the network'], ['yaml', 'File', 'file', 'Raw YAML'],
];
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
  const [subSection, subName] = (sub || '').split('/');
  let section = sections.some(([key]) => key === subSection) ? subSection : 'nodes';
  let stale = false;
  let checkTimer = null;
  const picked = {};
  if (subName) picked[section] = decodeURIComponent(subName);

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
      admin ? button('Discard', () => {
        draft = d.clone(base);
        stale = false;
        redraw();
      }, '', { disabled: !changed }) : null,
      admin ? button('Save…', save, 'primary', { disabled: !changed }) : null);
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
    if (parts[0] === 'sequence') section = 'sequence';
    else if (parts[0] === 'observe') section = 'controller';
    else if (sections.some(([key]) => key === parts[0])) section = parts[0];
    if (parts[1] && ['nodes', 'devices', 'power_groups'].includes(parts[0])) picked[parts[0]] = parts[1];
    drawTabs();
    drawPanel();
  }

  function drawTabs() {
    const sizes = {
      power_groups: Object.keys(draft.power_groups || {}).length, nodes: Object.keys(draft.nodes || {}).length,
      devices: Object.keys(draft.devices || {}).length, sequence: (((draft.sequence || {}).shutdown || {}).order || []).length,
      notify: Object.keys(draft.notify || {}).length,
    };
    add(clear(tabs), sections.filter(([key]) => admin || key !== 'discover').map(([key, title, glyph, about]) => {
      const prefix = key === 'controller' ? null : key;
      const count = prefix ? d.problemsFor(problems, prefix).length
        : d.problemsFor(problems, 'controller').length + d.problemsFor(problems, 'observe').length;
      return h('button', { type: 'button', role: 'tab', class: key === section ? 'here' : '', 'aria-selected': key === section ? 'true' : 'false', onclick: () => {
        section = key;
        history.replaceState(null, '', '/config/' + key);
        drawTabs();
        drawPanel();
      } }, icon(glyph),
      h('span', { class: 'tab-text' }, h('span', { class: 'tab-title' }, title, key in sizes ? h('span', { class: 'tab-size' }, String(sizes[key])) : null,
        count ? h('span', { class: 'count', title: count + (count === 1 ? ' problem' : ' problems') }, String(count)) : null),
      h('span', { class: 'tab-about' }, about)));
    }));
  }

  function drawPanel() {
    clear(panel);
    const views = { power_groups: groupsPanel, nodes: nodesPanel, devices: devicesPanel, sequence: sequencePanel, notify: notifyPanel, controller: controllerPanel, discover: discoverPanel, yaml: yamlPanel };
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

  function rename(kind, map, from, fn) {
    return input(from, () => {}, { class: 'name', onchange: (e) => {
      const to = e.target.value.trim();
      if (to === from) return;
      if (!d.NAME.test(to) || to in map) {
        ctx.toast(to in map ? 'There is already a ' + kind + ' called ' + to + '.' : 'A name is lowercase letters, digits and dashes.', 'bad');
        e.target.value = from;
        return;
      }
      fn(draft, from, to);
      picked[section] = to;
      redraw();
    } });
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
      const name = await ask('New ' + kindName, 'Name (lowercase letters, digits, dashes)');
      if (!name) return;
      if (!d.NAME.test(name) || name in map) return ctx.toast('That name is taken or not valid.', 'bad');
      add(name);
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
      add(box, listed.map((o) => optionRow(o.key, o.about, o.secret, o.required, false)));
      const extra = Object.keys(entry).filter((k) => k !== 'adapter' && !listed.some((o) => o.key === k));
      add(box, extra.map((k) => optionRow(k, '', false, false, true)));
      if (listed.some((o) => o.secret)) add(box, h('p', { class: 'hint' }, 'Never type a secret here. Write env://NAME or file://path and keep the secret on the controller.'));
      add(box, button('+ option', async () => {
        const key = await ask('Option name', 'Name');
        if (!key || key === 'adapter') return;
        entry[key] = entry[key] ?? '';
        draw();
      }, 'quiet'));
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

  function groupsPanel() {
    return master('power_groups', draft.power_groups, 'power group', (name) => (draft.power_groups[name] = {}), (name, group) => h('div', null,
      field('Name', rename('power group', draft.power_groups, name, d.renameGroup)),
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
      })));
  }

  function nodesPanel() {
    return master('nodes', draft.nodes, 'node', (name) => (draft.nodes[name] = { address: '' }), (name, node) => {
      node.wake ||= [];
      node.ready ||= [];
      node.depends_on ||= [];
      const others = Object.keys(draft.nodes).filter((n) => n !== name);
      const wakeList = h('div');
      const drawWake = () => add(clear(wakeList), 
        node.wake.map((entry, i) => h('div', { class: 'step' },
          h('div', { class: 'step-head' }, h('strong', null, 'Method ' + (i + 1)), h('span', { class: 'grow' }),
            button('↑', () => {
              [node.wake[i - 1], node.wake[i]] = [node.wake[i], node.wake[i - 1]];
              drawWake();
              touch();
            }, 'quiet', { disabled: i === 0, 'aria-label': 'Try earlier' }),
            button('↓', () => {
              [node.wake[i + 1], node.wake[i]] = [node.wake[i], node.wake[i + 1]];
              drawWake();
              touch();
            }, 'quiet', { disabled: i === node.wake.length - 1, 'aria-label': 'Try later' }),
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

      return h('div', null,
        h('div', { class: 'grid' },
          field('Name', rename('node', draft.nodes, name, d.renameNode)),
          field('Address', input(node.address, (v) => {
            node.address = v;
            touch();
          }, { placeholder: 'IP address or host name' })),
          field('Power group', select(node.power_group || '', [['', '— none —'], ...Object.keys(draft.power_groups)], (v) => {
            node.power_group = v;
            touch();
          }))),
        h('h3', null, 'Shutdown'),
        adapterEditor('shutdown', () => node.shutdown, (v) => (v ? (node.shutdown = v) : delete node.shutdown), true),
        h('h3', null, 'Wake'),
        h('p', { class: 'hint' }, 'Tried in order until the node is ready. With none, circadian only waits for the node.'),
        wakeList,
        h('h3', null, 'Ready when'),
        h('p', { class: 'hint' }, 'All of these must pass for the node to count as up. With none, port 22 is checked.'),
        readyList,
        h('h3', null, 'Depends on'),
        h('p', { class: 'hint' }, 'These are up before this node is woken, and still up while it shuts down.'),
        others.length ? h('div', { class: 'checks' }, others.map((n) => h('label', { class: 'check' }, h('input', { type: 'checkbox', checked: node.depends_on.includes(n), onchange: (e) => {
          node.depends_on = e.target.checked ? [...node.depends_on, n] : node.depends_on.filter((x) => x !== n);
          touch();
        } }), ' ', n))) : h('p', { class: 'muted' }, 'No other nodes.'),
        h('h3', null, 'Power draw'),
        h('div', { class: 'grid' },
          field('Watts', number(node.watts, (v) => (v === undefined ? delete node.watts : (node.watts = v))), 'Used when nothing is measured.'),
          field('Prometheus query', input(node.watts_query, (v) => {
            node.watts_query = v;
            touch();
          }, { spellcheck: 'false' }), 'A PromQL expression that returns watts.')),
        remove('Delete this node', async () => {
          if (!(await confirmBox('Delete ' + name + '?', 'It is also taken out of the order and of other nodes\' dependencies.', 'Delete'))) return;
          d.deleteNode(draft, name);
          redraw();
        }));
    });
  }

  function devicesPanel() {
    return master('devices', draft.devices, 'device', (name) => (draft.devices[name] = { adapter: 'ping', address: '' }), (name) => {
      const users = d.deviceUsers(draft, name);
      return h('div', null,
        h('p', { class: 'hint' }, 'Things a node\'s shutdown or wake goes through, such as a KVM or a smart plug.'),
        field('Name', rename('device', draft.devices, name, d.renameDevice)),
        adapterEditor('device', () => draft.devices[name], (v) => (draft.devices[name] = v || { adapter: '' }), false),
        h('p', { class: 'muted' }, users.length ? 'Used by ' + users.join(', ') + '.' : 'Not used by any node.'),
        remove('Delete this device', async () => {
          if (users.length && !(await confirmBox('Delete ' + name + '?', users.join(', ') + ' still use it and will stop validating.', 'Delete'))) return;
          delete draft.devices[name];
          redraw();
        }));
    });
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
