import { api } from './api.js';
import { h, add, clear, badge, button, field, input, select, dialog, when } from './dom.js';
import { icon } from './icons.js';

const roles = ['viewer', 'operator', 'admin'];

export function adminView(main, ctx) {
  const users = h('div');
  const tokens = h('div');
  const audit = h('div');
  const panel = (iconName, title, hint, ...body) => h('section', { class: 'panel' },
    h('h2', null, icon(iconName), ' ', title), hint ? h('p', { class: 'hint' }, hint) : null, body);
  add(main, h('h1', null, 'Admin'),
    h('div', { class: 'admin' },
      panel('lock', 'Accounts', null, users),
      h('div', { class: 'stack' },
        panel('chip', 'API tokens', 'Sent as "Authorization: Bearer …". The secret is shown once.', tokens),
        ctx.session.user.via === 'session' ? panel('edit', 'My password', null, passwordForm(ctx)) : null)),
    panel('list', 'Audit log', null, audit));

  const act = async (fn, done) => {
    try {
      await fn();
      if (done) ctx.toast(done);
      load();
    } catch (err) {
      ctx.fail(err);
    }
  };

  async function load() {
    try {
      const [u, t, a] = await Promise.all([api('GET', '/api/users'), api('GET', '/api/tokens'), api('GET', '/api/audit')]);
      drawUsers(u);
      drawTokens(t);
      add(clear(audit), h('div', { class: 'scroll tall flat' }, h('table', null,
        h('thead', null, h('tr', null, ['When', 'Who', 'Action', 'Detail', 'From'].map((x) => h('th', null, x)))),
        h('tbody', null, a.map((e) => h('tr', null,
          h('td', null, when(e.time)), h('td', null, e.actor, ' ', e.role ? badge(e.role) : null),
          h('td', null, h('span', { class: 'chip mono' }, e.action)), h('td', null, e.detail || ''), h('td', { class: 'mono muted' }, e.remote || '')))))));
    } catch (err) {
      ctx.fail(err);
    }
  }

  function drawUsers(list) {
    const fresh = { name: '', password: '', role: 'viewer' };
    add(clear(users), 
      h('div', { class: 'scroll flat' }, h('table', null,
        h('thead', null, h('tr', null, ['Name', 'Role', ''].map((x) => h('th', null, x)))),
        h('tbody', null, list.map((u) => h('tr', null,
          h('td', null, u.name),
          h('td', null, select(u.role, roles, (role) => act(() => api('PUT', '/api/users/' + encodeURIComponent(u.name), { role }), u.name + ' is now ' + role), { class: 'fit', 'aria-label': 'Role of ' + u.name })),
          h('td', { class: 'right' },
            button('Password…', async () => {
              const password = await ask('New password for ' + u.name, 'Password', 'password');
              if (password) act(() => api('PUT', '/api/users/' + encodeURIComponent(u.name), { role: u.role, password }), 'Password changed');
            }, 'quiet'),
            button('Remove', async () => {
              if (await confirmBox('Remove ' + u.name + '?', 'Their sessions and tokens end at once.')) act(() => api('DELETE', '/api/users/' + encodeURIComponent(u.name)), u.name + ' removed');
            }, 'quiet danger'))))))),
      h('form', { class: 'inline', onsubmit: (e) => {
        e.preventDefault();
        act(() => api('PUT', '/api/users/' + encodeURIComponent(fresh.name), { role: fresh.role, password: fresh.password }), fresh.name + ' added');
      } },
        field('Name', input('', (v) => (fresh.name = v), { required: true })),
        field('Password', input('', (v) => (fresh.password = v), { type: 'password', required: true, autocomplete: 'new-password' })),
        field('Role', select('viewer', roles, (v) => (fresh.role = v))),
        h('button', { type: 'submit' }, 'Add account')));
  }

  function drawTokens(list) {
    const fresh = { name: '', role: 'viewer' };
    add(clear(tokens), 
      list.length ? h('div', { class: 'scroll flat' }, h('table', null,
        h('thead', null, h('tr', null, ['Name', 'Role', 'Made by', 'Created', ''].map((x) => h('th', null, x)))),
        h('tbody', null, list.map((t) => h('tr', null,
          h('td', null, t.name), h('td', null, badge(t.role)), h('td', null, t.owner), h('td', null, when(t.created)),
          h('td', { class: 'right' }, button('Revoke', async () => {
            if (await confirmBox('Revoke ' + t.name + '?', 'Anything using it stops working.')) act(() => api('DELETE', '/api/tokens/' + t.id), 'Token revoked');
          }, 'quiet danger'))))))) : h('p', { class: 'muted' }, 'No tokens.'),
      h('form', { class: 'inline', onsubmit: async (e) => {
        e.preventDefault();
        try {
          const made = await api('POST', '/api/tokens', fresh);
          await dialog('Token created', (close) => h('div', null,
            h('p', null, 'Copy it now. It cannot be shown again.'),
            h('p', null, h('code', { class: 'secret' }, made.secret)),
            h('div', { class: 'dialog-actions' }, button('Done', () => close(), 'primary'))));
          load();
        } catch (err) {
          ctx.fail(err);
        }
      } },
        field('Name', input('', (v) => (fresh.name = v), { required: true, placeholder: 'what uses it' })),
        field('Role', select('viewer', roles, (v) => (fresh.role = v))),
        h('button', { type: 'submit' }, 'Create token')));
  }

  load();
  return {};
}

function passwordForm(ctx) {
  const form = { current: '', new: '' };
  return h('form', { class: 'inline', onsubmit: async (e) => {
    e.preventDefault();
    try {
      await api('POST', '/api/password', form);
      ctx.toast('Password changed. Sign in again.');
      setTimeout(() => location.reload(), 1200);
    } catch (err) {
      ctx.fail(err);
    }
  } },
    field('Current password', input('', (v) => (form.current = v), { type: 'password', required: true, autocomplete: 'current-password' })),
    field('New password', input('', (v) => (form.new = v), { type: 'password', required: true, autocomplete: 'new-password' })),
    h('button', { type: 'submit' }, 'Change password'));
}

export function ask(title, label, type, initial) {
  let value = initial || '';
  return dialog(title, (close) => h('form', { onsubmit: (e) => {
    e.preventDefault();
    close(value);
  } },
    field(label, input(value, (v) => (value = v), { type: type || 'text', required: true, autofocus: true })),
    h('div', { class: 'dialog-actions' }, button('Cancel', () => close(undefined)), h('button', { type: 'submit', class: 'primary' }, 'OK'))));
}

export function confirmBox(title, text, action) {
  return dialog(title, (close) => h('div', null, h('p', null, text),
    h('div', { class: 'dialog-actions' }, button('Cancel', () => close(false)), button(action || 'Yes', () => close(true), 'danger'))));
}
