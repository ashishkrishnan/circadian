import { api } from './api.js';
import { h, field, input, button } from './dom.js';

export function loginView(ctx, done) {
  const setup = ctx.session.setup_needed;
  const form = { name: '', password: '', again: '' };
  const error = h('p', { class: 'error', role: 'alert' });
  const submit = async (e) => {
    e.preventDefault();
    error.textContent = '';
    if (setup && form.password !== form.again) {
      error.textContent = 'The two passwords differ.';
      return;
    }
    try {
      await api('POST', setup ? '/api/setup' : '/api/login', { name: form.name, password: form.password });
      done();
    } catch (err) {
      error.textContent = err.message;
    }
  };
  return h('div', { class: 'login' },
    h('h1', null, h('img', { src: '/icon.svg', alt: '' }), 'circadian'),
    h('p', { class: 'muted' }, setup
      ? 'No account exists yet. Create the admin account to begin.'
      : 'Sign in to see and control the lab.'),
    h('form', { onsubmit: submit },
      field('Name', input('', (v) => (form.name = v), { autocomplete: 'username', required: true, autofocus: true })),
      field('Password', input('', (v) => (form.password = v), { type: 'password', autocomplete: setup ? 'new-password' : 'current-password', required: true }),
        setup ? 'At least 10 characters.' : null),
      setup ? field('Password again', input('', (v) => (form.again = v), { type: 'password', autocomplete: 'new-password', required: true })) : null,
      error,
      h('button', { type: 'submit', class: 'primary' }, setup ? 'Create admin account' : 'Sign in')),
    ctx.session.oidc ? h('p', null, h('a', { class: 'buttonlike', href: '/auth/oidc/login' }, 'Sign in with single sign-on')) : null,
    h('p', { class: 'muted small' }, 'circadian ' + (ctx.session.version || '')));
}
