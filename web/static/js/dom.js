// h builds an element. attrs: class, on<event> handlers, value/checked/
// disabled as properties, anything else as an attribute. Children may be
// strings, nodes, arrays, or null.
export function h(tag, attrs, ...children) {
  const el = document.createElement(tag);
  for (const [key, value] of Object.entries(attrs || {})) {
    if (value === null || value === undefined || value === false) continue;
    if (key.startsWith('on')) el.addEventListener(key.slice(2), value);
    else if (key === 'class') el.className = value;
    else if (['value', 'checked', 'disabled', 'selected', 'draggable'].includes(key)) el[key] = value;
    else el.setAttribute(key, value === true ? '' : value);
  }
  append(el, children);
  return el;
}

function append(el, children) {
  for (const child of children) {
    if (child === null || child === undefined || child === false) continue;
    if (Array.isArray(child)) append(el, child);
    else el.append(child.nodeType ? child : document.createTextNode(String(child)));
  }
}

// add appends children the way h does: arrays are flattened and null,
// undefined and false are skipped.
export function add(el, ...children) {
  append(el, children);
  return el;
}

export function clear(el) {
  el.replaceChildren();
  return el;
}

export function badge(text, kind) {
  return h('span', { class: 'badge ' + (kind || '') }, text);
}

export function field(label, control, hint) {
  return h('label', { class: 'field' }, h('span', { class: 'label' }, label), control, hint ? h('span', { class: 'hint' }, hint) : null);
}

export function input(value, onchange, attrs) {
  return h('input', { type: 'text', value: value ?? '', oninput: (e) => onchange(e.target.value), ...attrs });
}

export function select(value, options, onchange, attrs) {
  return h('select', { onchange: (e) => onchange(e.target.value), ...attrs },
    options.map((o) => {
      const [v, text] = Array.isArray(o) ? o : [o, o];
      return h('option', { value: v, selected: v === value }, text);
    }));
}

export function button(text, onclick, kind, attrs) {
  return h('button', { type: 'button', class: kind || '', onclick, ...attrs }, text);
}

// dialog shows a modal and resolves with what the body's close(value)
// passes, or undefined when dismissed.
export function dialog(title, build) {
  return new Promise((resolve) => {
    const dlg = h('dialog', { class: 'dialog' });
    const close = (value) => {
      dlg.close();
      dlg.remove();
      resolve(value);
    };
    dlg.append(h('h2', null, title), build(close));
    dlg.addEventListener('cancel', (e) => {
      e.preventDefault();
      close(undefined);
    });
    document.body.append(dlg);
    dlg.showModal();
  });
}

export function when(time) {
  if (!time) return '';
  const d = new Date(time);
  if (isNaN(d) || d.getFullYear() < 2000) return '';
  return d.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'medium' });
}

export function clock(time) {
  const d = new Date(time);
  return isNaN(d) ? '' : d.toLocaleTimeString(undefined, { hour12: false });
}

export function duration(seconds) {
  if (seconds == null || isNaN(seconds)) return '';
  seconds = Math.round(seconds);
  if (seconds < 60) return seconds + ' s';
  const m = Math.floor(seconds / 60);
  if (m < 60) return m + ' min ' + (seconds % 60) + ' s';
  return Math.floor(m / 60) + ' h ' + (m % 60) + ' min';
}
