import { h, clear, api, setCSRF, toast, attempt, modal, confirmBox, fmtTime, fmtSecs, pill, field, form, table, icon, tile, busy, onReauth, setPageIcon, provURL } from './ui.js';
import { accountsPage, reauthSheet, inviteScreen, installHint, installCard, isStandalone, initial } from './accounts.js';
import { ttsSheet, voicePage, voicePicker, playButton, voiceLabel } from './voice.js';
import { flowPage } from './flow.js';
import { phoneSettingsPage } from './phonesettings.js';
import { intercomPage, haPage } from './intercom.js';
import { contactsPage, screeningPage, followMePage, phoneAppSheet } from './people.js';
import { doorsPage } from './doors.js';
import { callsPage, liveCalls, callCols } from './calls.js';
import { backupsPage } from './backups.js';
import { mailCard } from './mail.js';
import { securityPage } from './security.js';
import { wizardPage } from './wizard.js';
import { updatesPage } from './updates.js';
import { musicPage, mohSourceField, mohPlaylistFields } from './music.js';
import { healthPage } from './health.js';
import { activityPage } from './activity.js';

const app = document.getElementById('app');
let session = null;
let status = null;

// ---------------- lookups shared by forms ----------------
const L = { extensions: [], trunks: [], media: [], moh: [], ringgroups: [], keyprofiles: [], settingprofiles: [], characters: [], menus: [], ivrs: [], timerules: [], pagegroups: [], haactions: [] };
async function lookups(...names) {
  await Promise.all(names.map(async (n) => { L[n] = (await api('GET', '/' + n)) || []; }));
}
const extOpts = () => L.extensions.map((e) => [e.id, `${e.number} · ${e.name}`]);
const trunkOpts = () => L.trunks.map((t) => [t.id, `${t.name} (${KIND[t.kind] || t.kind})`]);
const mediaOpts = (cat) => () => L.media.filter((m) => !cat || m.category === cat || cat === '*').map((m) => [m.id, m.name]);
const mohOpts = () => L.moh.map((m) => [m.id, m.name]);
const extName = (id) => { const e = L.extensions.find((x) => x.id === id); return e ? `${e.number} · ${e.name}` : '—'; };
const KIND = { telnyx: 'Telnyx', ai: 'AI agent', homeassistant: 'Home Assistant', generic: 'Generic SIP' };
const CODECS = [['g722', 'G.722 (HD)'], ['ulaw', 'G.711 µ-law'], ['alaw', 'G.711 A-law'], ['opus', 'Opus'], ['g729', 'G.729'], ['gsm', 'GSM']];

// ---------------- shell ----------------
const NAV = [
  ['', 'Overview', 'dashboard', 'home', 'blue'],
  ['Phones', null],
  ['', 'Extensions', 'extensions', 'person', 'blue'],
  ['', 'Phones & discovery', 'phones', 'phone', 'green'],
  ['', 'Key layouts', 'keyprofiles', 'keys', 'indigo'],
  ['', 'Phone settings', 'phonesettings', 'sliders', 'gray'],
  ['', 'Contacts', 'contacts', 'book', 'green'],
  ['Calls', null],
  ['', 'Call history', 'calls', 'list', 'blue'],
  ['', 'Call flow', 'flow', 'tree', 'indigo'],
  ['', 'Ring groups', 'ringgroups', 'users', 'orange'],
  ['', 'Intercom & paging', 'intercom', 'megaphone', 'orange'],
  ['', 'Doorbells', 'doors', 'doorbell', 'orange'],
  ['', 'Follow-me', 'followme', 'forward', 'teal'],
  ['', 'Spam screening', 'screening', 'ban', 'red'],
  ['', 'Trunks', 'trunks', 'cloud', 'teal'],
  ['', 'Routes', 'routes', 'route', 'purple'],
  ['', 'Feature codes', 'featurecodes', 'hash', 'pink'],
  ['Audio', null],
  ['', 'Voice studio', 'voice', 'wave', 'purple'],
  ['', 'Media & hold music', 'media', 'music', 'red'],
  ['', 'Music', 'music', 'speaker', 'pink'],
  ['', 'Voicemail', 'voicemail', 'voicemail', 'cyan'],
  ['', 'Wake-up calls', 'wakeup', 'alarm', 'orange'],
  ['System', null],
  ['', 'Health', 'health', 'pulse', 'green'],
  ['', 'Updates', 'updates', 'refresh', 'blue'],
  ['', 'Home Assistant', 'homeassistant', 'bolt', 'teal'],
  ['', 'Accounts', 'accounts', 'person', 'blue'],
  ['', 'Security', 'security', 'shield', 'red'],
  ['', 'Activity log', 'activity', 'list', 'gray'],
  ['', 'Backups & history', 'backups', 'refresh', 'green'],
  ['', 'Settings', 'settings', 'gear', 'gray'],
];

// Bottom tab bar on phones (the sidebar is hidden there).
const TABS = [['dashboard', 'Overview', 'home'], ['extensions', 'Extensions', 'person'], ['phones', 'Phones', 'phone'], ['voicemail', 'Voicemail', 'voicemail'], ['more', 'More', 'more']];

let applyBtn, astDot, side;

function shell() {
  side = h('nav', { class: 'side', 'aria-label': 'Main' },
    h('div', { class: 'brand' }, h('span', { class: 'brand-mark' }, icon('phone')), 'SipDeck'),
    h('button', { class: 'search-btn', type: 'button', onclick: palette }, icon('search'), 'Search', h('kbd', {}, navigator.platform.includes('Mac') ? '⌘K' : 'Ctrl K')),
    h('div', { class: 'nav' }, NAV.map(([sect, label, route, ic, color]) => label === null
      ? h('div', { class: 'sect' }, sect)
      : h('a', { href: '#/' + route, 'data-route': route }, tile(ic, color), label))));
  applyBtn = h('button', { class: 'btn', onclick: applyChanges }, 'Apply changes');
  astDot = h('span', { class: 'dot', title: 'Asterisk connection' });
  const content = h('div', { class: 'content', id: 'content' });
  tabbar = h('nav', { class: 'tabbar', 'aria-label': 'Sections' }, TABS.map(([r, label, ic]) =>
    h('a', { href: '#/' + r, 'data-route': r }, icon(ic), h('span', {}, label))));
  app.replaceChildren(h('div', { class: 'shell' }, side,
    h('div', { class: 'main' },
      h('div', { class: 'loadbar', id: 'loadbar', role: 'progressbar', 'aria-label': 'Loading' }),
      h('div', { class: 'top' },
        h('span', { class: 'brand-mini' }, h('span', { class: 'brand-mark' }, icon('phone'))),
        h('span', { class: 'status-chip' }, astDot, h('span', { id: 'astlabel' }, 'Asterisk')),
        h('span', { class: 'spacer' }),
        applyBtn,
        h('a', { class: 'user-chip', href: '#/accounts', title: 'Your account' }, h('span', { class: 'avatar' }, initial(session.username)), h('span', { class: 'name' }, session.username)),
        h('button', { class: 'btn icon plain logout-btn', title: 'Log out', 'aria-label': 'Log out', onclick: logout }, icon('logout'))),
      content)), tabbar, ...[installHint()].filter(Boolean));
}
let tabbar;

