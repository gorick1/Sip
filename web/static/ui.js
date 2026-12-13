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
  chat: [P('M21 15a2 2 0 0 1-2 2H8l-5 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z')],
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
  shield: [P('M12 3l8 3v6c0 5-3.5 8-8 9-4.5-1-8-4-8-9V6z'), P('M9 12l2 2 4-4')],
  devices: [R(2, 4, 14, 10), P('M6 18h6M9 14v4'), R(18, 8, 4, 10, 1)],
  share: [P('M12 3v12'), P('M8 7l4-4 4 4'), P('M5 11v9h14v-9')],
  more: [C(5, 12, 1.2), C(12, 12, 1.2), C(19, 12, 1.2)],
  link: [P('M10 13a5 5 0 0 0 7.5.5l3-3a5 5 0 0 0-7-7l-1.7 1.7'), P('M14 11a5 5 0 0 0-7.5-.5l-3 3a5 5 0 0 0 7 7l1.7-1.7')],
  lock: [R(4, 11, 16, 10, 2), P('M8 11V7a4 4 0 0 1 8 0v4')],
  tree: [R(9, 2, 6, 5, 1), R(2, 17, 6, 5, 1), R(16, 17, 6, 5, 1), P('M12 7v5M5 17v-2.5a2.5 2.5 0 0 1 2.5-2.5h9a2.5 2.5 0 0 1 2.5 2.5V17')],
  clock: [C(12, 12, 9), P('M12 7v5l3 2')],
  hangup: [P('M3.7 14.6c-.6-.6-.6-1.6 0-2.2C6.3 9.8 9 8.5 12 8.5s5.7 1.3 8.3 3.9c.6.6.6 1.6 0 2.2l-1.6 1.6a1.5 1.5 0 0 1-2 .1l-1.9-1.5a1.5 1.5 0 0 1-.5-1.4l.3-1.5a9 9 0 0 0-5.2 0l.3 1.5a1.5 1.5 0 0 1-.5 1.4l-1.9 1.5a1.5 1.5 0 0 1-2-.1z')],
  back: [P('M9 14 4 9l5-5'), P('M4 9h10.5a5.5 5.5 0 0 1 0 11H11')],
  list: [P('M8 6h13M8 12h13M8 18h13'), C(3.5, 6, 1), C(3.5, 12, 1), C(3.5, 18, 1)],
  target: [C(12, 12, 7), C(12, 12, 2.5), P('M12 2v3M12 19v3M2 12h3M19 12h3')],
  minus: [P('M5 12h14')],
  'chevron-down': [P('M6 9l6 6 6-6')],
  'chevron-up': [P('M6 15l6-6 6 6')],
  megaphone: [P('M3 11v2a1 1 0 0 0 1 1h2l5 4V6L6 10H4a1 1 0 0 0-1 1z'), P('M15.5 8.5a5 5 0 0 1 0 7M18.5 5.5a9 9 0 0 1 0 13')],
  bolt: [P('M13 2 4 14h7l-1 8 9-12h-7z')],
  pulse: [P('M3 12h4l2.5-6 4 12 2.5-6H21')],
  image: [R(3, 4, 18, 16, 2), C(8.5, 9.5, 1.5), P('M21 16l-5-5-9 9')],
  book: [P('M4 4.5A2.5 2.5 0 0 1 6.5 2H20v17H6.5A2.5 2.5 0 0 0 4 21.5z'), P('M4 21.5A2.5 2.5 0 0 1 6.5 19H20v3H6.5'), C(12, 8.5, 2.2), P('M8.5 15a3.5 3.5 0 0 1 7 0')],
  ban: [C(12, 12, 9), P('M5.6 5.6l12.8 12.8')],
  forward: [P('M22 16.92v3a2 2 0 0 1-2.18 2 19.79 19.79 0 0 1-8.63-3.07 19.5 19.5 0 0 1-6-6 19.79 19.79 0 0 1-3.07-8.67A2 2 0 0 1 4.11 2h3'), P('M15 3h6v6M21 3l-7 7')],
  qr: [R(3, 3, 7, 7), R(14, 3, 7, 7), R(3, 14, 7, 7), P('M14 14h3v3h-3zM20 14v.01M14 20h.01M17 20h4v-3')],
  star: [P('M12 2.5l2.9 6 6.6.9-4.8 4.6 1.2 6.5L12 17.4 6.1 20.5l1.2-6.5L2.5 9.4l6.6-.9z')],
  tablet: [R(4, 2, 16, 20, 2), P('M11 18h2')],
  x: [P('M6 6l12 12M18 6L6 18')],
  doorbell: [R(6, 2, 12, 20, 3), C(12, 15, 2.5), R(9, 5, 6, 4, 1)],
  speaker: [R(5, 2, 14, 20, 3), C(12, 14, 4), C(12, 6.5, 1.2)],
};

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
export const tile = (name, lg) => h('span', { class: 'tile' + (lg ? ' lg' : '') }, icon(name));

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
  else if (body instanceof Blob) { init.headers['Content-Type'] = body.type || 'application/octet-stream'; init.body = body; }
  else if (body !== undefined) { init.headers['Content-Type'] = 'application/json'; init.body = JSON.stringify(body); }
  Object.assign(init.headers, opts.headers || {});
  let res;
  // Browsers only say "Load failed" / "Failed to fetch" here. The usual causes
  // are a restart, or a new certificate this tab hasn't accepted yet.
  try { res = await fetch('/api' + path, init); } catch {
    throw new ApiError(navigator.onLine === false ? 'This device is offline. Check its Wi-Fi and try again.'
      : 'Can’t reach SipDeck. Reload this page; if your browser shows a security warning, accept it once more.');
  }
  // opts.raw: hand back the response itself (file downloads).
  if (opts.raw && res.ok) return res;
  if (res.status === 401 && !opts.allow401) { window.dispatchEvent(new Event('sipdeck:logout')); throw new ApiError('Please log in again'); }
  const data = res.headers.get('Content-Type')?.includes('json') ? await res.json() : null;
  if (res.status === 403 && data?.reauth && reauthHandler && !opts.retried) {
    if (await reauthHandler()) return api(method, path, body, { ...opts, retried: true });
    throw new ApiError('Not confirmed — nothing was changed.');
  }
  if (!res.ok) { const e = new ApiError((data && data.error) || `Request failed (${res.status})`); e.body = data; e.status = res.status; throw e; }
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
    // Focus the first field, unless the user has already moved into the sheet.
    setTimeout(() => { if (!form.contains(document.activeElement)) form.querySelector('.body input:not([type=checkbox]),.body select,.body textarea')?.focus(); }, 40);
  });
}

