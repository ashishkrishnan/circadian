import test from 'node:test';
import assert from 'node:assert/strict';
import * as d from '../static/js/draft.js';

const model = () => ({
  power_groups: {
    servers: { sense: { adapter: 'nut', ups: 'servers@192.0.2.2' }, can_cut_outlets: true },
    network: { sense: { adapter: 'timer', follows: 'servers', runtime_min: 40 } },
  },
  nodes: {
    gpu: { address: '192.0.2.18', power_group: 'servers', depends_on: ['nas'], wake: [{ adapter: 'jetkvm', device: 'kvm', mac: '02:00:00:00:00:18' }] },
    nas: { address: '192.0.2.80', power_group: 'servers', shutdown: { adapter: 'truenas', api_key: 'env://KEY' } },
  },
  devices: { kvm: { adapter: 'jetkvm', address: '192.0.2.22' } },
  controller: { power_group: 'network', self_halt: true },
  sequence: {
    shutdown: { trigger: { group: 'servers', event: 'onbatt', grace_min: 3 }, order: [['gpu'], ['nas']], then: 'cut_outlets' },
    restore: { order: [['nas'], ['gpu']], settle_sec: 120 },
  },
});

test('renaming a node follows it everywhere', () => {
  const m = d.blank(model());
  d.renameNode(m, 'nas', 'storage');
  assert.deepEqual(Object.keys(m.nodes), ['gpu', 'storage']);
  assert.deepEqual(m.nodes.gpu.depends_on, ['storage']);
  assert.deepEqual(m.sequence.shutdown.order, [['gpu'], ['storage']]);
  assert.deepEqual(m.sequence.restore.order, [['storage'], ['gpu']]);
});

test('deleting a node removes it from tiers and dependencies', () => {
  const m = d.blank(model());
  d.deleteNode(m, 'nas');
  assert.deepEqual(Object.keys(m.nodes), ['gpu']);
  assert.deepEqual(m.nodes.gpu.depends_on, []);
  assert.deepEqual(m.sequence.shutdown.order, [['gpu']]);
  assert.deepEqual(m.sequence.restore.order, [['gpu']]);
});

test('renaming a power group follows it everywhere', () => {
  const m = d.blank(model());
  d.renameGroup(m, 'servers', 'rack');
  assert.equal(m.nodes.gpu.power_group, 'rack');
  assert.equal(m.sequence.shutdown.trigger.group, 'rack');
  assert.equal(m.power_groups.network.sense.follows, 'rack');
  d.renameGroup(m, 'network', 'edge');
  assert.equal(m.controller.power_group, 'edge');
  assert.deepEqual(Object.keys(m.power_groups), ['rack', 'edge']);
});

test('deleting a power group clears what pointed at it', () => {
  const m = d.blank(model());
  d.deleteGroup(m, 'servers');
  assert.equal(m.nodes.gpu.power_group, undefined);
  assert.equal(m.sequence.shutdown.trigger, undefined);
  d.deleteGroup(m, 'network');
  assert.equal(m.controller, undefined);
});

test('renaming a device follows it into wake entries', () => {
  const m = d.blank(model());
  assert.deepEqual(d.deviceUsers(m, 'kvm'), ['gpu']);
  d.renameDevice(m, 'kvm', 'kvm-gpu');
  assert.equal(m.nodes.gpu.wake[0].device, 'kvm-gpu');
  assert.deepEqual(d.deviceUsers(m, 'kvm'), []);
});

test('moving nodes between tiers', () => {
  let tiers = [['a', 'b'], ['c']];
  tiers = d.moveNode(tiers, 'b', 1);
  assert.deepEqual(tiers, [['a'], ['c', 'b']]);
  tiers = d.moveNode(tiers, 'a', 2);
  assert.deepEqual(tiers, [[], ['c', 'b'], ['a']]);
  tiers = d.moveNode(tiers, 'c', -1);
  assert.deepEqual(tiers, [[], ['b'], ['a']]);
  assert.deepEqual(d.unplaced({ nodes: { a: {}, b: {}, c: {} } }, tiers), ['c']);
});