// Spotlight-style quick search over pages and common actions (⌘K).
function palette() {
  if (document.querySelector('.palette')) return;
  const items = [
    ...NAV.filter((n) => n[1]).map(([, label, route, ic, color]) => ({ label, sub: 'Page', ic, color, go: () => { location.hash = '#/' + route; } })),
    { label: 'Write a prompt with text-to-speech', sub: 'Action', ic: 'sparkle', color: 'purple', go: () => ttsSheet({}) },
    { label: 'Schedule a wake-up call', sub: 'Action', ic: 'alarm', color: 'orange', go: () => { sessionStorage.setItem('wakeTab', 'calls'); location.hash = '#/wakeup'; } },
    { label: 'Scan the network for phones', sub: 'Action', ic: 'radar', color: 'green', go: () => { location.hash = '#/phones'; } },
    { label: 'Apply changes', sub: 'Action', ic: 'check', color: 'blue', go: applyChanges },
  ];
  const q = h('input', { type: 'search', placeholder: 'Search SipDeck', 'aria-label': 'Search' });
  const list = h('div', { class: 'results', role: 'listbox' });
  let sel = 0; let shown = items;
  const draw = () => {
    const t = q.value.trim().toLowerCase();
    shown = items.filter((i) => !t || t.split(/\s+/).every((w) => i.label.toLowerCase().includes(w)));
    sel = Math.min(sel, Math.max(0, shown.length - 1));
    list.replaceChildren(...shown.map((i, n) => h('div', { class: 'item' + (n === sel ? ' sel' : ''), role: 'option', onclick: () => run(i) }, tile(i.ic, i.color), i.label, h('span', { class: 'sub' }, i.sub))));
    if (!shown.length) list.append(h('div', { class: 'empty' }, 'No matches'));
  };
  let ctrl;
  const run = (i) => { ctrl.close(null); i.go(); };
  q.oninput = () => { sel = 0; draw(); };
  q.onkeydown = (e) => {
    if (e.key === 'ArrowDown') { sel = Math.min(sel + 1, shown.length - 1); draw(); e.preventDefault(); }
    else if (e.key === 'ArrowUp') { sel = Math.max(sel - 1, 0); draw(); e.preventDefault(); }
    else if (e.key === 'Enter') { e.preventDefault(); if (shown[sel]) run(shown[sel]); }
  };
  draw();
  modal('Search', h('div', {}, q, list), { cls: 'palette', init: (c) => { ctrl = c; const f = q.closest('form'); f.querySelector('header').hidden = true; f.querySelector('.body').className = ''; setTimeout(() => q.focus(), 30); } });
}
document.addEventListener('keydown', (e) => {
  if (session && (e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') { e.preventDefault(); palette(); }
});

async function refreshStatus() {
  if (!session) return;
  try {
    status = await api('GET', '/status');
    astDot.className = 'dot' + (status.asterisk ? ' ok' : '');
    document.getElementById('astlabel').textContent = status.asterisk ? 'Asterisk connected' : 'Asterisk offline';
    applyBtn.className = 'btn' + (status.dirty ? ' primary pulse' : '');
    applyBtn.textContent = status.dirty ? 'Apply changes' : 'Up to date';
  } catch { /* handled by api() */ }
}

async function applyChanges() {
  applyBtn.disabled = true;
  try {
    const r = await api('POST', '/apply');
    toast(r.warning ? r.warning : r.changed?.length ? `Applied: ${r.changed.join(', ')}` : 'Nothing changed');
  } catch (e) { toast(e.message, true); }
  applyBtn.disabled = false;
  refreshStatus();
}

async function logout() {
  try { await api('POST', '/logout'); } catch { /* ignore */ }
  session = null; setCSRF(''); boot();
}

// ---------------- auth screens ----------------
function loginScreen(setup) {
  const err = h('div', { class: 'err', hidden: true });
  const showErr = (m) => { err.textContent = m; err.hidden = !m; };
  const signedIn = (r) => { session = r; setCSRF(r.csrf); start(); };
  const brandEl = h('div', { class: 'brand' }, h('span', { class: 'brand-mark' }, icon('phone')), 'SipDeck');

  if (setup) {
    const f = form([{ key: 'token', label: 'Setup token', hint: 'Printed in the SipDeck log on first start, and saved in the data folder as setup-token.' },
      { key: 'username', label: 'Admin username', placeholder: 'admin' },
      { key: 'password', label: 'Password', type: 'secret', hint: 'At least 12 characters.' }]);
    const btn = h('button', { class: 'btn primary wide', type: 'submit' }, 'Create admin');
    app.replaceChildren(h('div', { class: 'login' }, h('form', { class: 'card', onsubmit: async (e) => {
      e.preventDefault(); showErr('');
      try { const r = await busy(btn, () => api('POST', '/setup', f.values(), { allow401: true })); location.hash = '#/welcome'; signedIn(r); } catch (ex) { showErr(ex.message); }
    } }, brandEl, h('h1', {}, 'Welcome! Create your admin account.'), h('div', { class: 'form' }, err, f.el, btn))));
    return;
  }

  // Plain inputs with autocomplete hints so iCloud Keychain / password
  // managers can fill and save the password.
  const user = h('input', { type: 'text', autocomplete: 'username', autocapitalize: 'none', spellcheck: 'false', placeholder: 'Username', 'aria-label': 'Username' });
  const pw = h('input', { type: 'password', autocomplete: 'current-password', placeholder: 'Password', 'aria-label': 'Password' });
  const btn = h('button', { class: 'btn primary wide', type: 'submit' }, 'Sign in');
  app.replaceChildren(h('div', { class: 'login' }, h('form', { class: 'card', onsubmit: async (e) => {
    e.preventDefault(); showErr('');
    try {
      const r = await busy(btn, () => api('POST', '/login', { username: user.value.trim(), password: pw.value }, { allow401: true }));
      if (r.totp_required) return codeScreen(r.ticket);
      signedIn(r);
    } catch (ex) { showErr(ex.message); }
  } }, brandEl, h('h1', {}, 'Sign in to your phone system'), h('div', { class: 'form' }, err, user, pw, btn))));

  // Second step: a code from the authenticator app, or a recovery code.
  function codeScreen(ticket) {
    const code = h('input', { type: 'text', id: 'totp-code', inputmode: 'numeric', autocomplete: 'one-time-code', autocapitalize: 'none', spellcheck: 'false', maxlength: 12, placeholder: '123456' });
    const go = h('button', { class: 'btn primary wide', type: 'submit' }, 'Continue');
    app.replaceChildren(h('div', { class: 'login' }, h('form', { class: 'card', onsubmit: async (e) => {
      e.preventDefault(); showErr('');
      try {
        const r = await busy(go, () => api('POST', '/login/totp', { ticket, code: code.value.trim() }, { allow401: true }));
        if (r.recovery_left !== undefined) toast(`Signed in with a recovery code. ${r.recovery_left} left — make new ones in Accounts if you’re running low.`);
        signedIn(r);
      } catch (ex) { showErr(ex.message); if (/expired/.test(ex.message)) setTimeout(() => loginScreen(false), 1500); code.select(); }
    } }, brandEl, h('h1', {}, 'Enter your sign-in code'),
      h('div', { class: 'form' }, err, h('div', { class: 'field' }, h('label', { for: 'totp-code' }, 'Code from your authenticator app'), code,
        h('div', { class: 'hint' }, 'Lost your phone? Type one of your recovery codes instead.')), go,
        h('button', { class: 'btn plain', type: 'button', onclick: () => loginScreen(false) }, 'Back')))));
    setTimeout(() => code.focus(), 30);
  }
}

async function boot() {
  const inv = location.hash.match(/^#\/invite\/([A-Za-z0-9_-]{20,100})$/);
  if (inv) return inviteScreen(app, inv[1], (r) => { session = r; start(); });
  const s = await api('GET', '/session', undefined, { allow401: true });
  if (!s.authenticated) return loginScreen(s.setup_required);
  session = s; setCSRF(s.csrf); start();
}
onReauth(reauthSheet);
if ('serviceWorker' in navigator && window.isSecureContext) navigator.serviceWorker.register('/sw.js').catch(() => { /* untrusted certificate: no offline support */ });

function start() {
  shell();
  route();
  refreshStatus();
}
window.addEventListener('hashchange', route);
window.addEventListener('sipdeck:logout', () => { if (session) { session = null; boot(); } });
let statusTimer;
window.addEventListener('sipdeck:changed', () => { clearTimeout(statusTimer); statusTimer = setTimeout(refreshStatus, 300); });
setInterval(() => { if (session && document.visibilityState === 'visible') refreshStatus(); }, 15000);

const PAGES = {};
async function route() {
  if (!session) return;
  const name = (location.hash.replace(/^#\/?/, '') || 'dashboard').split(/[/?]/)[0];
  const page = PAGES[name] || PAGES.dashboard;
  side.classList.remove('open');
  for (const a of side.querySelectorAll('a')) a.classList.toggle('active', a.dataset.route === name);
  const inMore = !TABS.some(([r]) => r === name);
  for (const a of tabbar.querySelectorAll('a')) a.classList.toggle('active', a.dataset.route === name || (inMore && a.dataset.route === 'more'));
  window.scrollTo(0, 0);
  const label = NAV.find((n) => n[2] === name)?.[1] || (name === 'more' ? 'More' : null);
  setPageIcon(NAV.find((n) => n[2] === name)?.[3]);
  document.title = label && name !== 'dashboard' ? `${label} · SipDeck` : 'SipDeck';
  // Each visit renders into its own view: if you move on before a slow page
  // finishes, its late output lands in a detached element, not on top of the
  // page you went to.
  const view = h('div', { class: 'view' });
  document.getElementById('content').replaceChildren(view);
  const token = ++routeToken;
  const bar = document.getElementById('loadbar');
  const slow = setTimeout(() => { if (token === routeToken) bar.classList.add('on'); }, 200);
  try { await page(view); } catch (e) {
    view.append(h('div', { class: 'card page-error' }, tile('bolt', 'orange'), h('div', {}, h('h3', {}, 'This page couldn’t load'),
      h('p', { class: 'muted' }, e.message), h('button', { class: 'btn small', onclick: route }, icon('refresh'), 'Try again'))));
  } finally {
    clearTimeout(slow);
    if (token === routeToken) bar.classList.remove('on');
  }
}
let routeToken = 0;

function header(c, title, lede, ...actions) {
  c.append(h('div', { class: 'page-head' }, h('div', { class: 'titles' }, h('h1', {}, title), lede ? h('p', { class: 'lede' }, lede) : null),
    actions.length ? h('div', { class: 'row mb' }, actions) : null));
}

// Generic list + modal editor for a collection.
function crudPage({ title, lede, path, cols, fields, defaults = {}, empty, needs = [], rowActions, editTitle, below }) {
  return async function render(c) {
    await lookups(...needs);
    const items = (await api('GET', '/' + path)) || [];
    const edit = async (item) => {
      const obj = item ? structuredClone(item) : structuredClone(typeof defaults === 'function' ? defaults() : defaults);
      const specs = typeof fields === 'function' ? fields(obj) : fields;
      const f = form(specs, obj);
      const saved = await modal(item ? `Edit ${editTitle || title.replace(/s$/, '').toLowerCase()}` : `New ${editTitle || title.replace(/s$/, '').toLowerCase()}`, f.el, {
        wide: specs.some((s) => s.wide),
        onSave: async () => {
          const body = { ...obj, ...f.values() };
          delete body.id;
          return item ? api('PUT', `/${path}/${item.id}`, body) : api('POST', '/' + path, body);
        },
      });
      if (saved) { toast('Saved'); route(); }
    };
    header(c, title, lede, h('button', { class: 'btn primary', onclick: () => edit(null) }, icon('plus'), 'Add'));
    c.append(table([...cols, { label: '', class: 'actions', get: (r) => [
      ...(rowActions ? rowActions(r) : []),
      h('button', { class: 'btn small', onclick: () => edit(r) }, 'Edit'),
      r.builtin ? null : h('button', { class: 'btn small danger', onclick: async () => {
        if (await confirmBox(`Delete “${r.name || r.number || r.code}”?`)) { await attempt(() => api('DELETE', `/${path}/${r.id}`), 'Deleted'); route(); }
      } }, 'Delete')] }], items, empty || `No ${title.toLowerCase()} yet. Press Add to create the first one.`,
    { icon: NAV.find((n) => n[2] === location.hash.slice(2).split('?')[0])?.[3] }));
    if (below) await below(c, items);
  };
}

// ---------------- custom field renderers ----------------
function destField(label, key, opts = {}) {
  return { key, label, type: 'custom', render: (v) => {
    v = v || { type: opts.allowNone ? '' : 'extension', target: '', number: '' };
    const types = [['extension', 'Ring an extension'], ['ringgroup', 'Ring group'], ['ivr', 'Call menu'], ['timerule', 'Schedule (open hours)'], ['voicemail', 'Voicemail box'], ['page', 'Page group (speakers)'], ['trunk', 'Trunk / AI agent / Home Assistant'],
      ['playback', 'Play a recording'], ['moh', 'Hold music'], ['hangup', 'Hang up']];
    if (opts.wakeup) types.splice(9, 0, ['wakeup', 'Wake-up call menu']);
    const typeSel = h('select', {}, opts.allowNone ? h('option', { value: '' }, 'None') : null, types.map(([a, b]) => h('option', { value: a }, b)));
    typeSel.value = v.type || '';
    const tgt = h('select');
    const num = h('input', { type: 'text', placeholder: 'Number or extension to dial on the trunk', value: v.number || '' });
    const draw = () => {
      const t = typeSel.value;
      const o = { extension: extOpts(), voicemail: L.extensions.filter((e) => e.voicemail).map((e) => [e.id, `${e.number} · ${e.name}`]),
        ringgroup: L.ringgroups.map((g) => [g.id, `${g.number} · ${g.name}`]), trunk: trunkOpts(), playback: mediaOpts('*')(), moh: mohOpts(),
        ivr: L.ivrs.map((m) => [m.id, m.name]), timerule: L.timerules.map((r) => [r.id, r.name]), page: L.pagegroups.map((g) => [g.id, `${g.number} · ${g.name}`]) }[t];
      clear(tgt);
      tgt.hidden = !o;
      if (o) o.forEach(([a, b]) => tgt.append(h('option', { value: a }, b)));
      if (o && v.target && o.some((x) => x[0] === v.target)) tgt.value = v.target;
      num.hidden = t !== 'trunk';
    };
    typeSel.onchange = draw; draw();
    return { el: h('div', { class: 'field' }, h('label', {}, label), h('div', { class: 'form' }, typeSel, tgt, num)),
      get: () => {
        if (!typeSel.value) return null;
        const needsTarget = !['wakeup', 'hangup'].includes(typeSel.value);
        return { type: typeSel.value, target: needsTarget ? tgt.value : '', number: typeSel.value === 'trunk' ? num.value.trim() : '' };
      } };
  } };
}

const KEYTYPES = [['blf', 'BLF (busy lamp)'], ['speeddial', 'Speed dial'], ['intercom', 'Intercom (ext)'], ['page', 'Page group (number)'], ['ha', 'Home Assistant button'],
  ['line', 'Line'], ['park', 'Call park'], ['dtmf', 'DTMF'], ['voicemail', 'Voicemail'], ['dnd', 'Do not disturb'], ['none', 'Empty']];
const VALUED = ['blf', 'speeddial', 'park', 'dtmf', 'intercom', 'page', 'ha'];
function keysField(label, key, hint) {
  return { key, label, type: 'custom', wide: true, render: (v) => {
    const rows = (v || []).map((k) => ({ ...k }));
    const box = h('div');
    const draw = () => {
      clear(box);
      box.append(h('div', { class: 'keygrid' }, h('span', { class: 'h' }, '#'), h('span', { class: 'h' }, 'Type'), h('span', { class: 'h' }, 'Value (ext / number)'), h('span', { class: 'h' }, 'Label'), h('span'),
        rows.map((k, i) => {
          const t = h('select', { onchange: () => { const redraw = ['ha', 'page'].includes(k.type) !== ['ha', 'page'].includes(t.value) || ['ha', 'page'].includes(t.value); k.type = t.value; if (redraw) { k.value = ''; draw(); } } }, KEYTYPES.map(([a, b]) => h('option', { value: a }, b))); t.value = k.type || 'blf';
          k.type = t.value;
          return [h('span', { class: 'muted' }, String(i + 1)), t,
            (() => {
              if (k.type === 'ha' || k.type === 'page') {
                const list = k.type === 'ha' ? L.haactions.map((a) => [a.code, a.name]) : L.pagegroups.map((g) => [g.number, g.name]);
                const s = h('select', { onchange: () => { k.value = s.value; if (!k.label) k.label = (list.find((x) => x[0] === s.value) || [])[1]?.slice(0, 24) || ''; } },
                  h('option', { value: '' }, list.length ? 'Choose…' : (k.type === 'ha' ? 'No Home Assistant buttons yet' : 'No page groups yet')), list.map(([v, l]) => h('option', { value: v }, `${l} (${v})`)));
                s.value = k.value || '';
                return s;
              }
              return h('input', { type: 'text', value: k.value || '', list: 'extlist', oninput: (e) => { k.value = e.target.value.trim(); } });
            })(),
            h('input', { type: 'text', value: k.label || '', maxlength: 24, oninput: (e) => { k.label = e.target.value; } }),
            h('button', { class: 'btn small danger', type: 'button', title: 'Remove', onclick: () => { rows.splice(i, 1); draw(); } }, '✕')];
        })),
      h('datalist', { id: 'extlist' }, L.extensions.map((e) => h('option', { value: e.number }, e.name))),
      h('div', { class: 'row mt' }, h('button', { class: 'btn small', type: 'button', onclick: () => { rows.push({ type: 'blf', value: '', label: '' }); draw(); } }, icon('plus'), 'Add key'),
        h('button', { class: 'btn small', type: 'button', onclick: () => {
          for (const e of L.extensions) if (!rows.some((r) => r.type === 'blf' && r.value === e.number)) rows.push({ type: 'blf', value: e.number, label: e.name.slice(0, 24) });
          draw();
        } }, icon('plus'), 'BLF for every extension'),
        h('button', { class: 'btn small', type: 'button', onclick: () => {
          for (const e of L.extensions) if (!rows.some((r) => r.type === 'intercom' && r.value === e.number)) rows.push({ type: 'intercom', value: e.number, label: ('Intercom ' + e.name).slice(0, 24) });
          draw();
        } }, icon('plus'), 'Intercom for every extension')));
    };
    draw();
    return { el: h('div', { class: 'field' }, h('label', {}, label), box, hint ? h('div', { class: 'hint' }, hint) : null),
      get: () => rows.map((k) => ({ type: k.type, value: VALUED.includes(k.type) ? (k.value || '') : '', label: k.label || '' })) };
  } };
}

// A sound picker: choose a file, play it, or write a new one with TTS.
// ctx() may return {voice, style, name} defaults (e.g. a character's voice).
function mediaSelect(label, key, cat, hint, ctx) {
  return { key, label, type: 'custom', render: (v) => {
    const sel = h('select', { 'aria-label': label });
    const fill = (want) => {
      clear(sel);
      sel.append(h('option', { value: '' }, 'Built-in default'));
      L.media.filter((m) => cat === '*' || m.category === cat || m.category === 'prompt' || m.id === want).forEach((m) => sel.append(h('option', { value: m.id }, m.name + (m.text ? ' ✦' : ''))));
      sel.value = want || '';
    };
    fill(v);
    const play = playButton(() => (sel.value ? `/api/media/${sel.value}/audio` : null));
    const write = h('button', { class: 'btn small', type: 'button', title: 'Write it with text-to-speech' }, icon('sparkle'), 'Write');
    write.onclick = async () => {
      const cur = L.media.find((m) => m.id === sel.value);
      const d = ctx ? ctx() : {};
      const tts = cur && cur.text;
      const m = await ttsSheet({ title: label, text: tts ? cur.text : '', voice: tts ? cur.voice : d.voice, style: tts ? cur.style : d.style,
        name: tts ? cur.name : [d.name, label].filter(Boolean).join(' — '), fixedCategory: cat === '*' ? '' : cat, category: cat === '*' ? 'prompt' : cat,
        replace: tts ? cur.id : '', replaceName: tts ? cur.name : '' });
      if (!m) return;
      const i = L.media.findIndex((x) => x.id === m.id);
      if (i >= 0) L.media[i] = m; else L.media.push(m);
      fill(m.id);
    };
    return { el: h('div', { class: 'field' }, h('label', {}, label), h('div', { class: 'inline-field' }, sel, play, write), hint ? h('div', { class: 'hint' }, hint) : null),
      get: () => sel.value };
  } };
}

// ---------------- pages ----------------
PAGES.dashboard = async (c) => {
  await lookups('extensions', 'trunks');
  const [s, settings, speech] = await Promise.all([api('GET', '/status'), api('GET', '/settings'), api('GET', '/speech')]);
  const reg = new Set((s.contacts || []).filter((x) => /avail|reachable|unknown|created/i.test(x.status)).map((x) => x.endpoint));
  const hour = new Date().getHours();
  header(c, hour < 12 ? 'Good morning' : hour < 18 ? 'Good afternoon' : 'Good evening', 'Here’s how your phone system is doing.');
  const steps = [
    ['Tell SipDeck its address', 'So phones know where to register', !!settings.pbx_host, 'settings'],
    ['Add an extension', 'One per phone or person', s.counts.extensions > 0, 'extensions'],
    ['Adopt a phone', 'Scan the network and click Adopt', (s.counts.phones || 0) > 0 || reg.size > 0, 'phones'],
    ['Connect Telnyx or your AI agent', 'Add a trunk for outside calls', s.counts.trunks > 0, 'trunks'],
    ['Connect natural voices', 'Point SipDeck at Piper on your Home Assistant box', !!speech.piper_host, 'voice'],
    ['Apply your changes', 'Push everything to Asterisk', !s.dirty && s.asterisk, null],
  ];
  const hp = s.health;
  if (hp && (hp.problems || hp.warnings)) {
    const n = hp.problems || hp.warnings;
    const what = hp.problems ? (n === 1 ? '1 problem' : `${n} problems`) : (n === 1 ? '1 thing needs a look' : `${n} things need a look`);
    c.append(h('a', { class: 'note health-note mb ' + (hp.problems ? 'bad' : 'warn'), href: '#/health' },
      h('b', {}, what + ': '), hp.items.filter((x) => x.level === (hp.problems ? 'bad' : 'warn')).slice(0, 3).map((x) => x.title).join(' · '),
      h('span', { class: 'go' }, icon('chevron'))));
  } else if (!s.asterisk) c.append(h('div', { class: 'note warn mb' }, h('b', {}, 'Asterisk is offline. '), 'SipDeck cannot reach the Asterisk Manager Interface. Check that Asterisk is running and that the AMI secret matches.'));
  if (s.dirty) c.append(h('div', { class: 'note mb' }, h('b', {}, 'Changes waiting. '), 'Press “Apply changes” at the top to make them live.'));
  const done = steps.filter((x) => x[2]).length;
  if (done < steps.length) {
    c.append(h('div', { class: 'card mb' }, h('div', { class: 'row' }, h('h3', {}, 'Get set up'), h('span', { class: 'spacer' }), h('span', { class: 'muted small-text' }, `${done} of ${steps.length} done`),
        h('a', { class: 'btn small primary', href: '#/welcome', id: 'guided-setup' }, 'Guided setup')),
      h('div', { class: 'progress' }, h('i', { class: 'w' + done })),
      h('div', { class: 'checklist' }, steps.map(([t, sub, ok, r]) => h(r ? 'a' : 'div', { class: 'step' + (ok ? ' done' : ''), href: r ? '#/' + r : undefined, onclick: r || ok ? undefined : applyChanges },
        h('span', { class: 'tick' }, ok ? icon('check') : null), h('div', {}, h('div', { class: 't' }, t), h('div', { class: 'muted small-text' }, sub)), h('span', { class: 'go' }, icon('chevron')))))));
  }
  c.append(h('div', { class: 'grid stats5' },
    [['Extensions', s.counts.extensions, 'extensions', 'person', 'blue'], ['Phones online', reg.size, 'phones', 'phone', 'green'], ['Trunks', s.counts.trunks, 'trunks', 'cloud', 'teal'],
      ['New devices found', s.counts.discovered, 'phones', 'radar', 'orange'], ['Audio files', s.counts.media, 'media', 'music', 'red']].map(([l, n, r, ic, col]) =>
      h('a', { class: 'card stat', href: '#/' + r }, tile(ic, col), h('div', { class: 'n' }, String(n)), h('div', { class: 'l' }, l)))));
  c.append(h('div', { class: 'section-head mt' }, h('h2', {}, 'Live calls')));
  liveCalls(c, { exts: L.extensions });
  if (s.today) {
    const t = s.today;
    c.append(h('div', { class: 'section-head mt' }, h('h2', {}, 'Today'), h('a', { class: 'btn small', href: '#/calls' }, 'Call history')));
    c.append(h('div', { class: 'grid' }, [['Calls', t.total, 'phone', 'blue'], ['Missed', t.missed, 'voicemail', t.missed ? 'red' : 'gray'],
      ['Talk time', fmtSecs(t.talk_seconds), 'clock', 'green'], ['Outgoing', t.outbound, 'forward', 'teal']].map(([l, n, ic, col]) =>
      h('a', { class: 'card stat', href: '#/calls' }, tile(ic, col), h('div', { class: 'n' }, String(n)), h('div', { class: 'l' }, l)))));
    c.append(h('h2', {}, 'Recent calls'));
    c.append(table(callCols(true), s.recent_calls || [], 'No calls yet.', { class: 'calls', icon: 'phone' }));
  }

  c.append(h('h2', {}, 'Extensions'));
  c.append(table([
    { label: 'Ext', get: (e) => h('b', {}, e.number) }, { label: 'Name', get: (e) => e.name },
    { label: 'Status', get: (e) => {
      const cs = (s.contacts || []).filter((x) => x.endpoint === e.number);
      return cs.length ? cs.map((x) => h('div', {}, pill(x.status, /avail|reachable/i.test(x.status) ? 'ok' : 'warn'), ' ', h('span', { class: 'muted' }, `${x.user_agent || ''} ${x.ip || ''}`))) : pill('Not registered');
    } }], L.extensions, 'No extensions yet — add one or adopt a discovered phone.'));

  c.append(h('h2', {}, 'Trunks'));
  c.append(table([{ label: 'Name', get: (t) => t.name }, { label: 'Type', get: (t) => KIND[t.kind] },
    { label: 'Registration', get: (t) => { const r = s.registrations?.['trunk-' + t.id]; return t.register ? pill(r || 'Unknown', r === 'Registered' ? 'ok' : 'warn') : h('span', { class: 'muted' }, 'not used'); } }],
  L.trunks, 'No trunks yet — add Telnyx or your AI agent under Trunks.'));

  c.append(h('h2', {}, 'Next wake-up calls'));
  c.append(table([{ label: 'When', get: (w) => fmtTime(w.at) }, { label: 'Extension', get: (w) => extName(w.extension_id) }, { label: 'Status', get: (w) => pill(w.status) }],
    s.upcoming_wakeups || [], 'None scheduled.', { icon: 'alarm', class: 'compact' }));
};

PAGES.extensions = crudPage({
  title: 'Extensions', path: 'extensions', needs: ['moh'], editTitle: 'extension',
  lede: 'Each extension is a SIP account a phone registers with. Secrets are generated for you.',
  defaults: () => ({ codecs: ['g722', 'ulaw'], max_contacts: 1, voicemail: true, outbound: true, pickup_group: 1 }),
  cols: [{ label: 'Ext', get: (e) => h('b', {}, e.number) }, { label: 'Name', get: (e) => e.name },
    { label: 'Voicemail', get: (e) => e.voicemail ? pill('On', 'ok') : pill('Off') }, { label: 'Outbound', get: (e) => e.outbound ? pill('Allowed', 'ok') : pill('Internal only') },
    { label: 'Codecs', get: (e) => h('span', { class: 'muted' }, e.codecs.join(', ')) }],
  fields: (o) => [
    { key: 'number', label: 'Extension number', placeholder: '101', half: true },
    { key: 'name', label: 'Name', placeholder: 'Kitchen', half: true },
    { key: 'secret', label: 'SIP password', type: 'secret', placeholder: 'leave blank to generate', hint: 'Generated automatically (24 characters). Phones adopted in SipDeck get it via provisioning.',
      reveal: async () => (await api('POST', `/extensions/${o.id}/reveal`)).secret },
    { key: 'outbound', label: 'Allow outside calls (outbound routes)', type: 'checkbox' },
    { key: 'caller_id_num', label: 'Outbound caller ID number', placeholder: 'optional, e.g. +15551234567', half: true },
    { key: 'max_contacts', label: 'Devices on this extension', type: 'number', min: 1, max: 10, half: true },
    { key: 'voicemail', label: 'Voicemail', type: 'checkbox' },
    { key: 'vm_pin', label: 'Voicemail PIN', placeholder: 'blank = random', half: true },
    { key: 'email', label: 'E-mail voicemail to', type: 'email', placeholder: 'optional', half: true, hint: 'Needs e-mail set up in Settings.' },
    { key: 'codecs', label: 'Codecs', type: 'multi', options: CODECS },
    { key: 'moh_class', label: 'Hold music', type: 'select', blank: 'System default', options: mohOpts, half: true },
    { key: 'pickup_group', label: 'Pickup group (0 = none)', type: 'number', min: 0, max: 63, half: true },
  ],
  rowActions: (e) => [h('button', { class: 'btn small', onclick: () => phoneAppSheet(e, { route }) }, icon('qr'), 'iPhone app'), ' '],
});

PAGES.ringgroups = crudPage({
  title: 'Ring groups', path: 'ringgroups', needs: ['extensions', 'trunks', 'media', 'moh', 'ringgroups', 'ivrs', 'timerules', 'pagegroups'], editTitle: 'ring group',
  lede: 'Ring several phones at once from one number — e.g. “600 rings the whole house”.',
  defaults: () => ({ ring_seconds: 25, members: [] }),
  cols: [{ label: 'Number', get: (g) => h('b', {}, g.number) }, { label: 'Name', get: (g) => g.name },
    { label: 'Members', get: (g) => g.members.map(extName).join(', ') }],
  fields: [
    { key: 'number', label: 'Number', placeholder: '600', half: true }, { key: 'name', label: 'Name', half: true },
    { key: 'members', label: 'Phones to ring', type: 'multi', options: extOpts },
    { key: 'ring_seconds', label: 'Ring for (seconds)', type: 'number', min: 5, max: 300 },
    destField('If nobody answers', 'failover', { allowNone: true }),
  ],
});

const TRUNK_PRESETS = {
  telnyx: { host: 'sip.telnyx.com', port: 5060, transport: 'udp', register: true, e164: true, codecs: ['ulaw', 'g722'] },
  ai: { port: 5060, transport: 'udp', codecs: ['ulaw'] },
  homeassistant: { port: 5060, transport: 'udp', codecs: ['ulaw'] },
  generic: { port: 5060, transport: 'udp', codecs: ['ulaw', 'alaw'] },
};
PAGES.trunks = async (c) => {
  await lookups('trunks');
  const items = L.trunks;
  const st = await api('GET', '/status').catch(() => ({}));
  const edit = async (item, kind) => {
    const obj = item ? structuredClone(item) : { kind, name: KIND[kind], enabled: true, match: [], headers: [], ...TRUNK_PRESETS[kind] };
    const k = obj.kind;
    const specs = [
      { key: 'name', label: 'Name', half: true }, { key: 'enabled', label: 'Enabled', type: 'checkbox', half: true },
      { key: 'host', label: k === 'homeassistant' ? 'Home Assistant IP address' : 'SIP server', placeholder: k === 'ai' ? 'agent.example.com' : '', half: true,
        hint: k === 'homeassistant' ? 'The Home Assistant VoIP integration answers SIP on port 5060.' : k === 'telnyx' ? 'Use sip.telnyx.com with a Telnyx “Credentials” SIP connection.' : '' },
      { key: 'port', label: 'Port', type: 'number', half: true },
      { key: 'transport', label: 'Transport', type: 'select', options: [['udp', 'UDP'], ['tcp', 'TCP'], ['tls', 'TLS (encrypted signalling + SRTP)']] },
      ...(k === 'homeassistant' ? [] : [
        { key: 'username', label: 'Username', half: true, placeholder: k === 'ai' ? 'optional' : '' },
        { key: 'secret', label: 'Password', type: 'secret', half: true, placeholder: k === 'ai' ? 'optional' : '', hint: 'Write-only: it is never shown again.' },
        { key: 'register', label: 'Register (needed to receive calls on a Telnyx credential connection)', type: 'checkbox' },
        { key: 'caller_id_num', label: 'Default outbound caller ID', placeholder: '+15551234567', half: true },
        { key: 'from_domain', label: 'From domain', placeholder: 'optional', half: true },
        { key: 'e164', label: 'Convert 10/11-digit US numbers to +1 E.164', type: 'checkbox' }]),
      { key: 'match', label: 'Accept inbound calls from', type: 'list', placeholder: 'IPs, CIDRs or host names', hint: 'Calls from these addresses arrive on this trunk. Blank = the server host.' },
      ...(k === 'ai' || k === 'generic' ? [{ key: 'headers', label: 'Extra SIP headers', type: 'custom', render: (v) => {
        const rows = (v || []).map((x) => ({ ...x })); const box = h('div');
        const draw = () => { clear(box); rows.forEach((r, i) => box.append(h('div', { class: 'row ordrow' },
          h('input', { type: 'text', placeholder: 'X-Agent-Id', value: r.name, oninput: (e) => { r.name = e.target.value.trim(); } }),
          h('input', { type: 'text', placeholder: 'value', value: r.value, oninput: (e) => { r.value = e.target.value; } }),
          h('button', { class: 'btn small danger', type: 'button', onclick: () => { rows.splice(i, 1); draw(); } }, '✕'))));
        box.append(h('button', { class: 'btn small', type: 'button', onclick: () => { rows.push({ name: 'X-', value: '' }); draw(); } }, icon('plus'), 'Header')); };
        draw();
        return { el: h('div', { class: 'field' }, h('label', {}, 'Extra SIP headers (sent on every call — e.g. which AI agent or prompt to use)'), box), get: () => rows };
      } }] : []),
      { key: 'codecs', label: 'Codecs', type: 'multi', options: CODECS },
    ];
    const f = form(specs, obj);
    const ok = await modal(item ? `Edit ${KIND[k]} trunk` : `New ${KIND[k]} trunk`, f.el, { onSave: () => {
      const body = { ...obj, ...f.values() }; delete body.id;
      return item ? api('PUT', `/trunks/${item.id}`, body) : api('POST', '/trunks', body);
    } });
    if (ok) { toast('Saved'); route(); }
  };
  header(c, 'Trunks', 'Connections to the outside world: Telnyx for phone numbers, your AI voice agent, and Home Assistant Assist.',
    Object.entries(KIND).map(([k, l]) => h('button', { class: 'btn' + (k === 'telnyx' ? ' primary' : ''), onclick: () => edit(null, k) }, icon('plus'), l)));
  c.append(table([{ label: 'Name', get: (t) => h('b', {}, t.name) }, { label: 'Type', get: (t) => KIND[t.kind] }, { label: 'Server', get: (t) => h('span', { class: 'mono' }, `${t.host}:${t.port}/${t.transport}`) },
    { label: 'Status', get: (t) => {
      if (!t.enabled) return pill('Off');
      if (!t.register) return pill('Ready', 'ok');
      const r = st.registrations?.['trunk-' + t.id];
      return r === 'Registered' ? pill('Registered', 'ok') : pill(r || (st.asterisk ? 'Not registered' : 'Unknown'), 'warn');
    } },
    { label: '', class: 'actions', get: (t) => [h('button', { class: 'btn small', onclick: () => edit(t) }, 'Edit'), ' ',
      h('button', { class: 'btn small danger', onclick: async () => { if (await confirmBox(`Delete trunk “${t.name}”?`)) { await attempt(() => api('DELETE', '/trunks/' + t.id), 'Deleted'); route(); } } }, 'Delete')] }],
  items, 'No trunks yet.'));
  c.append(h('div', { class: 'card mt' }, h('b', {}, 'Tips. '),
    'Telnyx: create a SIP Connection with “Credentials” authentication, then enter its username and password here and tick Register. ',
    'AI agent: point at your agent’s SIP address; use a feature code (e.g. *200) or an inbound route to send calls to it. ',
    'Home Assistant: enable the VoIP integration and add its IP; then add a feature code that dials it.'));
};

PAGES.routes = async (c) => {
  await lookups('extensions', 'trunks', 'ringgroups', 'media', 'moh', 'ivrs', 'timerules', 'pagegroups');
  const tab = sessionStorage.getItem('routesTab') || 'outbound';
  const tabs = h('div', { class: 'tabs mb' }, [['outbound', 'Outbound'], ['inbound', 'Inbound']].map(([k, l]) =>
    h('button', { class: k === tab ? 'active' : '', onclick: () => { sessionStorage.setItem('routesTab', k); route(); } }, l)));
  const inner = h('div'); c.append(inner);
  if (tab === 'outbound') {
    await crudPage({ title: 'Outbound routes', path: 'outbound', needs: [], editTitle: 'outbound route',
      lede: 'Which numbers go to which trunk. Patterns: X = any digit, N = 2-9, Z = 1-9, . = one or more. Trunks are tried in order (failover).',
      defaults: { patterns: ['NXXNXXXXXX', '1NXXNXXXXXX', '+1NXXNXXXXXX'], strip: 0, prepend: '', trunks: [] },
      cols: [{ label: 'Name', get: (r) => h('b', {}, r.name) }, { label: 'Patterns', get: (r) => h('span', { class: 'mono' }, r.patterns.join('  ')) },
        { label: 'Trunks', get: (r) => r.trunks.map((t) => L.trunks.find((x) => x.id === t)?.name || '?').join(' → ') }],
      fields: [{ key: 'name', label: 'Name', placeholder: 'US & Canada' }, { key: 'patterns', label: 'Dial patterns', type: 'list', hint: 'Separate with commas. 911 should be its own route.' },
        { key: 'strip', label: 'Strip leading digits', type: 'number', min: 0, max: 10, half: true }, { key: 'prepend', label: 'Prepend', placeholder: 'e.g. +1', half: true },
        { key: 'trunks', label: 'Trunks (in order)', type: 'order', options: trunkOpts }],
    })(inner);
  } else {
    await crudPage({ title: 'Inbound routes', path: 'inbound', needs: [], editTitle: 'inbound route',
      lede: 'Where calls to your phone numbers go. Use “any” as a catch-all.',
      defaults: { did: '', dest: { type: 'ringgroup' } },
      cols: [{ label: 'Name', get: (r) => h('b', {}, r.name) }, { label: 'Number', get: (r) => h('span', { class: 'mono' }, r.did) }, { label: 'Goes to', get: (r) => destLabel(r.dest) }],
      fields: [{ key: 'name', label: 'Name', half: true }, { key: 'did', label: 'Phone number (DID)', placeholder: '+15551234567 or any', half: true }, destField('Send calls to', 'dest'),
        { key: 'skip_screening', label: 'Skip spam screening', type: 'checkbox', hint: 'For calls you trust, e.g. your AI agent transferring back or Home Assistant. Caller names from contacts are skipped too.' }],
    })(inner);
  }
  const head = inner.querySelector('.page-head');
  if (head) head.after(tabs); else inner.prepend(tabs);
};

function destLabel(d) {
  if (!d) return '—';
  const n = { extension: () => extName(d.target), voicemail: () => 'Voicemail ' + extName(d.target), ringgroup: () => 'Ring group ' + (L.ringgroups.find((g) => g.id === d.target)?.name || ''),
    trunk: () => `${L.trunks.find((t) => t.id === d.target)?.name || 'Trunk'} → ${d.number}`, playback: () => 'Play ' + (L.media.find((m) => m.id === d.target)?.name || ''),
    moh: () => 'Hold music ' + (L.moh.find((m) => m.id === d.target)?.name || ''), wakeup: () => 'Wake-up menu', hangup: () => 'Hang up',
    ivr: () => 'Menu ' + (L.ivrs.find((m) => m.id === d.target)?.name || ''), page: () => 'Page ' + (L.pagegroups.find((g) => g.id === d.target)?.name || ''), timerule: () => 'Schedule ' + (L.timerules.find((r) => r.id === d.target)?.name || '') }[d.type];
  return n ? n() : d.type;
}

PAGES.featurecodes = async (c) => {
  await lookups('extensions', 'trunks', 'ringgroups', 'media', 'moh', 'ivrs', 'timerules', 'pagegroups');
  return crudPage({ title: 'Feature codes', path: 'featurecodes', needs: [], editTitle: 'feature code',
    lede: 'Star codes anyone can dial. Change the built-ins, or add your own — e.g. *200 to talk to your AI agent or *300 for Home Assistant.',
    defaults: { code: '*', enabled: true, dest: { type: 'trunk' } },
    cols: [{ label: 'Code', get: (f) => h('b', { class: 'mono' }, f.code) }, { label: 'Name', get: (f) => f.name },
      { label: 'Does', get: (f) => f.builtin ? h('span', { class: 'muted' }, ({ intercom: `Built-in · then an extension, e.g. ${f.code}101`, followme: 'Built-in · cell phone follow-me on/off', block_last: 'Built-in · block the last outside caller' }[f.action] || 'Built-in')) : destLabel(f.dest) }, { label: '', get: (f) => f.enabled ? pill('On', 'ok') : pill('Off') }],
    fields: (o) => [{ key: 'code', label: 'Code', placeholder: '*200', half: true }, { key: 'name', label: 'Name', half: true }, { key: 'enabled', label: 'Enabled', type: 'checkbox' },
      ...(o.builtin ? [] : [destField('When dialled', 'dest', { wakeup: true })])],
  })(c);
};

PAGES.keyprofiles = crudPage({
  title: 'Key layouts', path: 'keyprofiles', needs: ['extensions', 'pagegroups', 'haactions'], editTitle: 'key layout',
  lede: 'Programmable line keys (BLF, speed dial…). Assign one layout to many phones from the Phones page, then press Re-sync.',
  defaults: { keys: [] },
  cols: [{ label: 'Name', get: (k) => h('b', {}, k.name) }, { label: 'Keys', get: (k) => h('div', { class: 'chips' }, k.keys.slice(0, 10).map((x) => pill(`${x.label || x.value || x.type}`)), k.keys.length > 10 ? pill(`+${k.keys.length - 10}`) : null) }],
  fields: [{ key: 'name', label: 'Name', placeholder: 'Family layout' }, keysField('Keys', 'keys', 'BLF lights up when that extension is busy; press it to call (or to pick up when it rings).')],
});

PAGES.phonesettings = async (c) => { await lookups('extensions'); return phoneSettingsPage(c, { header, route, extName }); };
PAGES.settingprofiles = (c) => { sessionStorage.setItem('psTab', 'profiles'); return PAGES.phonesettings(c); };
PAGES.intercom = async (c) => { await lookups('extensions'); return intercomPage(c, { header, route, L, extOpts, extName }); };
PAGES.homeassistant = (c) => haPage(c, { header, route, extName });
PAGES.contacts = (c) => contactsPage(c, { header, route });
PAGES.screening = (c) => screeningPage(c, { header, route });
PAGES.followme = (c) => followMePage(c, { header, route });
PAGES.doors = (c) => doorsPage(c, { header, route });
PAGES.calls = (c) => callsPage(c, { header });
PAGES.backups = (c) => backupsPage(c, { header, route });
PAGES.security = (c) => securityPage(c, { header, route });
PAGES.welcome = (c) => wizardPage(c, { refreshStatus });
PAGES.updates = (c) => updatesPage(c, { header });
PAGES.music = (c) => musicPage(c, { header });
PAGES.health = (c) => healthPage(c, { header, route });
PAGES.activity = (c) => activityPage(c, { header, route });

PAGES.phones = async (c) => {
  await lookups('extensions', 'keyprofiles', 'settingprofiles', 'pagegroups', 'haactions');
  const [phones, found, prov] = await Promise.all([api('GET', '/phones'), api('GET', '/discovery'), api('GET', '/provisioning')]);
  header(c, 'Phones & discovery', 'Find phones on your network, adopt them, and push key layouts and settings to many at once.');

  // Discovery
  const cidr = h('input', { type: 'text', placeholder: '192.168.1.0/24', value: localStorage.getItem('scanCidr') || '' });
  const scanBtn = h('button', { class: 'btn primary', type: 'submit' }, 'Scan network');
  c.append(h('div', { class: 'card' }, h('h2', { class: 'mb' }, 'Discover phones'),
    h('form', { class: 'row', onsubmit: async (e) => {
      e.preventDefault(); localStorage.setItem('scanCidr', cidr.value); scanBtn.disabled = true; scanBtn.textContent = 'Scanning…';
      try { const r = await api('POST', '/discovery/scan', { cidr: cidr.value }); toast(`Scan finished: ${r.found} SIP device(s) answered`); route(); }
      catch (ex) { toast(ex.message, true); scanBtn.disabled = false; scanBtn.textContent = 'Scan network'; }
    } }, cidr, scanBtn),
    h('p', { class: 'muted' }, 'Phones are also found automatically when they ask the provisioning server for a config, or try to register with an unknown account.')));

  c.append(h('h2', {}, `Found on the network (${found?.length || 0})`));
  c.append(table([
    { label: 'Device', get: (d) => [h('b', {}, `${d.vendor} ${d.model || ''}`), h('div', { class: 'muted' }, d.user_agent || '')] },
    { label: 'IP', get: (d) => h('span', { class: 'mono' }, d.ip) }, { label: 'MAC', get: (d) => h('span', { class: 'mono' }, d.mac || '?') },
    { label: 'Seen', get: (d) => [pill(d.source), ' ', h('span', { class: 'muted' }, fmtTime(d.last_seen))] },
    { label: '', class: 'actions', get: (d) => [h('button', { class: 'btn small primary', onclick: () => adopt(d) }, 'Adopt'), ' ',
      h('button', { class: 'btn small', onclick: async () => { await attempt(() => api('POST', `/discovery/${d.id}/ignore`)); route(); } }, 'Ignore')] }],
  found || [], 'Nothing new. Run a scan, or point phones at the provisioning URL below.'));

  // Adopted phones + bulk editing
  const selected = new Set();
  const bulkBar = h('div', { class: 'toolbar card mt', hidden: true });
  const updateBar = () => { bulkBar.hidden = selected.size === 0; bulkCount.textContent = `${selected.size} selected`; };
  const bulkCount = h('b');
  const bulk = async (body, msg) => { const r = await attempt(() => api('POST', '/phones/bulk', { ids: [...selected], ...body })); toast(msg(r)); route(); };
  bulkBar.append(bulkCount,
    h('button', { class: 'btn', onclick: async () => {
      const f = form([{ key: 'key_profile_id', label: 'Key layout', type: 'select', blank: '(none)', options: () => L.keyprofiles.map((k) => [k.id, k.name]) },
        { key: 'clear', label: 'Remove per-phone key overrides', type: 'checkbox' }]);
      if (await modal('Set key layout', f.el, { saveLabel: 'Apply to selected' })) { const v = f.values(); await bulk({ key_profile_id: v.key_profile_id, clear_overrides: v.clear }, (r) => `Updated ${r.updated} phone(s)`); }
    } }, 'Key layout…'),
    h('button', { class: 'btn', onclick: () => { sessionStorage.setItem('psSel', JSON.stringify([...selected])); sessionStorage.setItem('psTab', 'grid'); location.hash = '#/phonesettings'; } }, 'Settings & pictures…'),
    h('button', { class: 'btn', onclick: async () => {
      const f = form([{ key: 'pos', label: 'Key position', type: 'number', min: 1, max: 64, default: 1 },
        { key: 'type', label: 'Type', type: 'select', options: KEYTYPES }, { key: 'value', label: 'Value', placeholder: 'extension or number' }, { key: 'label', label: 'Label' }]);
      if (await modal('Set one key on all selected phones', f.el, { saveLabel: 'Apply to selected' })) {
        const v = f.values();
        await bulk({ set_keys: { [String(v.pos)]: { type: v.type, value: VALUED.includes(v.type) ? v.value : '', label: v.label } } }, (r) => `Updated ${r.updated} phone(s)`);
      }
    } }, 'Set a key…'),
    h('button', { class: 'btn primary', onclick: () => bulk({ resync: true }, (r) => `Re-sync sent to ${r.resynced} phone(s)` + (r.resync_failed ? `, ${r.resync_failed} not reachable` : '')) }, 'Re-sync now'));

  const editPhone = async (p) => {
    const obj = p ? structuredClone(p) : { vendor: 'yealink', key_overrides: [] };
    const f = form([{ key: 'name', label: 'Name', half: true }, { key: 'mac', label: 'MAC address', half: true },
      { key: 'vendor', label: 'Brand', type: 'select', options: [['yealink', 'Yealink'], ['grandstream', 'Grandstream'], ['poly', 'Poly / Polycom'], ['generic', 'Other (manual setup)']], half: true },
      { key: 'model', label: 'Model', half: true },
      { key: 'extension_id', label: 'Extension', type: 'select', blank: '(none)', options: extOpts },
      { key: 'key_profile_id', label: 'Key layout', type: 'select', blank: '(none)', options: () => L.keyprofiles.map((k) => [k.id, k.name]), half: true },
      { key: 'setting_profile_id', label: 'Settings profile', type: 'select', blank: '(none)', options: () => L.settingprofiles.map((k) => [k.id, k.name]), half: true },
      keysField('Keys just for this phone (override the layout)', 'key_overrides')], obj);
    const ok = await modal(p ? 'Edit phone' : 'Add phone manually', f.el, { wide: true, onSave: () => {
      const body = { ...obj, ...f.values() }; delete body.id;
      return p ? api('PUT', '/phones/' + p.id, body) : api('POST', '/phones', body);
    } });
    if (ok) { toast('Saved — press Re-sync to push it to the phone'); route(); }
  };

  c.append(h('div', { class: 'toolbar mt' }, h('h2', {}, `Your phones (${phones?.length || 0})`), h('span', { class: 'spacer' }),
    h('button', { class: 'btn', onclick: () => editPhone(null) }, icon('plus'), 'Add manually')));
  const all = h('input', { type: 'checkbox', title: 'Select all', onchange: (e) => {
    for (const cb of c.querySelectorAll('input[data-phone]')) { cb.checked = e.target.checked; cb.dispatchEvent(new Event('change')); }
  } });
  c.append(bulkBar);
  c.append(table([
    { label: all, get: (p) => h('input', { type: 'checkbox', 'data-phone': p.id, onchange: (e) => { e.target.checked ? selected.add(p.id) : selected.delete(p.id); updateBar(); } }) },
    { label: 'Phone', get: (p) => [h('b', {}, p.name || `${p.vendor} ${p.model}`), h('div', { class: 'muted mono' }, p.mac)] },
    { label: 'Extension', get: (p) => extName(p.extension_id) },
    { label: 'Layout', get: (p) => [L.keyprofiles.find((k) => k.id === p.key_profile_id)?.name || h('span', { class: 'muted' }, 'Standard'), p.key_overrides?.length ? pill('custom keys', 'warn') : null] },
    { label: 'Settings', get: (p) => L.settingprofiles.find((k) => k.id === p.setting_profile_id)?.name || h('span', { class: 'muted' }, 'Defaults') },
    { label: 'Last provisioned', get: (p) => p.last_provisioned ? fmtTime(p.last_provisioned) : pill('never', 'warn') },
    { label: '', class: 'actions', get: (p) => [
      h('button', { class: 'btn small', onclick: async () => { await attempt(() => api('POST', `/phones/${p.id}/resync`), 'Re-sync sent'); } }, 'Re-sync'), ' ',
      h('button', { class: 'btn small', onclick: async () => { const r = await api('GET', `/phones/${p.id}/config`); modal('Generated config (secrets hidden)', h('pre', { class: 'config' }, r.config), { wide: true }); } }, 'Config'), ' ',
      h('button', { class: 'btn small', onclick: () => editPhone(p) }, 'Edit'), ' ',
      h('button', { class: 'btn small danger', onclick: async () => { if (await confirmBox('Remove this phone? Its extension is kept.')) { await attempt(() => api('DELETE', '/phones/' + p.id), 'Removed'); route(); } } }, 'Remove')] }],
  phones || [], 'No phones adopted yet.'));

  const pu = provURL(prov);
  c.append(h('div', { class: 'card mt' }, h('h2', { class: 'mb' }, 'Provisioning server'),
    h('p', {}, 'Set this as the phones’ provisioning / auto-provision server URL, or hand it out with DHCP option 66:'),
    h('div', { class: 'row' }, pu.code, pu.show, pu.copy,
      h('button', { class: 'btn small', onclick: async () => { if (await confirmBox('Phones using the old password will stop updating until you change their URL.', 'Rotate password')) { await attempt(() => api('POST', '/provisioning/rotate'), 'Password rotated'); route(); } } }, 'Rotate password')),
    h('p', { class: 'muted' }, 'It only answers devices on your local networks, and only gives configs to phones you have adopted.')));

  async function adopt(d) {
    const f = form([
      { key: 'name', label: 'Name', placeholder: 'Kitchen phone' },
      ...(d.mac ? [] : [{ key: 'mac', label: 'MAC address', hint: 'Not detected automatically — check the label on the phone.' }]),
      { key: 'vendor', label: 'Brand', type: 'select', options: [['yealink', 'Yealink'], ['grandstream', 'Grandstream'], ['poly', 'Poly / Polycom'], ['generic', 'Other (manual setup)']] },
      { key: 'extension_id', label: 'Extension', type: 'select', options: () => [['new', '➕ Create a new extension'], ...extOpts(), ['', '(none for now)']] },
      { key: 'key_profile_id', label: 'Key layout', type: 'select', blank: '(none)', options: () => L.keyprofiles.map((k) => [k.id, k.name]) },
      { key: 'setting_profile_id', label: 'Settings profile', type: 'select', blank: '(none)', options: () => L.settingprofiles.map((k) => [k.id, k.name]) },
    ], { vendor: d.vendor, extension_id: 'new' });
    const ok = await modal(`Adopt ${d.vendor} ${d.model || ''} (${d.ip})`, f.el, { saveLabel: 'Adopt', onSave: () => api('POST', `/discovery/${d.id}/adopt`, { mac: '', ...f.values() }) });
    if (ok) { toast('Adopted. Press “Apply changes”, then reboot or re-sync the phone.'); route(); }
  }
};

PAGES.media = async (c) => {
  await lookups('media', 'moh');
  header(c, 'Media & hold music', 'Upload, record or write audio for hold music, menus, greetings and wake-up characters. Everything is converted to phone quality automatically.',
    h('button', { class: 'btn primary', onclick: async () => { const k = sessionStorage.getItem('mediaCat'); if (await ttsSheet({ category: !k || k === 'moh' ? 'prompt' : k })) route(); } }, icon('sparkle'), 'New from text'));
  const cat = h('select', {}, [['moh', 'Hold music'], ['wakeup', 'Wake-up recording'], ['prompt', 'Menu prompt'], ['greeting', 'Greeting'], ['ringtone', 'Ringtone']].map(([a, b]) => h('option', { value: a }, b)));
  cat.value = sessionStorage.getItem('mediaCat') || 'moh';
  cat.onchange = () => sessionStorage.setItem('mediaCat', cat.value);
  const input = h('input', { type: 'file', accept: 'audio/*,.mp3,.wav,.ogg,.opus,.flac,.m4a,.aac,.webm', multiple: true, hidden: true });
  const drop = h('div', { class: 'drop', tabindex: 0, role: 'button' }, icon('upload'), h('div', {}, 'Drop audio files here, or click to choose'), h('div', { class: 'small-text' }, 'MP3, WAV, OGG, FLAC, M4A — up to 50 MB each'));
  const upload = async (files) => {
    for (const file of files) {
      const fd = new FormData(); fd.append('file', file, file.name);
      drop.textContent = `Uploading ${file.name}…`;
      try { await api('POST', '/media?category=' + encodeURIComponent(cat.value), fd); toast(`Added ${file.name}`); } catch (e) { toast(`${file.name}: ${e.message}`, true); }
    }
    route();
  };
  drop.onclick = () => input.click();
  drop.onkeydown = (e) => { if (e.key === 'Enter' || e.key === ' ') input.click(); };
  input.onchange = () => upload([...input.files]);
  drop.ondragover = (e) => { e.preventDefault(); drop.classList.add('over'); };
  drop.ondragleave = () => drop.classList.remove('over');
  drop.ondrop = (e) => { e.preventDefault(); drop.classList.remove('over'); upload([...e.dataTransfer.files]); };

  // In-browser recording (great for character voices).
  let rec = null; let chunks = [];
  const recBtn = h('button', { class: 'btn', onclick: async () => {
    if (rec) { rec.stop(); return; }
    try {
      const stream = await navigator.mediaDevices.getUserMedia({ audio: true });
      rec = new MediaRecorder(stream); chunks = [];
      rec.ondataavailable = (e) => chunks.push(e.data);
      rec.onstop = async () => {
        stream.getTracks().forEach((t) => t.stop());
        const blob = new Blob(chunks, { type: rec.mimeType }); rec = null; recBtn.replaceChildren(icon('mic'), 'Record');
        const name = prompt('Name for this recording', 'recording');
        if (name) upload([new File([blob], name.replace(/[^\w .-]/g, '') + (blob.type.includes('ogg') ? '.ogg' : '.webm'), { type: blob.type })]);
      };
      rec.start(); recBtn.replaceChildren(icon('stop', 'fill'), 'Stop recording');
    } catch (e) { toast('Microphone not available: ' + e.message, true); }
  } }, icon('mic'), 'Record');
  c.append(h('div', { class: 'card' }, h('div', { class: 'row mb' }, h('label', { class: 'muted' }, 'Upload as'), cat, h('span', { class: 'spacer' }), recBtn), drop, input));

  const catName = { moh: 'Hold music', wakeup: 'Wake-up', prompt: 'Prompt', greeting: 'Greeting', ringtone: 'Ringtone' };
  c.append(h('h2', {}, 'Files'));
  c.append(table([
    { label: '', get: (m) => playButton(() => `/api/media/${m.id}/audio`) },
    { label: 'Name', get: (m) => h('div', {}, h('b', {}, m.name), m.text ? h('div', { class: 'muted small-text clamp' }, '✦ ', m.text) : null) },
    { label: 'Use', get: (m) => pill(catName[m.category]) },
    { label: 'Length', get: (m) => fmtSecs(m.seconds) },
    { label: '', class: 'actions', get: (m) => [m.text ? h('button', { class: 'btn small', onclick: async () => {
      if (await ttsSheet({ title: 'Edit prompt', text: m.text, voice: m.voice, style: m.style, name: m.name, category: m.category, replace: m.id, replaceName: m.name })) route();
    } }, icon('sparkle'), 'Rewrite') : null, h('button', { class: 'btn small', onclick: async () => {
      const f = form([{ key: 'name', label: 'Name' }, { key: 'category', label: 'Use for', type: 'select', options: Object.entries(catName) }], m);
      if (await modal('Edit file', f.el, { onSave: () => api('PUT', '/media/' + m.id, f.values()) })) route();
    } }, 'Rename'), h('button', { class: 'btn small danger', onclick: async () => {
      if (await confirmBox(`Delete “${m.name}”?`)) { await attempt(() => api('DELETE', '/media/' + m.id), 'Deleted'); route(); }
    } }, 'Delete')] }],
  L.media, 'No audio yet.'));

  const inner = h('div', { class: 'mt' }); c.append(inner);
  await crudPage({ title: 'Hold-music playlists', path: 'moh', needs: [], editTitle: 'playlist',
    lede: 'A playlist plays its tracks to callers on hold. Shuffle plays them in random order.',
    defaults: { shuffle: true, media: [], source: '' },
    cols: [{ label: 'Name', get: (m) => h('b', {}, m.name) },
      { label: 'Plays', get: (m) => m.source === 'ma' ? h('span', {}, icon('music'), ' ', m.playlist_name || 'Music Assistant', h('span', { class: 'muted small-text' }, ' · Music Assistant')) : `${m.media.length} file${m.media.length === 1 ? '' : 's'}` },
      { label: 'Order', get: (m) => m.shuffle ? pill('Shuffle', 'ok') : pill('In order') }],
    fields: (obj) => [{ key: 'name', label: 'Name', placeholder: 'Jazz' }, mohSourceField(obj), ...mohPlaylistFields(obj), { key: 'shuffle', label: 'Shuffle', type: 'checkbox' },
      { key: 'media', label: 'Files', type: 'order', options: mediaOpts('moh'), hint: 'Upload files as “Hold music” above to see them here. With a Music Assistant playlist, these play only if it can’t be reached.' }],
  })(inner);
};

PAGES.voicemail = async (c) => {
  await lookups('extensions');
  const boxes = L.extensions.filter((e) => e.voicemail);
  header(c, 'Voicemail', 'Listen to and clean up messages. Callers reach voicemail when an extension is busy or doesn’t answer; dial *97 from a phone to check yours.');
  if (!boxes.length) { c.append(h('div', { class: 'card empty' }, 'No extension has voicemail turned on.')); return; }
  const sel = h('select', {}, boxes.map((e) => h('option', { value: e.number }, `${e.number} · ${e.name}`)));
  sel.value = sessionStorage.getItem('vmBox') || boxes[0].number;
  if (!boxes.some((b) => b.number === sel.value)) sel.value = boxes[0].number;
  sel.onchange = () => { sessionStorage.setItem('vmBox', sel.value); route(); };
  c.append(h('div', { class: 'row mb' }, h('label', {}, 'Mailbox '), sel));
  const msgs = await api('GET', '/voicemail/' + sel.value);
  c.append(table([
    { label: '', get: (m) => playButton(() => `/api/voicemail/${sel.value}/${m.folder}/${m.id}`) },
    { label: 'From', get: (m) => h('div', {}, h('b', {}, m.callerid || 'Unknown'), m.transcript ? h('div', { class: 'transcript' }, m.transcript) : null) }, { label: 'When', get: (m) => fmtTime(m.time) },
    { label: 'Length', get: (m) => fmtSecs(m.duration) }, { label: 'Folder', get: (m) => pill(m.folder === 'INBOX' ? 'New' : m.folder, m.folder === 'INBOX' ? 'ok' : '') },
    { label: '', class: 'actions', get: (m) => h('button', { class: 'btn small danger', onclick: async () => {
      if (await confirmBox('Delete this message?')) { await attempt(() => api('DELETE', `/voicemail/${sel.value}/${m.folder}/${m.id}`), 'Deleted'); route(); }
    } }, 'Delete') }], msgs || [], 'No messages in this mailbox.', { icon: 'voicemail' }));
};

PAGES.wakeup = async (c) => {
  await lookups('extensions', 'media', 'characters', 'menus');
  const tab = sessionStorage.getItem('wakeTab') || 'calls';
  header(c, 'Wake-up calls', 'Guests dial the wake-up code (default *62), pick a character, and key in a time. SipDeck calls back at that time with the character’s recording.');
  c.append(h('div', { class: 'tabs' }, [['calls', 'Scheduled calls'], ['characters', 'Characters'], ['menus', 'Menus'], ['settings', 'Settings & prompts']].map(([k, l]) =>
    h('button', { class: k === tab ? 'active' : '', onclick: () => { sessionStorage.setItem('wakeTab', k); route(); } }, l))));
  const inner = h('div'); c.append(inner);
  const charOpts = () => L.characters.map((x) => [x.id, x.name]);

  if (tab === 'calls') {
    const calls = (await api('GET', '/wakeupcalls')) || [];
    const add = async () => {
      const f = form([{ key: 'extension_id', label: 'Call extension', type: 'select', options: extOpts },
        { key: 'time', label: 'Time', type: 'time', half: true }, { key: 'repeat', label: 'Repeat', type: 'select', options: [['once', 'Once'], ['daily', 'Every day'], ['weekdays', 'Weekdays']], half: true },
        { key: 'character_id', label: 'Character', type: 'select', blank: 'Default (time announcement)', options: charOpts }]);
      if (await modal('Schedule a wake-up call', f.el, { onSave: () => api('POST', '/wakeupcalls', f.values()) })) { toast('Scheduled'); route(); }
    };
    inner.append(h('div', { class: 'toolbar' }, h('span', { class: 'spacer' }), h('button', { class: 'btn primary', onclick: add }, icon('plus'), 'Schedule')));
    const kind = { scheduled: 'ok', calling: 'warn', missed: 'bad', done: '', cancelled: '' };
    inner.append(table([
      { label: 'When', get: (w) => [h('b', {}, fmtTime(w.at)), w.repeat !== 'once' ? [' ', pill(w.repeat)] : null] },
      { label: 'Extension', get: (w) => extName(w.extension_id) },
      { label: 'Character', get: (w) => L.characters.find((x) => x.id === w.character_id)?.name || 'Default' },
      { label: 'Status', get: (w) => [pill(w.status, kind[w.status]), h('div', { class: 'muted' }, w.last_result || '')] },
      { label: 'Set from', get: (w) => w.source },
      { label: '', class: 'actions', get: (w) => [
        h('button', { class: 'btn small', onclick: async () => { await attempt(() => api('POST', `/wakeupcalls/${w.id}/now`), 'Calling within 10 seconds'); route(); } }, 'Call now'), ' ',
        h('button', { class: 'btn small danger', onclick: async () => { await attempt(() => api('DELETE', '/wakeupcalls/' + w.id), 'Removed'); route(); } }, 'Remove')] }],
    calls, 'No wake-up calls yet.'));
  } else if (tab === 'characters') {
    await crudPage({ title: 'Characters', path: 'characters', needs: [], editTitle: 'character',
      lede: 'Each character has its own voice and lines. Press ✦ Write next to any line to type it and hear it instantly — or pick an uploaded recording. Blank lines fall back to the general prompts.',
      defaults: {},
      cols: [{ label: 'Name', get: (x) => h('b', {}, x.name) }, { label: 'Voice', get: (x) => x.voice ? pill(voiceLabel(x.voice), 'accent') : h('span', { class: 'muted' }, 'default') },
        { label: 'Wake-up message', get: (x) => { const m = L.media.find((y) => y.id === x.wake); return m ? h('div', { class: 'row' }, playButton(() => `/api/media/${m.id}/audio`), m.name) : h('span', { class: 'muted' }, 'time announcement'); } }],
      fields: (o) => {
        // The character's voice + style become the defaults whenever you press "Write".
        const cur = {};
        const ctx = () => ({ voice: cur.voice?.() || '', style: cur.style?.() || '', name: cur.name?.() || o.name || '' });
        return [{ key: 'name', label: 'Name', type: 'custom', half: true, render: (v) => { const f = field({ key: 'name', label: 'Name', placeholder: 'Pirate Pete' }, v); cur.name = f.get; return f; } },
          { key: 'voice', label: 'Voice', type: 'custom', half: true, render: (v) => { const p = voicePicker(v); cur.voice = p.get; return { el: h('div', { class: 'field' }, h('label', {}, 'Voice'), p.el), get: p.get }; } },
          { key: 'style', label: 'Style', type: 'custom', render: (v) => { const f = field({ key: 'style', label: 'Personality / style', placeholder: 'e.g. a jolly old pirate with a gravelly voice', hint: 'Used by OpenAI voices when you write this character’s lines.' }, v); cur.style = f.get; return f; } },
          mediaSelect('Intro (played when chosen)', 'intro', 'wakeup', 'e.g. “Ahoy! Cap’n Pete at yer service.”', ctx),
          mediaSelect('Ask for the time', 'ask_time', 'wakeup', 'e.g. “Arr, what hour shall I wake ye? Enter it as four digits.”', ctx),
          mediaSelect('Confirmation', 'confirm', 'wakeup', 'Played before the scheduled time is read back.', ctx),
          mediaSelect('Wake-up message', 'wake', 'wakeup', 'Played when the call is answered.', ctx), mediaSelect('Snooze reply', 'snooze', 'wakeup', '', ctx), mediaSelect('Goodbye', 'goodbye', 'wakeup', '', ctx)];
      },
    })(inner);
  } else if (tab === 'menus') {
    await crudPage({ title: 'Menus', path: 'menus', needs: [], editTitle: 'menu',
      lede: 'Menus let callers choose a character, hear their scheduled calls, or cancel them. Pick the starting menu under Settings & prompts.',
      defaults: { options: [{ digit: '1', action: 'character', target: '' }] },
      cols: [{ label: 'Name', get: (m) => h('b', {}, m.name) }, { label: 'Options', get: (m) => m.options.map((o) => `${o.digit}: ${o.action === 'character' ? (L.characters.find((x) => x.id === o.target)?.name || '?') : o.action === 'menu' ? '→ ' + (L.menus.find((x) => x.id === o.target)?.name || '?') : o.action.replace('_', ' ')}`).join(' · ') }],
      fields: [{ key: 'name', label: 'Name', placeholder: 'Main menu' },
        mediaSelect('Greeting (lists the options)', 'greeting', 'prompt', 'e.g. “Press 1 for Pirate Pete, 2 for Grandma, 8 to hear your calls, 9 to cancel them.”'),
        { key: 'options', label: 'Options', type: 'custom', render: (v) => {
          const rows = (v || []).map((o) => ({ ...o })); const box = h('div');
          const actions = [['character', 'Choose character'], ['menu', 'Go to menu'], ['review', 'Hear my calls'], ['cancel_all', 'Cancel my calls'], ['hangup', 'Hang up']];
          const draw = () => {
            clear(box);
            rows.forEach((o, i) => {
              const d = h('select', { onchange: () => { o.digit = d.value; } }, '1234567890*#'.split('').map((x) => h('option', { value: x }, x))); d.value = o.digit;
              const tgt = h('select', { onchange: () => { o.target = tgt.value; } });
              const act = h('select', { onchange: () => { o.action = act.value; o.target = ''; fill(); } }, actions.map(([a, b]) => h('option', { value: a }, b))); act.value = o.action;
              const fill = () => {
                clear(tgt);
                const opts = o.action === 'character' ? charOpts() : o.action === 'menu' ? L.menus.map((m) => [m.id, m.name]) : null;
                tgt.hidden = !opts;
                (opts || []).forEach(([a, b]) => tgt.append(h('option', { value: a }, b)));
                if (opts) { if (!opts.some((x) => x[0] === o.target)) o.target = opts[0]?.[0] || ''; tgt.value = o.target; } else o.target = '';
              };
              fill();
              box.append(h('div', { class: 'row ordrow' }, 'Press', d, act, tgt, h('button', { class: 'btn small danger', type: 'button', onclick: () => { rows.splice(i, 1); draw(); } }, '✕')));
            });
            box.append(h('button', { class: 'btn small', type: 'button', onclick: () => { rows.push({ digit: String(rows.length + 1 > 9 ? 0 : rows.length + 1), action: 'character', target: '' }); draw(); } }, icon('plus'), 'Option'));
          };
          draw();
          return { el: h('div', { class: 'field' }, h('label', {}, 'Options'), box), get: () => rows };
        } }],
    })(inner);
  } else {
    const w = await api('GET', '/wakeup/settings');
    const pr = w.prompts;
    const f = form([
      { key: 'enabled', label: 'Wake-up service enabled', type: 'checkbox' },
      { key: 'root_menu', label: 'Starting menu', type: 'select', blank: 'None — go straight to entering a time', options: () => L.menus.map((m) => [m.id, m.name]) },
      { key: 'snooze_minutes', label: 'Snooze (minutes)', type: 'number', min: 1, max: 60, half: true }, { key: 'ring_seconds', label: 'Ring for (seconds)', type: 'number', min: 10, max: 120, half: true },
      { key: 'max_attempts', label: 'Attempts if unanswered', type: 'number', min: 1, max: 10, half: true }, { key: 'retry_minutes', label: 'Minutes between attempts', type: 'number', min: 1, max: 60, half: true },
      { key: 'caller_id_name', label: 'Caller ID name shown on the phone' },
    ], w);
    const pf = form([
      mediaSelect('Enter the time (HHMM)', 'enter_time', 'prompt', 'Used when the character has no own prompt.'),
      mediaSelect('AM or PM? (1 = AM, 2 = PM)', 'am_pm', 'prompt', 'If blank, times are 24-hour.'),
      mediaSelect('Repeat? (1 once, 2 daily, 3 weekdays)', 'repeat', 'prompt', 'If blank, calls are one-off.'),
      mediaSelect('Confirmed', 'confirmed', 'prompt'), mediaSelect('Wake menu (1 = I’m up, 2 = snooze)', 'wake_menu', 'prompt'),
      mediaSelect('Invalid entry', 'invalid', 'prompt'), mediaSelect('All calls cancelled', 'cancelled', 'prompt'),
      mediaSelect('No calls scheduled', 'none_set', 'prompt'), mediaSelect('Goodbye', 'goodbye', 'prompt'),
    ], pr);
    inner.append(h('div', { class: 'card' }, f.el), h('h2', {}, 'General prompts'), h('div', { class: 'card' }, pf.el),
      h('div', { class: 'row mt' }, h('button', { class: 'btn primary', onclick: () => attempt(() => api('PUT', '/wakeup/settings', { ...f.values(), prompts: pf.values() }), 'Saved') }, 'Save')));
  }
};

PAGES.voice = (c) => voicePage(c, { header });

PAGES.flow = async (c) => { await lookups('media'); return flowPage(c, { header, route, mediaSelect }); };

PAGES.settings = async (c) => {
  const s = await api('GET', '/settings');
  await lookups('moh');
  header(c, 'Settings', 'How phones reach SipDeck, how voicemail behaves, and where events go.');
  const f = form([
    { section: 'Network', hint: 'Phones register to this address. Change these only if your network changes.' },
    { key: 'pbx_host', label: 'PBX address phones register to', placeholder: '192.168.1.10', half: true, hint: 'This server’s LAN IP or DNS name.' },
    { key: 'sip_port', label: 'SIP port', type: 'number', half: true },
    { key: 'enable_tcp', label: 'Also listen on TCP', type: 'checkbox' },
    { key: 'external_address', label: 'Public address (for calls through NAT)', placeholder: 'optional', half: true },
    { key: 'local_nets', label: 'Local networks', type: 'list', half: true },
    { section: 'Calls & voicemail' },
    { key: 'ring_seconds', label: 'Ring time before voicemail (s)', type: 'number', half: true },
    { key: 'default_moh', label: 'Default hold music', type: 'select', blank: 'Asterisk default', options: mohOpts, half: true },
    { key: 'language', label: 'Prompt language', placeholder: 'en', half: true },
    { key: 'vm_max_messages', label: 'Max messages per mailbox', type: 'number', half: true },
    { key: 'vm_max_seconds', label: 'Max message length (s)', type: 'number', half: true },
    { section: 'Home Assistant' },
    { key: 'ha_webhook_url', label: 'Webhook URL', placeholder: 'http://homeassistant.local:8123/api/webhook/sipdeck', hint: 'Optional. Wake-up scheduled / answered / missed and new-voicemail events (with transcript) are POSTed here so automations can turn on lights, announce messages, etc.' },
  ], s);
  c.append(h('div', { class: 'card' }, f.el, h('div', { class: 'row mt' }, h('button', { class: 'btn primary', onclick: () => attempt(() => api('PUT', '/settings', { ...s, ...f.values() }), 'Saved — press Apply changes') }, 'Save'))));
  await mailCard(c);

  c.append(h('a', { class: 'card linkcard mt', href: '#/accounts' }, tile('shield', 'blue'),
    h('div', { class: 'gt' }, h('div', { class: 't' }, 'Accounts & sign-in'), h('div', { class: 'muted small-text' }, 'Your password, the people who can sign in, and signed-in devices.')),
    h('span', { class: 'go' }, icon('chevron'))));
};

PAGES.accounts = (c) => accountsPage(c, { header, route });

// "More" on phones: every section as an iOS-style grouped list.
PAGES.more = (c) => {
  header(c, 'More');
  let group = null;
  for (const [sect, label, r, ic, color] of NAV) {
    if (label === null) { c.append(h('div', { class: 'group-label' }, sect)); group = h('div', { class: 'group' }); c.append(group); continue; }
    if (!group) { group = h('div', { class: 'group' }); c.append(group); }
    group.append(h('a', { class: 'group-row link', href: '#/' + r }, tile(ic, color), h('div', { class: 'gt' }, h('div', { class: 't' }, label)), h('span', { class: 'go' }, icon('chevron'))));
  }
  c.append(h('div', { class: 'group mt' }, h('button', { class: 'group-row link danger', type: 'button', onclick: logout }, tile('logout', 'red'), h('div', { class: 'gt' }, h('div', { class: 't' }, 'Sign out')))));
  if (!isStandalone()) c.append(installCard());
};

boot().catch((e) => { app.replaceChildren(h('div', { class: 'boot' }, 'Could not load SipDeck: ' + e.message)); });
