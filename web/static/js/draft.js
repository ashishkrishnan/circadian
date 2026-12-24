// Pure operations on a model draft. A draft has the shape of circadian.yml:
// adapter entries are flat maps with an `adapter` key beside their options.

export function clone(value) {
  return value === undefined ? undefined : JSON.parse(JSON.stringify(value));
}

export function same(a, b) {
  return JSON.stringify(a) === JSON.stringify(b);
}

export const NAME = /^[a-z0-9][a-z0-9-]*$/;

// blank returns a draft with every section present, so forms can bind to
// it. prune undoes that before a draft is checked or saved.
export function blank(model) {
  const d = clone(model) || {};
  d.power_groups ||= {};
  d.nodes ||= {};
  d.devices ||= {};
  d.notify ||= [];
  d.sequence ||= {};
  d.sequence.shutdown ||= {};
  d.sequence.shutdown.order ||= [];
  d.sequence.restore ||= {};
  d.sequence.restore.order ??= 'from_depends_on';
  return d;
}

function empty(value) {
  if (value === null || value === undefined || value === '') return true;
  if (Array.isArray(value)) return value.length === 0;
  return typeof value === 'object' && Object.keys(value).length === 0;
}

// prune removes what the forms leave empty and the schema would refuse.
export function prune(draft) {
  const d = clone(draft);
  for (const group of Object.values(d.power_groups || {})) {
    if (empty(group.sense) || !group.sense.adapter) delete group.sense;
    else group.sense = pruneAdapter(group.sense);
    if (!group.can_cut_outlets) delete group.can_cut_outlets;
  }
  for (const node of Object.values(d.nodes || {})) {
    if (empty(node.shutdown) || !node.shutdown.adapter) delete node.shutdown;
    else node.shutdown = pruneAdapter(node.shutdown);
    node.wake = (node.wake || []).filter((w) => w.adapter).map(pruneAdapter);
    node.ready = (node.ready || []).filter((r) => Object.values(r).some((v) => !empty(v)));
    for (const key of ['power_group', 'wake', 'ready', 'depends_on', 'watts', 'watts_query']) {
      if (empty(node[key]) || node[key] === 0) delete node[key];
    }
  }
  for (const [name, dev] of Object.entries(d.devices || {})) d.devices[name] = pruneAdapter(dev);
  if (empty(d.devices)) delete d.devices;
  d.notify = (d.notify || []).filter((n) => n.adapter).map(pruneAdapter);
  if (empty(d.notify)) delete d.notify;
  if (empty(d.controller) || !d.controller.power_group) delete d.controller;
  else {
    if (!d.controller.self_halt) delete d.controller.self_halt;
    if (!d.controller.self_halt || !d.controller.wake_every_min) delete d.controller.wake_every_min;
  }
  if (d.observe) {
    for (const key of ['prometheus', 'currency', 'price_per_kwh']) {
      if (empty(d.observe[key]) || d.observe[key] === 0) delete d.observe[key];
    }
    if (empty(d.observe)) delete d.observe;
  }
  const sd = d.sequence.shutdown;
  sd.order = (sd.order || []).filter((tier) => tier.length > 0);
  if (empty(sd.trigger) || !sd.trigger.group) delete sd.trigger;
  else if (empty(sd.trigger.grace_min) || sd.trigger.grace_min === 0) delete sd.trigger.grace_min;
  if (empty(sd.then)) delete sd.then;
  const rs = d.sequence.restore;
  if (Array.isArray(rs.order)) rs.order = rs.order.filter((tier) => tier.length > 0);
  if (empty(rs.settle_sec) || rs.settle_sec === 0) delete rs.settle_sec;
  return d;
}

function pruneAdapter(entry) {
  const out = {};
  for (const [key, value] of Object.entries(entry)) {
    if (key === 'adapter' || !empty(value)) out[key] = value;
  }
  return out;
}

// renameKey renames a key of a map without moving it.
export function renameKey(map, from, to) {
  const out = {};
  for (const [key, value] of Object.entries(map)) out[key === from ? to : key] = value;
  return out;
}

function eachTierList(draft, fn) {
  const sd = draft.sequence.shutdown;
  sd.order = fn(sd.order || []);
  if (Array.isArray(draft.sequence.restore.order)) draft.sequence.restore.order = fn(draft.sequence.restore.order);
}

// depths gives each node the number of steps between it and a node that
// depends on nothing, which is the tier it is restored in. A loop of
// dependencies is cut where it closes.
export function depths(nodes) {
  const out = {};
  const walk = (name, seen) => {
    if (name in out) return out[name];
    if (seen.has(name)) return -1;
    seen.add(name);
    let depth = 0;
    for (const dep of nodes[name].depends_on || []) if (nodes[dep]) depth = Math.max(depth, walk(dep, seen) + 1);
    seen.delete(name);
    return (out[name] = depth);
  };
  for (const name of Object.keys(nodes)) walk(name, new Set());
  return out;
}

// needs reports whether name depends on target, directly or through
// other nodes.
export function needs(nodes, name, target) {
  const seen = new Set();
  const walk = (n) => {
    if (n === target) return true;
    if (seen.has(n) || !nodes[n]) return false;
    seen.add(n);
    return (nodes[n].depends_on || []).some(walk);
  };
  return ((nodes[name] || {}).depends_on || []).some(walk);
}

