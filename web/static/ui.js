// Small DOM toolkit. Text is always set with textContent / attributes —
// never innerHTML — so data from the server can't become markup.

export function h(tag, attrs, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k === 'class') el.className = v;
    else if (k.startsWith('on') && typeof v === 'function') el.addEventListener(k.slice(2), v);
    else if (k === 'value') el.value = v;
    else if (k === 'checked') el.checked = !!v;
    else if (k === 'href' && !/^(\/|#|https?:)/.test(String(v))) continue; // no javascript: URLs
    else el.setAttribute(k, v === true ? '' : String(v));
  }
  add(el, kids);
  return el;
}

function add(el, kids) {
  for (const k of kids.flat(Infinity)) {
    if (k === null || k === undefined || k === false) continue;
    el.append(k instanceof Node ? k : document.createTextNode(String(k)));
  }
}

// ---- icons: SVG built with createElementNS (no markup strings) ----
const SVGNS = 'http://www.w3.org/2000/svg';
const P = (d) => ['path', { d }];
const C = (cx, cy, r) => ['circle', { cx, cy, r }];
const R = (x, y, w, hh, rx = 1.5) => ['rect', { x, y, width: w, height: hh, rx }];
export const ICONS = {
  home: [P('M3 10.5 12 3l9 7.5V20a1 1 0 0 1-1 1h-5v-6h-6v6H4a1 1 0 0 1-1-1z')],
  phone: [P('M22 16.92v3a2 2 0 0 1-2.18 2 19.79 19.79 0 0 1-8.63-3.07 19.5 19.5 0 0 1-6-6 19.79 19.79 0 0 1-3.07-8.67A2 2 0 0 1 4.11 2h3a2 2 0 0 1 2 1.72c.13.96.36 1.9.7 2.81a2 2 0 0 1-.45 2.11L8.09 9.91a16 16 0 0 0 6 6l1.27-1.27a2 2 0 0 1 2.11-.45c.91.34 1.85.57 2.81.7A2 2 0 0 1 22 16.92z')],
  person: [C(12, 8, 4), P('M4 21a8 8 0 0 1 16 0')],
  keys: [R(3, 3, 7, 7), R(14, 3, 7, 7), R(3, 14, 7, 7), R(14, 14, 7, 7)],
  sliders: [P('M4 21v-7M4 10V3M12 21v-9M12 8V3M20 21v-5M20 12V3M1 14h6M9 8h6M17 16h6')],
  users: [C(9, 7, 4), P('M2 21v-1a6 6 0 0 1 6-6h2a6 6 0 0 1 6 6v1'), P('M16 3.13a4 4 0 0 1 0 7.75'), P('M22 21v-1a6 6 0 0 0-4-5.65')],
  cloud: [P('M17.5 19H9a7 7 0 1 1 6.71-9h1.79a4.5 4.5 0 1 1 0 9z')],
  route: [C(6, 18, 3), C(18, 6, 3), P('M6 3v12'), P('M18 9a9 9 0 0 1-9 9')],
  hash: [P('M4 9h16M4 15h16M10 3 8 21M16 3l-2 18')],
  music: [P('M9 18V5l12-2v13'), C(6, 18, 3), C(18, 16, 3)],
  voicemail: [C(6, 12, 4), C(18, 12, 4), P('M6 16h12')],
  alarm: [C(12, 13, 8), P('M12 9v4l2 2'), P('M5 3 2 6M22 6l-3-3')],
  gear: [C(12, 12, 3), P('M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06A1.65 1.65 0 0 0 4.68 15a1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06A1.65 1.65 0 0 0 9 4.68a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06A1.65 1.65 0 0 0 19.4 9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z')],
  wave: [P('M2 10v4M6 6v12M10 3v18M14 8v8M18 5v14M22 10v4')],
  sparkle: [P('M12 3l1.9 5.8L20 11l-6.1 2.2L12 19l-1.9-5.8L4 11l6.1-2.2z'), P('M19 3v4M17 5h4')],
  play: [P('M7 4.5v15l12.5-7.5z')],
  stop: [R(6, 6, 12, 12, 2)],
  plus: [P('M12 5v14M5 12h14')],
  search: [C(11, 11, 7), P('M21 21l-4.3-4.3')],
  logout: [P('M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4M16 17l5-5-5-5M21 12H9')],
  menu: [P('M3 6h18M3 12h18M3 18h18')],
  check: [P('M5 12l5 5L20 7')],
  pencil: [P('M17 3a2.85 2.85 0 1 1 4 4L7.5 20.5 2 22l1.5-5.5z')],
  trash: [P('M3 6h18M8 6V4h8v2M19 6l-1 14H6L5 6')],
  mic: [R(9, 2, 6, 12, 3), P('M5 10a7 7 0 0 0 14 0M12 17v5')],
  upload: [P('M12 15V3M7 8l5-5 5 5M5 21h14')],
  chevron: [P('M9 6l6 6-6 6')],
  radar: [C(12, 12, 2), P('M16.24 7.76a6 6 0 0 1 0 8.49M7.76 16.24a6 6 0 0 1 0-8.49M19.07 4.93a10 10 0 0 1 0 14.14M4.93 19.07a10 10 0 0 1 0-14.14')],
  refresh: [P('M21 12a9 9 0 1 1-2.64-6.36L21 8'), P('M21 3v5h-5')],
  faceid: [P('M3 8V5a2 2 0 0 1 2-2h3'), P('M16 3h3a2 2 0 0 1 2 2v3'), P('M21 16v3a2 2 0 0 1-2 2h-3'), P('M8 21H5a2 2 0 0 1-2-2v-3'),
    P('M9 9v1.5'), P('M15 9v1.5'), P('M12 9v4h-1'), P('M9 16a4.2 4.2 0 0 0 6 0')],
  key: [C(8, 15, 4), P('M10.8 12.2 20 3'), P('M16 7l3 3'), P('M18.5 4.5l2 2')],
  shield: [P('M12 3l8 3v6c0 5-3.5 8-8 9-4.5-1-8-4-8-9V6z'), P('M9 12l2 2 4-4')],
  devices: [R(2, 4, 14, 10), P('M6 18h6M9 14v4'), R(18, 8, 4, 10, 1)],
  share: [P('M12 3v12'), P('M8 7l4-4 4 4'), P('M5 11v9h14v-9')],
  more: [C(5, 12, 1.2), C(12, 12, 1.2), C(19, 12, 1.2)],
  link: [P('M10 13a5 5 0 0 0 7.5.5l3-3a5 5 0 0 0-7-7l-1.7 1.7'), P('M14 11a5 5 0 0 0-7.5-.5l-3 3a5 5 0 0 0 7 7l1.7-1.7')],
  lock: [R(4, 11, 16, 10, 2), P('M8 11V7a4 4 0 0 1 8 0v4')],
};

