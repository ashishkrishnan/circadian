import { api } from './api.js';
import { h, add, clear, badge, button } from './dom.js';
import { icon } from './icons.js';

const sourceKind = { measured: 'good', modelled: '', unknown: 'warn' };
const num = (v, digits) => (v ? v.toFixed(digits) : '—');

export function powerView(main, ctx) {
  const body = h('div');
  add(main, h('div', { class: 'page-head' }, h('h1', null, 'Power'), h('span', { class: 'grow' }),
    button([icon('restore'), 'Refresh'], () => load(), 'tool')), body);

  async function load() {
    if (!body.firstChild) add(body, h('p', { class: 'muted' }, h('span', { class: 'spinner' }), ' Reading…'));
    try {
      draw(await api('GET', '/api/power'));
    } catch (err) {
      add(clear(body), h('p', { class: 'error' }, err.message));
    }
  }

  function draw(rep) {
    const nodes = (ctx.snapshot.model || {}).nodes || {};
    const money = (d) => (rep.price_per_kwh && d.source !== 'unknown' ? d.cost_day.toFixed(2) + ' ' + (rep.currency || '') : '—');
    const most = Math.max(1, ...Object.values(rep.nodes).map((d) => d.watts || 0));
    const cells = (d) => [
      h('td', { class: 'num' }, num(d.watts, 0)), h('td', null, badge(d.source, sourceKind[d.source])),
      h('td', { class: 'num' }, num(d.kwh_day, 2)), h('td', { class: 'num' }, money(d))];
    const rows = [];
    const groups = [...Object.keys(rep.groups).sort(), ''];
    for (const group of groups) {
      const members = Object.keys(rep.nodes).sort().filter((n) => ((nodes[n] || {}).power_group || '') === group);
      if (!members.length) continue;
      rows.push(h('tr', { class: 'grouprow' },
        h('td', null, icon(group ? 'battery' : 'plug'), ' ', group || 'No power group'), ...(group ? cells(rep.groups[group]) : [h('td', { colspan: '4' })])));
      for (const name of members) {
        const d = rep.nodes[name];
        rows.push(h('tr', null,
          h('td', null, h('div', { class: 'share' }, h('span', null, name), h('meter', { min: '0', max: most, value: d.watts || 0, 'aria-label': 'Share of the largest draw' })),
            d.error ? h('div', { class: 'small muted' }, d.error) : null),
          ...cells(d)));
      }
    }
    const empty = !Object.values(rep.nodes).some((d) => d.source !== 'unknown');
    add(clear(body),
      h('div', { class: 'stats' },
        stat('bolt', 'Now', num(rep.total.watts, 0), 'W', badge(rep.total.source, sourceKind[rep.total.source])),
        stat('clock', 'Per day', num(rep.total.kwh_day, 2), 'kWh'),
        stat('list', 'Cost per day', money(rep.total), '',
          rep.price_per_kwh ? h('span', { class: 'muted small' }, rep.price_per_kwh + ' ' + (rep.currency || '') + ' / kWh')
            : button('Set a price', () => ctx.go('/config/controller'), 'quiet'))),
      empty ? h('div', { class: 'banner' }, 'No power figures yet. Give each node its watts or a Prometheus query. ',
        button('Open nodes', () => ctx.go('/config/nodes'), 'quiet')) : null,
      h('div', { class: 'scroll' }, h('table', { class: 'power' },
        h('thead', null, h('tr', null, ['', 'Watts', 'Source', 'kWh / day', 'Cost / day'].map((t, i) => h('th', { class: i && i !== 2 ? 'num' : null }, t)))),
        h('tbody', null, rows))),
      h('p', { class: 'hint' }, 'Measured: from Prometheus or a metering plug. Modelled: the watts typed into the node.'));
  }

  load();
  return {};
}

function stat(iconName, label, value, unit, extra) {
  return h('div', { class: 'stat' }, h('span', { class: 'stat-icon' }, icon(iconName)),
    h('div', null, h('div', { class: 'label' }, label),
      h('p', { class: 'big' }, value, unit ? h('span', { class: 'unit' }, ' ' + unit) : null), extra || null));
}