export function confirmBox(msg, label = 'Delete') {
  return modal('Are you sure?', h('p', {}, msg), { saveLabel: label, onSave: async () => true });
}

// ---- formatting ----
// fmtTime gives a friendly local time: "Today 11:24 AM", "Yesterday 9:02 PM",
// "Tomorrow 7:00 AM", "Mon 8:15 AM" within a week, "Dec 2, 10:28 AM" this year,
// otherwise the full date.
export const fmtTime = (t) => {
  if (!t) return '—';
  const d = new Date(t);
  if (isNaN(d)) return '—';
  const now = new Date();
  const time = d.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });
  const day = (x) => Math.round((new Date(x.getFullYear(), x.getMonth(), x.getDate()) - new Date(now.getFullYear(), now.getMonth(), now.getDate())) / 864e5);
  const diff = day(d);
  if (diff === 0) return 'Today ' + time;
  if (diff === -1) return 'Yesterday ' + time;
  if (diff === 1) return 'Tomorrow ' + time;
  if (diff > -7 && diff < 7) return d.toLocaleDateString([], { weekday: 'short' }) + ' ' + time;
  if (d.getFullYear() === now.getFullYear()) return d.toLocaleDateString([], { month: 'short', day: 'numeric' }) + ', ' + time;
  return d.toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' });
};
// US and Canada numbers read (555) 123-4567; other countries' are left alone.
export const prettyNumber = (n) => {
  const m = String(n || '').match(/^(?:\+?1)?([2-9]\d{2})(\d{3})(\d{4})$/);
  return m ? `(${m[1]}) ${m[2]}-${m[3]}` : n || '';
};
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

// A closed drawer for things most people don't need.
export const drawer = (title, sub, ...body) => h('details', { class: 'drawer' },
  h('summary', {}, h('span', { class: 'dt' }, title), sub ? h('span', { class: 'muted small-text' }, sub) : null, icon('chevron-down')), h('div', { class: 'drawer-body' }, body));