// Brand marks for "Continue with Google / Apple" (colours as SVG attributes;
// no inline CSS).
const BRANDS = {
  google: { vb: '0 0 48 48', paths: [
    ['#EA4335', 'M24 9.5c3.54 0 6.71 1.22 9.21 3.6l6.85-6.85C35.9 2.38 30.47 0 24 0 14.62 0 6.51 5.38 2.56 13.22l7.98 6.19C12.43 13.72 17.74 9.5 24 9.5z'],
    ['#4285F4', 'M46.98 24.55c0-1.57-.15-3.09-.38-4.55H24v9.02h12.94c-.58 2.96-2.26 5.48-4.78 7.18l7.73 6c4.51-4.18 7.09-10.36 7.09-17.65z'],
    ['#FBBC05', 'M10.53 28.59c-.48-1.45-.76-2.99-.76-4.59s.27-3.14.76-4.59l-7.98-6.19C.92 16.46 0 20.12 0 24c0 3.88.92 7.54 2.56 10.78l7.97-6.19z'],
    ['#34A853', 'M24 48c6.48 0 11.93-2.13 15.89-5.81l-7.73-6c-2.15 1.45-4.92 2.3-8.16 2.3-6.26 0-11.57-4.22-13.47-9.91l-7.98 6.19C6.51 42.62 14.62 48 24 48z']] },
  apple: { vb: '0 0 24 24', paths: [['currentColor', 'M16.37 1.43c0 1.14-.5 2.27-1.18 3.08-.74.9-1.99 1.57-2.99 1.57-.12 0-.23-.02-.3-.03-.01-.06-.04-.22-.04-.39 0-1.15.57-2.27 1.21-2.98.8-.94 2.14-1.64 3.25-1.68.03.13.05.28.05.43zm4.56 15.71c-.03.07-.46 1.58-1.52 3.12-.94 1.34-1.94 2.71-3.43 2.71-1.52 0-1.9-.88-3.63-.88-1.7 0-2.3.91-3.67.91-1.38 0-2.33-1.26-3.43-2.8-1.29-1.82-2.32-4.63-2.32-7.28 0-4.28 2.8-6.55 5.55-6.55 1.45 0 2.68.95 3.6.95.87 0 2.22-1.01 3.9-1.01.61 0 2.89.06 4.37 2.19-.13.09-2.38 1.37-2.38 4.19 0 3.26 2.85 4.42 2.96 4.45z']] },
};
export function brand(name) {
  const b = BRANDS[name];
  const svg = document.createElementNS(SVGNS, 'svg');
  svg.setAttribute('viewBox', b.vb);
  svg.setAttribute('class', 'brand-ic');
  svg.setAttribute('aria-hidden', 'true');
  for (const [fill, d] of b.paths) {
    const p = document.createElementNS(SVGNS, 'path');
    p.setAttribute('d', d); p.setAttribute('fill', fill);
    svg.append(p);
  }
  return svg;
}
export function icon(name, cls = '') {
  const svg = document.createElementNS(SVGNS, 'svg');
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('class', 'ic ' + cls);
  svg.setAttribute('aria-hidden', 'true');
  for (const [tag, attrs] of ICONS[name] || []) {
    const el = document.createElementNS(SVGNS, tag);
    for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, String(v));
    svg.append(el);
  }
  return svg;
}
export const tile = (name, color, lg) => h('span', { class: `tile t-${color}${lg ? ' lg' : ''}` }, icon(name));