export function renameNode(draft, from, to) {
  if (from === to || !draft.nodes[from]) return;
  draft.nodes = renameKey(draft.nodes, from, to);
  for (const node of Object.values(draft.nodes)) {
    if (node.depends_on) node.depends_on = node.depends_on.map((n) => (n === from ? to : n));
  }
  eachTierList(draft, (tiers) => tiers.map((tier) => tier.map((n) => (n === from ? to : n))));
}

export function deleteNode(draft, name) {
  delete draft.nodes[name];
  for (const node of Object.values(draft.nodes)) {
    if (node.depends_on) node.depends_on = node.depends_on.filter((n) => n !== name);
  }
  eachTierList(draft, (tiers) => tiers.map((tier) => tier.filter((n) => n !== name)).filter((tier) => tier.length));
}

export function renameGroup(draft, from, to) {
  if (from === to || !draft.power_groups[from]) return;
  draft.power_groups = renameKey(draft.power_groups, from, to);
  for (const node of Object.values(draft.nodes)) if (node.power_group === from) node.power_group = to;
  for (const group of Object.values(draft.power_groups)) {
    if (group.sense && group.sense.follows === from) group.sense.follows = to;
  }
  const trigger = draft.sequence.shutdown.trigger;
  if (trigger && trigger.group === from) trigger.group = to;
  if (draft.controller && draft.controller.power_group === from) draft.controller.power_group = to;
}

export function deleteGroup(draft, name) {
  delete draft.power_groups[name];
  for (const node of Object.values(draft.nodes)) if (node.power_group === name) delete node.power_group;
  const trigger = draft.sequence.shutdown.trigger;
  if (trigger && trigger.group === name) delete draft.sequence.shutdown.trigger;
  if (draft.controller && draft.controller.power_group === name) delete draft.controller;
}

function eachDeviceUser(draft, fn) {
  for (const node of Object.values(draft.nodes)) {
    if (node.shutdown) fn(node.shutdown);
    for (const w of node.wake || []) fn(w);
  }
}

export function renameDevice(draft, from, to) {
  if (from === to || !draft.devices[from]) return;
  draft.devices = renameKey(draft.devices, from, to);
  eachDeviceUser(draft, (entry) => {
    if (entry.device === from) entry.device = to;
  });
}

// deviceUsers lists the nodes whose shutdown or wake uses a device.
export function deviceUsers(draft, name) {
  const users = [];
  for (const [nodeName, node] of Object.entries(draft.nodes)) {
    const entries = [node.shutdown, ...(node.wake || [])].filter(Boolean);
    if (entries.some((e) => e.device === name)) users.push(nodeName);
  }
  return users;
}

// unplaced lists the nodes that are in no tier.
export function unplaced(draft, tiers) {
  const placed = new Set((tiers || []).flat());
  return Object.keys(draft.nodes).filter((n) => !placed.has(n));
}

// moveNode puts a node in the tier at index `to`, removing it from where
// it was. An index equal to the number of tiers adds a tier; -1 takes the
// node out of the order. Empty tiers are kept so the board stays stable.
export function moveNode(tiers, name, to) {
  const out = tiers.map((tier) => tier.filter((n) => n !== name));
  if (to < 0) return out;
  while (out.length <= to) out.push([]);
  out[to].push(name);
  return out;
}

// parseValue turns what was typed into an option value. Text that still
// matches the original keeps the original's type.
export function parseValue(text, original, secret) {
  if (original !== undefined && formatValue(original) === text) return original;
  const t = text.trim();
  if (t === '') return '';
  if (secret) return text;
  if (t === 'true') return true;
  if (t === 'false') return false;
  if (/^-?\d+(\.\d+)?$/.test(t) && !/^0\d/.test(t)) return Number(t);
  if (t.startsWith('[') || t.startsWith('{')) {
    try {
      return JSON.parse(t);
    } catch (err) {
      return text;
    }
  }
  return text;
}

export function formatValue(value) {
  if (value === null || value === undefined) return '';
  if (typeof value === 'object') return JSON.stringify(value);
  return String(value);
}

// uniqueKey returns base, or base-2, base-3… if base is taken.
export function uniqueKey(map, base) {
  let key = base;
  for (let n = 2; key in map; n++) key = base + '-' + n;
  return key;
}

// addCandidate adds what discovery proposed and returns the section and
// key it went to, or null if there was nothing to add.
export function addCandidate(draft, candidate) {
  const sections = { node: 'nodes', device: 'devices', power_group: 'power_groups' };
  const section = sections[candidate.as];
  if (!section || !candidate.suggest) return null;
  const key = uniqueKey(draft[section], NAME.test(candidate.key || '') ? candidate.key : 'new');
  draft[section][key] = clone(candidate.suggest);
  return { section, key };
}

// problemsFor returns the problems whose path is at or under prefix.
export function problemsFor(problems, prefix) {
  return (problems || []).filter((p) => p.path === prefix || (p.path || '').startsWith(prefix + '.') || (p.path || '').startsWith(prefix + '['));
}