// The "⋯" button at the end of a row. items: [label, fn, danger?]
export function rowMenu(label, items) {
  const btn = h('button', { class: 'btn small icon rowmenu', type: 'button', 'aria-label': `More for ${label}`, title: 'More', 'aria-haspopup': 'menu', 'aria-expanded': 'false' }, icon('more'));
  btn.onclick = () => {
    if (btn.getAttribute('aria-expanded') === 'true') return;
    const close = (focus) => {
      menu.remove(); btn.setAttribute('aria-expanded', 'false');
      document.removeEventListener('pointerdown', away, true); window.removeEventListener('scroll', close0, true); window.removeEventListener('hashchange', close0);
      if (focus) btn.focus();
    };
    const close0 = () => close(false);
    const away = (e) => { if (!menu.contains(e.target)) close(false); };
    const menu = h('div', { class: 'popmenu', role: 'menu', 'aria-label': `More for ${label}` }, items.filter(Boolean).map(([l, fn, danger]) =>
      h('button', { type: 'button', role: 'menuitem', class: danger ? 'danger' : '', onclick: () => { close(true); fn(); } }, l)));
    menu.onkeydown = (e) => {
      const all = [...menu.children]; const i = all.indexOf(document.activeElement);
      if (e.key === 'Escape' || e.key === 'Tab') { close(true); e.preventDefault(); e.stopPropagation(); }
      else if (e.key === 'ArrowDown') { all[(i + 1) % all.length].focus(); e.preventDefault(); }
      else if (e.key === 'ArrowUp') { all[(i - 1 + all.length) % all.length].focus(); e.preventDefault(); }
    };
    document.body.append(menu);
    const r = btn.getBoundingClientRect();
    menu.style.left = Math.max(8, Math.min(r.right - menu.offsetWidth, window.innerWidth - menu.offsetWidth - 8)) + 'px';
    menu.style.top = (r.bottom + menu.offsetHeight + 12 > window.innerHeight ? r.top - menu.offsetHeight - 4 : r.bottom + 4) + 'px';
    btn.setAttribute('aria-expanded', 'true');
    menu.firstChild.focus({ preventScroll: true });
    setTimeout(() => { document.addEventListener('pointerdown', away, true); window.addEventListener('scroll', close0, true); window.addEventListener('hashchange', close0); });
  };
  return btn;
}

// Build a form from specs; returns {el, values()}.
export function form(specs, obj = {}) {
  // A spec with `section` (and no key) is a heading that splits a long form.
  const fs = specs.filter((s) => !s.when || s.when(obj)).map((s) => [s, s.section ? null : field(s, obj[s.key])]);
  const arrange = (list) => {
    const layout = [];
    for (let i = 0; i < list.length; i++) {
      const [s, f] = list[i];
      if (s.section) { layout.push(h('div', { class: 'form-section' }, h('h3', {}, s.section), s.hint ? h('div', { class: 'muted small-text' }, s.hint) : null)); continue; }
      if (s.half && list[i + 1]?.[0].half && !list[i + 1][0].section) { layout.push(h('div', { class: 'two' }, f.el, list[i + 1][1].el)); i++; }
      else layout.push(f.el);
    }
    return layout;
  };
  // Specs marked `advanced` are rarely needed: they sit together in one
  // closed drawer at the end, and are still saved with everything else.
  const adv = fs.filter(([s]) => s.advanced);
  return { el: h('div', { class: 'form' }, arrange(fs.filter(([s]) => !s.advanced)), adv.length ? drawer('Advanced', 'Most homes never need these', h('div', { class: 'form' }, arrange(adv))) : null), values: () => Object.fromEntries(fs.filter(([, f]) => f).map(([s, f]) => [s.key, f.get()])) };
}

// Empty tables show the current page's own icon unless told otherwise.
let pageIcon = 'list';
export function setPageIcon(name) { pageIcon = name || 'list'; }

export function table(cols, rows, empty = 'Nothing here yet.', opts = {}) {
  const cls = 'table-wrap' + (opts.class ? ' ' + opts.class : '');
  if (!rows.length) return h('div', { class: cls }, h('div', { class: 'empty' }, h('span', { class: 'empty-ic' }, icon(opts.icon || pageIcon)), h('div', {}, empty)));
  return h('div', { class: cls }, h('table', {},
    h('thead', {}, h('tr', {}, cols.map((c) => h('th', {}, c.label)))),
    h('tbody', {}, rows.map((r) => h('tr', {}, cols.map((c) => h('td', { class: c.class, 'data-label': typeof c.label === 'string' && c.label ? c.label : null }, c.get(r))))))));
}

// The provisioning URL, password hidden until asked for (it gives every
// phone its SIP password, so revealing it may ask "confirm it's you").
export function provURL(prov, cls = 'mono') {
  const code = h('code', { class: cls, id: 'prov-url' }, prov.url);
  let full = null;
  const reveal = async () => { if (!full) full = (await api('POST', '/provisioning/reveal')).url; return full; };
  const show = h('button', { class: 'btn small', type: 'button', id: 'prov-show' }, 'Show');
  show.onclick = () => busy(show, async () => {
    if (show.textContent === 'Hide') { code.textContent = prov.url; show.textContent = 'Show'; return; }
    try { code.textContent = await reveal(); show.textContent = 'Hide'; } catch (e) { toast(e.message, true); }
  });
  const copy = h('button', { class: 'btn small', type: 'button', id: 'prov-copy' }, 'Copy');
  copy.onclick = () => busy(copy, async () => {
    try { await navigator.clipboard.writeText(await reveal()); toast('Copied'); } catch (e) {
      // Safari refuses the clipboard after a password prompt: show it to copy by hand.
      if (full) { code.textContent = full; show.textContent = 'Hide'; toast('Select the address to copy it'); } else toast(e.message || 'Copy failed', true);
    }
  });
  return { code, show, copy };
}