// Run an async action while a button shows a spinner.
export async function busy(btn, fn) {
  btn.disabled = true; btn.classList.add('busy');
  try { return await fn(); } finally { btn.disabled = false; btn.classList.remove('busy'); }
}

export function clear(el) { while (el.firstChild) el.firstChild.remove(); return el; }

// ---- API ----
let csrf = '';
export function setCSRF(t) { csrf = t || ''; }

// When the server answers {reauth:true} (sensitive change, sign-in too old),
// ask the user to confirm it's them, then retry the request once.
let reauthHandler = null;
export function onReauth(fn) { reauthHandler = fn; }

export class ApiError extends Error {}

export async function api(method, path, body, opts = {}) {
  const init = { method, headers: {}, credentials: 'same-origin' };
  if (method !== 'GET') init.headers['X-CSRF-Token'] = csrf;
  if (body instanceof FormData) init.body = body;
  else if (body !== undefined) { init.headers['Content-Type'] = 'application/json'; init.body = JSON.stringify(body); }
  const res = await fetch('/api' + path, init);
  if (res.status === 401 && !opts.allow401) { window.dispatchEvent(new Event('sipdeck:logout')); throw new ApiError('Please log in again'); }
  const data = res.headers.get('Content-Type')?.includes('json') ? await res.json() : null;
  if (res.status === 403 && data?.reauth && reauthHandler && !opts.retried) {
    if (await reauthHandler()) return api(method, path, body, { ...opts, retried: true });
    throw new ApiError('Not confirmed — nothing was changed.');
  }
  if (!res.ok) throw new ApiError((data && data.error) || `Request failed (${res.status})`);
  if (method !== 'GET') window.dispatchEvent(new Event('sipdeck:changed'));
  return data;
}

// ---- feedback ----
export function toast(msg, bad = false) {
  const t = h('div', { class: 'toast' + (bad ? ' bad' : ''), role: 'status' }, msg);
  document.getElementById('toasts').append(t);
  setTimeout(() => t.remove(), bad ? 7000 : 3500);
}

export async function attempt(fn, okMsg) {
  try { const r = await fn(); if (okMsg) toast(okMsg); return r; }
  catch (e) { toast(e.message, true); throw e; }
}

