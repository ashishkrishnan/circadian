// Icons are built as SVG elements, so the page needs no icon font and no
// inline markup.

const NS = 'http://www.w3.org/2000/svg';

export function svg(tag, attrs, ...children) {
  const el = document.createElementNS(NS, tag);
  for (const [key, value] of Object.entries(attrs || {})) {
    if (value !== null && value !== undefined && value !== false) el.setAttribute(key, value);
  }
  el.append(...children.flat().filter(Boolean));
  return el;
}

const paths = {
  plug: 'M9 2v6M15 2v6M6 8h12v3a6 6 0 0 1-12 0zM12 17v5',
  server: 'M3 5h18v6H3zM3 13h18v6H3zM7 8h.01M7 16h.01',
  power: 'M12 3v9M6.3 6.3a8 8 0 1 0 11.4 0',
  check: 'M5 12.5l4.5 4.5L19 7.5',
  x: 'M6 6l12 12M18 6L6 18',
  minus: 'M6 12h12',
  lock: 'M6 11h12v9H6zM9 11V8a3 3 0 0 1 6 0v3',
  bolt: 'M13 2L4 14h7l-1 8 9-12h-7z',
  edit: 'M4 20h4L19 9l-4-4L4 16zM13.5 6.5l4 4',
  play: 'M7 4l13 8-13 8z',
  restore: 'M4 12a8 8 0 0 1 14-5.3L20 9M20 4v5h-5',
  clock: 'M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM12 7v5l3 2',
  bell: 'M6 16v-5a6 6 0 0 1 12 0v5l2 2H4zM10 21h4',
  sliders: 'M4 6h10M18 6h2M4 12h4M12 12h8M4 18h12M16 4v4M10 10v4M18 16v4',
  search: 'M11 17a6 6 0 1 0 0-12 6 6 0 0 0 0 12zM16 16l5 5',
  file: 'M6 3h8l4 4v14H6zM14 3v4h4',
  chip: 'M7 7h10v10H7zM10 3v4M14 3v4M10 17v4M14 17v4M3 10h4M3 14h4M17 10h4M17 14h4',
  alert: 'M12 3l10 18H2zM12 10v5M12 18h.01',
  arrow: 'M5 12h14M13 6l6 6-6 6',
  down: 'M12 5v14M6 13l6 6 6-6',
  up: 'M12 19V5M6 11l6-6 6 6',
  list: 'M8 6h12M8 12h12M8 18h12M4 6h.01M4 12h.01M4 18h.01',
  battery: 'M3 8h16v8H3zM21 11v2',
  graph: 'M3 10h6v4H3zM15 4h6v4h-6zM15 16h6v4h-6zM9 12h3M12 6v12M12 6h3M12 18h3',
};

// shape returns the outline of an icon, to place inside a larger drawing.
export function shape(name) {
  return svg('path', { d: paths[name] || paths.minus });
}

// icon returns a 24 by 24 line icon that takes the text colour.
export function icon(name, cls) {
  return svg('svg', { class: 'icon ' + (cls || ''), viewBox: '0 0 24 24', 'aria-hidden': 'true' },
    svg('path', { d: paths[name] || paths.minus }));
}

// battery returns a battery whose fill shows level, from 0 to 1.
export function battery(level) {
  const width = Math.max(0, Math.min(1, level)) * 13;
  return svg('svg', { class: 'icon battery', viewBox: '0 0 24 24', 'aria-hidden': 'true' },
    svg('rect', { class: 'charge', x: 4.5, y: 9.5, width, height: 5, rx: 1 }),
    svg('path', { d: paths.battery }));
}

// ring returns a circle whose arc covers fraction of it, from 0 to 1.
export function ring(fraction) {
  const arc = svg('circle', { class: 'ring-arc', cx: 24, cy: 24, r: 20, pathLength: 100, 'stroke-dasharray': '100 100' });
  const el = svg('svg', { class: 'ring', viewBox: '0 0 48 48', 'aria-hidden': 'true' },
    svg('circle', { class: 'ring-track', cx: 24, cy: 24, r: 20 }), arc);
  el.set = (f) => arc.setAttribute('stroke-dasharray', (Math.max(0, Math.min(1, f)) * 100).toFixed(1) + ' 100');
  el.set(fraction);
  return el;
}
