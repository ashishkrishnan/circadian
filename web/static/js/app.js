import { icon } from './icons.js';
import { api, listen, SignedOut } from './api.js';
import { h, add, clear, button, badge } from './dom.js';
import { loginView } from './login.js';
import { overviewView } from './overview.js';
import { runsView } from './runs.js';
import { powerView } from './power.js';
import { configView } from './config.js';
import { adminView } from './admin.js';

const root = document.getElementById('app');

// ctx is shared by every view.
const ctx = {
  session: null,
  snapshot: null,
  adapters: {},
  live: [],
  logs: [],
  can(role) {
    const rank = { viewer: 1, operator: 2, admin: 3 };
    return this.session && this.session.user && rank[this.session.user.role] >= rank[role];
  },
  go(path) {
    history.pushState(null, '', path);
    route();
  },
  async refresh() {
    this.snapshot = await api('GET', '/api/state');
    return this.snapshot;
  },
  fail(err) {
    if (err instanceof SignedOut) return boot();
    toast(err.message, 'bad');
  },
  toast,
};

const routes = [
  { path: '/', title: 'Overview', view: overviewView, role: 'viewer' },
  { path: '/runs', title: 'Runs', view: runsView, role: 'viewer' },
  { path: '/power', title: 'Power', view: powerView, role: 'viewer' },
  { path: '/config', title: 'Configure', view: configView, role: 'viewer' },
  { path: '/admin', title: 'Admin', view: adminView, role: 'admin' },
];

let current = null;
let stopListening = null;
let refreshTimer = null;

function toast(text, kind) {
  let box = document.querySelector('.toasts');
  if (!box) {
    box = h('div', { class: 'toasts', role: 'status' });
    document.body.append(box);
  }
  const item = h('div', { class: 'toast ' + (kind || '') }, text);
  add(box, item);
  setTimeout(() => item.remove(), kind === 'bad' ? 8000 : 4000);
}

async function boot() {
  if (stopListening) stopListening();
  stopListening = null;
  current = null;
  try {
    ctx.session = await api('GET', '/api/session');
  } catch (err) {
    add(clear(root), h('p', { class: 'boot' }, err.message + '. ', button('Try again', boot)));
    return;
  }
  if (!ctx.session.user) {
    add(clear(root), loginView(ctx, boot));
    return;
  }
  try {
    [ctx.snapshot, ctx.adapters, ctx.logs] = await Promise.all([
      api('GET', '/api/state'), api('GET', '/api/adapters'), api('GET', '/api/logs'),
    ]);
  } catch (err) {
    return ctx.fail(err);
  }
  ctx.live = [];
  stopListening = listen({
    state: () => scheduleRefresh(),
    record: (rec) => {
      ctx.live.push(rec);
      if (ctx.live.length > 2000) ctx.live.splice(0, ctx.live.length - 2000);
      if (current && current.onRecord) current.onRecord(rec);
      if (rec.event === 'run_end' || (rec.event === 'node' && rec.outcome !== 'started')) scheduleRefresh();
    },
    log: (line) => {
      ctx.logs.push(line);
      if (current && current.onLog) current.onLog(line);
    },
  });
  shell();
  route();
}

function scheduleRefresh() {
  clearTimeout(refreshTimer);
  refreshTimer = setTimeout(async () => {
    try {
      await ctx.refresh();
      if (current && current.onState) current.onState();
      status();
    } catch (err) {
      ctx.fail(err);
    }
  }, 150);
}

function shell() {
  const user = ctx.session.user;
  const nav = h('nav', { class: 'nav' }, routes.filter((r) => ctx.can(r.role)).map((r) =>
    h('a', { href: r.path, 'data-path': r.path, onclick: (e) => {
      e.preventDefault();
      ctx.go(r.path);
    } }, r.title)));
  add(clear(root), 
    h('header', { class: 'top' },
      h('a', { class: 'brand', href: '/', onclick: (e) => {
        e.preventDefault();
        ctx.go('/');
      } }, h('img', { src: '/icon.svg', alt: '' }), 'circadian'),
      nav,
      h('span', { class: 'status', id: 'status' }),
      h('a', { class: 'iconlink', href: '/config/notify', title: 'Notifications', 'aria-label': 'Notifications', onclick: (e) => {
        e.preventDefault();
        ctx.go('/config/notify');
      } }, icon('bell')),
      h('span', { class: 'who' }, user.name, ' ', badge(user.role), ' ',
        user.via === 'session' ? button('Sign out', async () => {
          await api('POST', '/api/logout').catch(() => {});
          boot();
        }, 'quiet') : null)),
    h('main', { id: 'main' }));
  status();
}

function status() {
  const el = document.getElementById('status');
  if (!el || !ctx.snapshot) return;
  const s = ctx.snapshot;
  clear(el);
  if (!s.valid) add(el, badge('model has errors', 'bad'));
  if (s.sensing_error) add(el, badge('not watching power', 'bad'));
  if (s.current) add(el, badge(s.current.kind + ' running', 'warn'));
  else if (s.phase === 'grace') add(el, badge('on battery: shutdown pending', 'warn'));
  else if (s.phase === 'down') add(el, badge('shut down: waiting for mains', 'bad'));
}

function route() {
  const main = document.getElementById('main');
  if (!main) return;
  const path = location.pathname;
  const match = routes.filter((r) => ctx.can(r.role))
    .sort((a, b) => b.path.length - a.path.length)
    .find((r) => path === r.path || path.startsWith(r.path === '/' ? '/\u0000' : r.path + '/')) || routes[0];
  const sub = path.slice(match.path.length).replace(/^\//, '');
  if (current && current.view === match.view && current.go) {
    current.go(sub);
    current.path = path;
    return;
  }
  if (current && current.leave && current.leave() === false) {
    history.pushState(null, '', current.path);
    return;
  }
  for (const a of document.querySelectorAll('.nav a')) a.classList.toggle('here', a.dataset.path === match.path);
  document.title = match.title + ' · circadian';
  clear(main);
  current = match.view(main, ctx, sub) || {};
  current.view = match.view;
  current.path = path;
}

window.addEventListener('popstate', route);
window.addEventListener('beforeunload', (e) => {
  if (current && current.dirty && current.dirty()) e.preventDefault();
});
boot();