// Sheet-style dialog: Cancel · Title · Save in the header, like iOS.
// opts.init(ctrl) gets {save, close} so bodies can enable Save later.
export function modal(title, body, { onSave, saveLabel = 'Save', wide = false, init, cls = '', cancelLabel = 'Cancel' } = {}) {
  return new Promise((resolve) => {
    const err = h('div', { class: 'err', hidden: true });
    const prevFocus = document.activeElement;
    const close = (v) => { bg.remove(); document.removeEventListener('keydown', esc); window.removeEventListener('hashchange', onHash); prevFocus?.focus?.(); resolve(v); };
    const onHash = () => close(null); // following a link closes the sheet
    // Only the top-most sheet closes on Escape (sheets can stack).
    const esc = (e) => { if (e.key === 'Escape' && bg === [...document.querySelectorAll('.modal-bg')].pop()) close(null); };
    const save = h('button', { class: 'btn primary small', type: 'submit' }, saveLabel);
    const form = h('form', { class: 'modal ' + cls + (wide ? ' wide' : ''), role: 'dialog', 'aria-modal': 'true', 'aria-label': title, onsubmit: async (e) => {
      e.preventDefault();
      if (!onSave) return close(true);
      err.hidden = true;
      try { close(await busy(save, onSave) ?? true); }
      catch (ex) { err.textContent = ex.message; err.hidden = false; err.scrollIntoView({ block: 'nearest' }); }
    } },
      h('header', {}, h('span', { class: 'left' }, h('button', { class: 'btn plain', type: 'button', onclick: () => close(null) }, onSave ? cancelLabel : 'Done')),
        h('span', { class: 'title' }, title), h('span', { class: 'right' }, onSave ? save : null)),
      h('div', { class: 'body' }, h('div', { class: 'form' }, err, body)));
    const bg = h('div', { class: 'modal-bg', onmousedown: (e) => { if (e.target === bg) close(null); } }, form);
    document.body.append(bg);
    document.addEventListener('keydown', esc);
    window.addEventListener('hashchange', onHash);
    if (init) init({ save, close, error: (m) => { err.textContent = m; err.hidden = !m; } });
    setTimeout(() => form.querySelector('.body input:not([type=checkbox]),.body select,.body textarea')?.focus(), 40);
  });
}

export function confirmBox(msg, label = 'Delete') {
  return modal('Are you sure?', h('p', {}, msg), { saveLabel: label });
}