test('typed values keep sensible types', () => {
  assert.equal(d.parseValue('120', undefined), 120);
  assert.equal(d.parseValue('0.5', undefined), 0.5);
  assert.equal(d.parseValue('true', undefined), true);
  assert.equal(d.parseValue('02:00:00:00:00:18', undefined), '02:00:00:00:00:18');
  assert.equal(d.parseValue('0123', undefined), '0123');
  assert.equal(d.parseValue('123456', undefined, true), '123456');
  assert.equal(d.parseValue('22', '22'), '22');
  assert.deepEqual(d.parseValue('["a.service","b.service"]', undefined), ['a.service', 'b.service']);
  assert.equal(d.parseValue('[broken', undefined), '[broken');
  assert.equal(d.formatValue(['a']), '["a"]');
  assert.equal(d.formatValue(undefined), '');
});

test('prune removes what empty forms leave behind', () => {
  const m = d.blank({ nodes: { a: { address: '192.0.2.5' } }, sequence: { shutdown: { order: [['a'], []] }, restore: { order: 'from_depends_on' } } });
  m.nodes.a.power_group = '';
  m.nodes.a.wake = [{ adapter: '' }, { adapter: 'wol', mac: '02:00:00:00:00:05', broadcast: '' }];
  m.nodes.a.ready = [{ tcp: '' }, { tcp: 22 }];
  m.nodes.a.shutdown = { adapter: '' };
  m.nodes.a.watts = 0;
  m.power_groups.ups = { sense: { adapter: '' }, can_cut_outlets: false };
  m.controller = { power_group: '', self_halt: true };
  m.observe = { prometheus: '', price_per_kwh: 0 };
  m.sequence.shutdown.trigger = { group: '', event: 'onbatt' };
  m.sequence.restore.settle_sec = 0;
  assert.deepEqual(d.prune(m), {
    power_groups: { ups: {} },
    nodes: { a: { address: '192.0.2.5', wake: [{ adapter: 'wol', mac: '02:00:00:00:00:05' }], ready: [{ tcp: 22 }] } },
    sequence: { shutdown: { order: [['a']] }, restore: { order: 'from_depends_on' } },
  });
});

test('prune leaves a full model alone', () => {
  const m = model();
  assert.deepEqual(d.prune(d.blank(m)), m);
});

test('discovery candidates are added under a free name', () => {
  const m = d.blank(model());
  const added = d.addCandidate(m, { as: 'node', key: 'nas', suggest: { address: '192.0.2.90' } });
  assert.deepEqual(added, { section: 'nodes', key: 'nas-2' });
  assert.equal(m.nodes['nas-2'].address, '192.0.2.90');
  assert.deepEqual(d.addCandidate(m, { as: 'power_group', key: 'ups-x', suggest: { sense: { adapter: 'nut' } } }), { section: 'power_groups', key: 'ups-x' });
  assert.equal(d.addCandidate(m, { as: '', key: 'x' }), null);
  assert.equal(d.addCandidate(m, { as: 'device', key: 'Bad Name', suggest: {} }).key, 'new');
});

test('problems are matched to the part of the form they belong to', () => {
  const problems = [{ path: 'nodes.nas.power_group' }, { path: 'nodes.nas-2.address' }, { path: 'sequence.shutdown.order[1][0]' }, { path: 'nodes.nas' }];
  assert.equal(d.problemsFor(problems, 'nodes.nas').length, 2);
  assert.equal(d.problemsFor(problems, 'sequence.shutdown.order').length, 1);
  assert.equal(d.problemsFor(problems, 'devices').length, 0);
});

test('depth is the longest chain of dependencies below a node', () => {
  const nodes = { nas: {}, core: { depends_on: ['nas'] }, apps: { depends_on: ['core', 'nas'] }, lone: { depends_on: ['gone'] } };
  assert.deepEqual(d.depths(nodes), { nas: 0, core: 1, apps: 2, lone: 0 });
});

test('a loop of dependencies still gets depths', () => {
  const got = d.depths({ a: { depends_on: ['b'] }, b: { depends_on: ['a'] } });
  assert.deepEqual(Object.keys(got).sort(), ['a', 'b']);
});

test('needs follows dependencies through other nodes', () => {
  const nodes = { nas: {}, core: { depends_on: ['nas'] }, apps: { depends_on: ['core'] } };
  assert.equal(d.needs(nodes, 'apps', 'nas'), true);
  assert.equal(d.needs(nodes, 'nas', 'apps'), false);
  assert.equal(d.needs(nodes, 'nas', 'nas'), false);
});
