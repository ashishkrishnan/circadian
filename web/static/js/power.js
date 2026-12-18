import { api } from './api.js';
import { h, add, clear, badge } from './dom.js';

const sourceKind = { measured: 'good', modelled: '', unknown: 'warn' };

export function powerView(main, ctx) {
  const body = h('div');
  add(main, h('h1', null, 'Power'), body);
  const num = (v, digits) => (v ? v.toFixed(digits) : '—');

  async function load() {
    add(clear(body), h('p', { class: 'muted' }, 'Asking for the figures…'));
    try {
      const rep = await api('GET', '/api/power');
      const model = ctx.snapshot.model || {};
      const cost = (d) => (rep.price_per_kwh && d.source !== 'unknown' ? d.cost_day.toFixed(2) + ' ' + (rep.currency || '') : '—');
      const row = (name, d, group) => h('tr', null,
        h('td', null, name), h('td', null, group || ''),
        h('td', { class: 'num' }, num(d.watts, 0)), h('td', null, badge(d.source, sourceKind[d.source])),
        h('td', { class: 'num' }, num(d.kwh_day, 2)), h('td', { class: 'num' }, cost(d)),
        h('td', { class: 'muted' }, d.error || ''));
      const head = (first) => h('thead', null, h('tr', null, [first, 'Power group', 'Watts', 'Source', 'kWh / day', 'Cost / day', ''].map((t) => h('th', null, t))));
      add(clear(body), 
        h('div', { class: 'cards' },
          h('div', { class: 'card' }, h('h3', null, 'Now'), h('p', { class: 'big' }, num(rep.total.watts, 0), ' W'), badge(rep.total.source, sourceKind[rep.total.source])),
          h('div', { class: 'card' }, h('h3', null, 'Per day'), h('p', { class: 'big' }, num(rep.total.kwh_day, 2), ' kWh')),
          h('div', { class: 'card' }, h('h3', null, 'Cost per day'), h('p', { class: 'big' }, cost(rep.total)),
            rep.price_per_kwh ? h('p', { class: 'muted' }, rep.price_per_kwh + ' ' + (rep.currency || '') + ' per kWh') : h('p', { class: 'muted' }, 'Set a price in Configure → Controller and costs.'))),
        h('h2', null, 'Nodes'),
        h('div', { class: 'scroll' }, h('table', null, head('Node'),
          h('tbody', null, Object.keys(rep.nodes).sort().map((n) => row(n, rep.nodes[n], (model.nodes[n] || {}).power_group))))),
        h('h2', null, 'Power groups'),
        h('div', { class: 'scroll' }, h('table', null, head('Group'),
          h('tbody', null, Object.keys(rep.groups).sort().map((g) => row(g, rep.groups[g], ''))))),
        h('p', { class: 'muted' }, 'Measured figures come from the Prometheus query of each node. Modelled figures are the watts written in the model, taken as constant.'));
    } catch (err) {
      add(clear(body), h('p', { class: 'error' }, err.message));
    }
  }
  load();
  return {};
}