// ---- formatting ----
export const fmtTime = (t) => t ? new Date(t).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' }) : '—';
export const fmtSecs = (s) => { s = Math.round(s || 0); return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`; };
export function pill(text, kind = '') { return h('span', { class: 'pill ' + kind }, text); }

// ---- form fields ----
// A field spec: {key, label, type, hint, options, required, ...}. Each
// renderer returns {el, get()} so forms can be built from data.
export function field(spec, value) {
  const id = 'f-' + spec.key + '-' + Math.random().toString(36).slice(2, 7);
  const wrap = (input, inline) => h('div', { class: 'field' },
    inline ? null : h('label', { for: id }, spec.label), input, spec.hint ? h('div', { class: 'hint' }, spec.hint) : null);
  const t = spec.type || 'text';
  if (t === 'checkbox') {
    const i = h('input', { type: 'checkbox', class: 'switch', role: 'switch', id, checked: !!value });
    return { el: h('div', { class: 'field' }, h('div', { class: 'switchrow' },
      h('label', { for: id }, h('div', { class: 'lbl' }, spec.label), spec.hint ? h('div', { class: 'hint' }, spec.hint) : null), i)), get: () => i.checked };
  }
  if (t === 'select') {
    const opts = typeof spec.options === 'function' ? spec.options() : spec.options;
    const s = h('select', { id }, spec.blank !== undefined ? h('option', { value: '' }, spec.blank) : null,
      opts.map(([v, l]) => h('option', { value: v }, l)));
    s.value = value ?? (spec.blank !== undefined ? '' : opts[0]?.[0] ?? '');
    return { el: wrap(s), get: () => s.value };
  }
  if (t === 'multi') {
    const opts = typeof spec.options === 'function' ? spec.options() : spec.options;
    const set = new Set(value || []);
    const boxes = opts.map(([v, l]) => { const c = h('input', { type: 'checkbox', value: v, checked: set.has(v) }); return [v, c, h('label', { class: 'check' }, c, l)]; });
    const el = h('div', { class: 'field' }, h('label', {}, spec.label),
      boxes.length ? h('div', { class: 'checks' }, boxes.map((b) => b[2])) : h('div', { class: 'muted' }, spec.emptyText || 'Nothing to choose yet'),
      spec.hint ? h('div', { class: 'hint' }, spec.hint) : null);
    return { el, get: () => boxes.filter((b) => b[1].checked).map((b) => b[0]) };
  }
  if (t === 'order') { // ordered multi-select (e.g. trunk failover order)
    const opts = typeof spec.options === 'function' ? spec.options() : spec.options;
    let list = [...(value || [])];
    const box = h('div');
    const label = (v) => (opts.find((o) => o[0] === v) || [v, v])[1];
    const draw = () => {
      clear(box);
      list.forEach((v, i) => box.append(h('div', { class: 'row ordrow' }, h('span', { class: 'pill' }, String(i + 1)), label(v),
        h('button', { class: 'btn small', type: 'button', disabled: i === 0, onclick: () => { [list[i - 1], list[i]] = [list[i], list[i - 1]]; draw(); } }, '↑'),
        h('button', { class: 'btn small danger', type: 'button', onclick: () => { list.splice(i, 1); draw(); } }, 'Remove'))));
      const rest = opts.filter((o) => !list.includes(o[0]));
      if (rest.length) {
        const s = h('select', {}, h('option', { value: '' }, '+ Add…'), rest.map(([v, l]) => h('option', { value: v }, l)));
        s.onchange = () => { if (s.value) { list.push(s.value); draw(); } };
        box.append(s);
      }
    };
    draw();
    return { el: h('div', { class: 'field' }, h('label', {}, spec.label), box, spec.hint ? h('div', { class: 'hint' }, spec.hint) : null), get: () => list };
  }
  if (t === 'list') {
    const i = h('input', { type: 'text', id, value: (value || []).join(', '), placeholder: spec.placeholder });
    return { el: wrap(i), get: () => i.value.split(/[,\s]+/).map((x) => x.trim()).filter(Boolean) };
  }
  if (t === 'number') {
    const i = h('input', { type: 'number', id, value: value ?? spec.default ?? '', min: spec.min, max: spec.max });
    return { el: wrap(i), get: () => (i.value === '' ? 0 : Number(i.value)) };
  }
  if (t === 'secret') {
    const i = h('input', { type: 'password', id, value: value ?? '', autocomplete: 'new-password', placeholder: spec.placeholder });
    const show = h('button', { class: 'btn small', type: 'button', onclick: async () => {
      if (i.value === '••••••••' && spec.reveal) i.value = await spec.reveal();
      i.type = i.type === 'password' ? 'text' : 'password';
    } }, 'Show');
    return { el: wrap(h('div', { class: 'secret' }, i, show)), get: () => i.value };
  }
  if (t === 'custom') return spec.render(value);
  const i = h('input', { type: t === 'email' ? 'email' : t === 'time' ? 'time' : 'text', id, value: value ?? '', placeholder: spec.placeholder, autocomplete: 'off' });
  return { el: wrap(i), get: () => i.value.trim() };
}

// Build a form from specs; returns {el, values()}.
export function form(specs, obj = {}) {
  const fs = specs.filter((s) => !s.when || s.when(obj)).map((s) => [s, field(s, obj[s.key])]);
  const layout = [];
  for (let i = 0; i < fs.length; i++) {
    const [s, f] = fs[i];
    if (s.half && fs[i + 1]?.[0].half) { layout.push(h('div', { class: 'two' }, f.el, fs[i + 1][1].el)); i++; }
    else layout.push(f.el);
  }
  return { el: h('div', { class: 'form' }, layout), values: () => Object.fromEntries(fs.map(([s, f]) => [s.key, f.get()])) };
}

export function table(cols, rows, empty = 'Nothing here yet.') {
  if (!rows.length) return h('div', { class: 'table-wrap' }, h('div', { class: 'empty' }, empty));
  return h('div', { class: 'table-wrap' }, h('table', {},
    h('thead', {}, h('tr', {}, cols.map((c) => h('th', {}, c.label)))),
    h('tbody', {}, rows.map((r) => h('tr', {}, cols.map((c) => h('td', { class: c.class, 'data-label': c.label || null }, c.get(r))))))));
}
