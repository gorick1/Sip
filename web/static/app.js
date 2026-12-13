import { h, clear, api, setCSRF, toast, attempt, modal, confirmBox, fmtTime, fmtSecs, pill, field, form, table, icon, tile, busy, onReauth, setPageIcon, provURL, drawer, rowMenu, prettyNumber } from './ui.js';
import { accountsPage, reauthSheet, inviteScreen, installHint, installCard, isStandalone, initial } from './accounts.js';
import { ttsSheet, voicePage, voicePicker, playButton, voiceLabel } from './voice.js';
import { flowPage } from './flow.js';
import { phoneSettingsPage } from './phonesettings.js';
import { setupCard, putBackSheet, routerHelp, portsNote } from './phonesetup.js';
import { intercomPage, haPage } from './intercom.js';
import { contactsPage, screeningPage, followMePage, phoneAppSheet } from './people.js';
import { doorsPage } from './doors.js';
import { keyMap, modelKey } from './keymap.js';
import { callsPage, liveCalls, callCols } from './calls.js';
import { roomKey, roomState, headline, lineSentence, attention, everySecond, connected } from './house.js';
import { voicemailPage } from './voicemail.js';
import { messagesPage } from './messages.js';
import { personPage } from './person.js';
import { backupsPage } from './backups.js';
import { mailCard } from './mail.js';
import { securityPage } from './security.js';
import { wizardPage } from './wizard.js';
import { movePage, moveCard } from './move.js';
import { telnyxLoad, telnyxTrunkExtras, takeSignInResult, signInFailure, addTelnyxLine, runMove } from './telnyxline.js';
import { updatesPage } from './updates.js';
import { musicPage, mohSourceField, mohPlaylistFields } from './music.js';
import { healthPage } from './health.js';
import { activityPage } from './activity.js';
import { assistantsSection, thunderPhoneCard } from './assistants.js';
import { tunnelCard, textingCard } from './connections.js';
import { wakeMenusMap, wakeMenuFields, writeAllPrompts, MENU_ACTIONS } from './wakemap.js';

const app = document.getElementById('app');
let session = null;
let status = null;

// ---------------- lookups shared by forms ----------------
const L = { extensions: [], trunks: [], media: [], moh: [], ringgroups: [], mailboxes: [], keyprofiles: [], settingprofiles: [], characters: [], menus: [], ivrs: [], timerules: [], pagegroups: [], haactions: [], featurecodes: [], assistants: [] };
async function lookups(...names) {
  await Promise.all(names.map(async (n) => { L[n] = (await api('GET', '/' + n)) || []; }));
}
const extOpts = () => L.extensions.map((e) => [e.id, `${e.number} · ${e.name}`]);
const trunkOpts = () => L.trunks.filter((t) => !t.assistant_id).map((t) => [t.id, `${t.name} (${KIND[t.kind] || t.kind})`]);
const mediaOpts = (cat) => () => L.media.filter((m) => !cat || m.category === cat || cat === '*').map((m) => [m.id, m.name]);
const mohOpts = () => L.moh.map((m) => [m.id, m.name]);
const extName = (id) => { const e = L.extensions.find((x) => x.id === id); return e ? `${e.number} · ${e.name}` : '—'; };
const KIND = { telnyx: 'Telnyx', ai: 'AI agent', homeassistant: 'Home Assistant', generic: 'Other provider' };
const CODECS = [['g722', 'G.722 (HD)'], ['ulaw', 'G.711 µ-law'], ['alaw', 'G.711 A-law'], ['opus', 'Opus'], ['g729', 'G.729'], ['gsm', 'GSM']];

// ---------------- shell ----------------
// Everyday things are always visible; the rest sits in groups that open when
// you need them. The last value holds other words people search for.
const NAV = [
  ['', 'Overview', 'dashboard', 'home', 'home'],
  ['', 'People & rooms', 'extensions', 'person', 'extensions users numbers iphone app'],
  ['', 'Desk phones', 'phones', 'phone', 'discovery provisioning scan add phone'],
  ['', 'Phone settings', 'phonesettings', 'sliders', 'ringtone volume picture wallpaper screen profiles'],
  ['', 'Where calls go', 'flow', 'tree', 'call flow inbound outbound routes menu ivr schedule hours outgoing incoming'],
  ['', 'Connections', 'trunks', 'cloud', 'phone lines trunks telnyx sip provider ai agent number thunderphone cloudflare tunnel internet'],
  ['', 'Voicemail', 'voicemail', 'voicemail', 'messages'],
  ['', 'Messages', 'messages', 'chat', 'texts sms messages'],
  ['', 'Call history', 'calls', 'list', 'log missed recent'],
  ['', 'Contacts', 'contacts', 'book', 'phone book'],
  ['Calling extras', null],
  ['', 'Ring groups', 'ringgroups', 'users', 'ring several phones'],
  ['', 'Intercom & paging', 'intercom', 'megaphone', 'announce speaker'],
  ['', 'Phone buttons', 'keyprofiles', 'keys', 'key layouts blf speed dial line keys'],
  ['', 'Ring my cell too', 'followme', 'forward', 'follow-me follow me mobile'],
  ['', 'Spam screening', 'screening', 'ban', 'block robocalls'],
  ['', 'Doorbells', 'doors', 'doorbell', 'camera'],
  ['', 'Wake-up calls', 'wakeup', 'alarm', 'alarm'],
  ['', 'Star codes', 'featurecodes', 'hash', 'feature codes *'],
  ['Sounds', null],
  ['', 'Recordings & hold music', 'media', 'music', 'media audio greeting moh'],
  ['', 'Voice studio', 'voice', 'wave', 'text to speech tts piper'],
  ['', 'Music', 'music', 'speaker', 'music assistant'],
  ['System', null],
  ['', 'Settings', 'settings', 'gear', 'network address email'],
  ['', 'Health', 'health', 'pulse', 'problems status'],
  ['', 'Accounts', 'accounts', 'person', 'password sign in two-step'],
  ['', 'Security', 'security', 'shield', 'certificate https blocked'],
  ['', 'Backups & history', 'backups', 'refresh', 'restore undo'],
  ['', 'Updates', 'updates', 'refresh', 'version'],
  ['', 'Home Assistant', 'homeassistant', 'bolt', 'webhook automation'],
  ['', 'Activity log', 'activity', 'list', 'audit'],
];

// Bottom tab bar on phones (the sidebar is hidden there).
const TABS = [['dashboard', 'Overview', 'home'], ['flow', 'Calls', 'tree'], ['phones', 'Phones', 'phone'], ['voicemail', 'Voicemail', 'voicemail'], ['more', 'More', 'more']];

const navGroups = () => {
  const out = [['', []]];
  for (const n of NAV) { if (n[1] === null) out.push([n[0], []]); else out[out.length - 1][1].push(n); }
  return out;
};

let applyBtn, astDot, side;

function shell() {
  side = h('nav', { class: 'side', 'aria-label': 'Main' },
    h('div', { class: 'brand' }, h('span', { class: 'brand-mark' }, icon('phone')), 'SipDeck'),
    h('button', { class: 'search-btn', type: 'button', onclick: palette }, icon('search'), 'Search', h('kbd', {}, navigator.platform.includes('Mac') ? '⌘K' : 'Ctrl K')),
    h('div', { class: 'nav' }, navGroups().map(([sect, items]) => {
      const links = items.map(([, label, route, ic]) => h('a', { href: '#/' + route, 'data-route': route }, icon(ic), label));
      if (!sect) return links;
      const d = h('details', { class: 'navgroup', open: localStorage.getItem('nav:' + sect) === '1' }, h('summary', {}, sect, icon('chevron')), links);
      d.querySelector('summary').addEventListener('click', () => localStorage.setItem('nav:' + sect, d.open ? '0' : '1'));
      return d;
    })));
  applyBtn = h('button', { class: 'btn primary pulse', hidden: true, title: 'Your changes are saved. This makes them live on the phones.', onclick: applyChanges }, 'Apply changes');
  astDot = h('span', { class: 'dot', title: 'Phone system' });
  const content = h('div', { class: 'content', id: 'content' });
  tabbar = h('nav', { class: 'tabbar', 'aria-label': 'Sections' }, TABS.map(([r, label, ic]) =>
    h('a', { href: '#/' + r, 'data-route': r }, icon(ic), h('span', {}, label))));
  app.replaceChildren(h('div', { class: 'shell' }, side,
    h('div', { class: 'main' },
      h('div', { class: 'loadbar', id: 'loadbar', role: 'progressbar', 'aria-label': 'Loading' }),
      h('div', { class: 'top' },
        h('span', { class: 'brand-mini' }, h('span', { class: 'brand-mark' }, icon('phone'))),
        h('span', { class: 'status-chip' }, astDot, h('span', { id: 'astlabel' }, 'Checking…')),
        h('span', { class: 'spacer' }),
        applyBtn,
        h('a', { class: 'user-chip', href: '#/accounts', title: 'Your account' }, h('span', { class: 'avatar' }, initial(session.username)), h('span', { class: 'name' }, session.username)),
        h('button', { class: 'btn icon plain logout-btn', title: 'Log out', 'aria-label': 'Log out', onclick: logout }, icon('logout'))),
      content)), tabbar);
}
let tabbar;

// Spotlight-style quick search over pages and common actions (⌘K).
function palette() {
  if (document.querySelector('.palette')) return;
  const items = [
    ...NAV.filter((n) => n[1]).map(([, label, route, ic, words]) => ({ label, words, sub: 'Page', ic, go: () => { location.hash = '#/' + route; } })),
    ...L.extensions.map((e) => ({ label: e.name, words: e.number, sub: e.number, ic: 'person', go: () => { location.hash = '#/person/' + e.id; } })),
    ...L.assistants.map((a) => ({ label: a.name, words: a.number + ' ai assistant receptionist', sub: 'AI assistant ' + a.number, ic: 'sparkle', go: () => { location.hash = '#/extensions'; } })),
    { label: 'Add an AI assistant', words: 'ai assistant thunderphone receptionist', sub: 'Action', ic: 'sparkle', go: () => { location.hash = '#/extensions'; } },
    { label: 'Write a prompt with text-to-speech', sub: 'Action', ic: 'sparkle', go: () => ttsSheet({}) },
    { label: 'Schedule a wake-up call', sub: 'Action', ic: 'alarm', go: () => { sessionStorage.setItem('wakeTab', 'calls'); location.hash = '#/wakeup'; } },
    { label: 'Look for phones on the network', sub: 'Action', ic: 'radar', go: () => { location.hash = '#/phones'; } },
    { label: 'Apply changes', sub: 'Action', ic: 'check', go: applyChanges },
  ];
  const q = h('input', { type: 'search', placeholder: 'Search SipDeck', 'aria-label': 'Search' });
  const list = h('div', { class: 'results', role: 'listbox' });
  let sel = 0; let shown = items;
  const draw = () => {
    const t = q.value.trim().toLowerCase();
    shown = items.filter((i) => !t || t.split(/\s+/).every((w) => `${i.label} ${i.words || ''}`.toLowerCase().includes(w)));
    sel = Math.min(sel, Math.max(0, shown.length - 1));
    list.replaceChildren(...shown.map((i, n) => h('div', { class: 'item' + (n === sel ? ' sel' : ''), role: 'option', onclick: () => run(i) }, icon(i.ic), i.label, h('span', { class: 'sub' }, i.sub))));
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
    document.getElementById('astlabel').textContent = status.asterisk ? 'Phones are on' : 'Phone system is offline';
    applyBtn.hidden = !status.dirty;
    window.dispatchEvent(new CustomEvent('sipdeck:status', { detail: status }));
  } catch { /* handled by api() */ }
}

async function applyChanges() {
  applyBtn.disabled = true;
  try {
    const r = await api('POST', '/apply');
    toast(r.warning ? r.warning : 'Your changes are live');
  } catch (e) { toast(e.message, true); }
  applyBtn.disabled = false;
  refreshStatus();
}

async function logout() {
  try { await api('POST', '/logout'); } catch { /* ignore */ }
  session = null; setCSRF(''); boot();
}

// ---------------- auth screens ----------------
function loginScreen(setup, needCode) {
  const err = h('div', { class: 'err', hidden: true });
  const showErr = (m) => { err.textContent = m; err.hidden = !m; };
  const signedIn = (r) => { session = r; setCSRF(r.csrf); start(); };
  const brandEl = h('div', { class: 'brand' }, h('span', { class: 'brand-mark' }, icon('phone')), 'SipDeck');

  const inputField = (label, input, hint) => h('div', { class: 'field' }, h('label', { for: input.id }, label), input, hint ? h('div', { class: 'hint' }, hint) : null);
  // Plain inputs with autocomplete hints so iCloud Keychain / password
  // managers can fill and save the password.
  const user = h('input', { type: 'text', id: 'login-user', autocomplete: 'username', autocapitalize: 'none', spellcheck: 'false' });
  const pw = h('input', { type: 'password', id: 'login-pw', autocomplete: setup ? 'new-password' : 'current-password' });

  if (setup) {
    // At home there's nothing to prove: the first visitor makes the account.
    const code = needCode ? h('input', { type: 'text', id: 'setup-code', autocomplete: 'off', autocapitalize: 'none', spellcheck: 'false' }) : null;
    const show = h('button', { class: 'linkbtn pw-show', type: 'button', onclick: () => { const on = pw.type === 'password'; pw.type = on ? 'text' : 'password'; show.textContent = on ? 'Hide' : 'Show'; } }, 'Show');
    const btn = h('button', { class: 'btn primary wide', type: 'submit' }, 'Create account');
    app.replaceChildren(h('div', { class: 'login' }, h('form', { class: 'card', onsubmit: async (e) => {
      e.preventDefault(); showErr('');
      try {
        const r = await busy(btn, () => api('POST', '/setup', { username: user.value.trim(), password: pw.value, token: code ? code.value.trim() : '' }, { allow401: true }));
        localStorage.removeItem('wizardStep');
        location.hash = '#/welcome'; signedIn(r);
      } catch (ex) { showErr(ex.message); }
    } }, brandEl, h('h1', {}, 'Welcome'), h('p', { class: 'login-sub' }, 'Make an account to manage your phones.'),
    h('div', { class: 'form' }, err, code ? inputField('Setup code', code, 'You’re not on the home network, so SipDeck asks for the code saved in its data folder as setup-token.') : null,
      inputField('Username', user), h('div', { class: 'pw-wrap' }, inputField('Password', pw, 'At least 12 characters. A short sentence works well.'), show), btn))));
    (code || user).focus();
    return;
  }

  const btn = h('button', { class: 'btn primary wide', type: 'submit' }, 'Sign in');
  app.replaceChildren(h('div', { class: 'login' }, h('form', { class: 'card', onsubmit: async (e) => {
    e.preventDefault(); showErr('');
    try {
      const r = await busy(btn, () => api('POST', '/login', { username: user.value.trim(), password: pw.value }, { allow401: true }));
      if (r.totp_required) return codeScreen(r.ticket);
      signedIn(r);
    } catch (ex) { showErr(ex.message); }
  } }, brandEl, h('h1', {}, 'Sign in'), h('div', { class: 'form' }, err, inputField('Username', user), inputField('Password', pw), btn))));
  user.focus();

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
  if (!s.authenticated) return loginScreen(s.setup_required, s.setup_code_required);
  session = s; setCSRF(s.csrf); start();
}
onReauth(reauthSheet);
if ('serviceWorker' in navigator && window.isSecureContext) navigator.serviceWorker.register('/sw.js').catch(() => { /* untrusted certificate: no offline support */ });

function start() {
  // Guided setup opens at sign-in until it's finished or put off.
  if (session.onboarding && /^(#\/?(dashboard)?)?$/.test(location.hash)) history.replaceState(null, '', '#/welcome');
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
  const menuName = name === 'person' ? 'extensions' : name === 'connections' ? 'trunks' : name; // a person's page belongs to People & rooms
  side.classList.remove('open');
  document.body.classList.toggle('in-setup', name === 'welcome' || name === 'wizard'); // just the steps, no menus
  for (const a of side.querySelectorAll('a')) {
    a.classList.toggle('active', a.dataset.route === menuName);
  }
  // Show the group you're in; close it again when you leave, unless you opened it.
  for (const d of side.querySelectorAll('details')) d.open = !!d.querySelector('a.active') || localStorage.getItem('nav:' + d.firstChild.textContent) === '1';
  const inMore = !TABS.some(([r]) => r === name);
  for (const a of tabbar.querySelectorAll('a')) a.classList.toggle('active', a.dataset.route === name || (inMore && a.dataset.route === 'more'));
  window.scrollTo(0, 0);
  const label = NAV.find((n) => n[2] === menuName)?.[1] || (name === 'more' ? 'More' : null);
  setPageIcon(NAV.find((n) => n[2] === menuName)?.[3]);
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
    view.append(h('div', { class: 'card page-error' }, tile('bolt'), h('div', {}, h('h3', {}, 'This page couldn’t load'),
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
function crudPage({ listClass, title, lede, path, cols, fields, defaults = {}, empty, needs = [], rowMenuItems, addLabel = 'Add', editTitle, below }) {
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
    header(c, title, lede, h('button', { class: 'btn primary', onclick: () => edit(null) }, icon('plus'), addLabel));
    c.append(table([...cols, { label: '', class: 'actions', get: (r) => [
      h('button', { class: 'btn small', onclick: () => edit(r) }, 'Edit'),
      r.builtin ? null : rowMenu(r.name || r.number || r.code, [...(rowMenuItems ? rowMenuItems(r) : []), ['Delete', async () => {
        if (await confirmBox(`Delete “${r.name || r.number || r.code}”?`)) { await attempt(() => api('DELETE', `/${path}/${r.id}`), 'Deleted'); route(); }
      }, true]])] }], items, empty || `No ${title.toLowerCase()} yet. Press Add to create the first one.`,
    { class: listClass, icon: NAV.find((n) => n[2] === location.hash.slice(2).split('?')[0])?.[3] }));
    if (below) await below(c, items);
  };
}

// ---------------- custom field renderers ----------------
function destField(label, key, opts = {}) {
  return { key, label, type: 'custom', render: (v) => {
    v = v || { type: opts.allowNone ? '' : 'extension', target: '', number: '' };
    const types = [['extension', 'Ring a person or room'], ['ringgroup', 'Ring group'], ['ivr', 'Call menu'], ['timerule', 'Schedule (open hours)'], ['voicemail', 'Voicemail box'], ['page', 'Page group (speakers)'], ['assistant', 'AI assistant'], ['trunk', 'Phone line, AI agent or Home Assistant'],
      ['playback', 'Play a recording'], ['moh', 'Hold music'], ['hangup', 'Hang up']];
    if (opts.wakeup) types.splice(9, 0, ['wakeup', 'Wake-up call menu']);
    const typeSel = h('select', {}, opts.allowNone ? h('option', { value: '' }, 'None') : null, types.map(([a, b]) => h('option', { value: a }, b)));
    typeSel.value = v.type || '';
    const tgt = h('select');
    const num = h('input', { type: 'text', placeholder: 'Number to dial on that line', value: v.number || '' });
    const draw = () => {
      const t = typeSel.value;
      const o = { extension: extOpts(), voicemail: [...L.mailboxes.map((m) => [m.id, `${m.number} · ${m.name}`]), ...L.extensions.filter((e) => e.voicemail).map((e) => [e.id, `${e.number} · ${e.name}`])],
        ringgroup: L.ringgroups.map((g) => [g.id, `${g.number} · ${g.name}`]), trunk: trunkOpts(), playback: mediaOpts('*')(), moh: mohOpts(),
        assistant: L.assistants.map((a) => [a.id, `${a.number} · ${a.name}`]), ivr: L.ivrs.map((m) => [m.id, m.name]), timerule: L.timerules.map((r) => [r.id, r.name]), page: L.pagegroups.map((g) => [g.id, `${g.number} · ${g.name}`]) }[t];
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

const KEYTYPES = [['blf', 'Call + busy light'], ['speeddial', 'Speed dial'], ['intercom', 'Intercom'], ['page', 'Announce to a group'], ['ha', 'Home Assistant button'],
  ['line', 'Line'], ['park', 'Call park'], ['dtmf', 'Send tones'], ['voicemail', 'Voicemail'], ['dnd', 'Do not disturb'], ['none', 'Empty']];
// What a button does, in a few words.
function keyText(k) {
  if (k.label) return k.label;
  const e = L.extensions.find((x) => x.number === k.value);
  const kind = (KEYTYPES.find((x) => x[0] === k.type) || [0, k.type])[1];
  return e ? (k.type === 'intercom' ? `Intercom ${e.name}` : e.name) : k.value ? `${kind} ${k.value}` : kind;
}
const parkCode = () => (L.featurecodes.find((f) => f.action === 'park' && f.enabled) || {}).code || '';
const VALUED = ['blf', 'speeddial', 'dtmf', 'intercom', 'page', 'ha'];
function keysField(label, key, hint, phone) {
  return { key, label, type: 'custom', wide: true, render: (v) => {
    const rows = (v || []).map((k) => ({ ...k }));
    const box = h('div');
    const map = keyMap(() => rows, keyText, modelKey(phone?.model, phone?.vendor));
    box.addEventListener('input', () => map.update());
    box.addEventListener('change', () => map.update());
    const draw = () => {
      map.update();
      clear(box);
      box.append(h('div', { class: 'keygrid' }, h('span', { class: 'h' }, '#'), h('span', { class: 'h' }, 'Type'), h('span', { class: 'h' }, 'Person or number'), h('span', { class: 'h' }, 'Label'), h('span'),
        rows.map((k, i) => {
          const t = h('select', { onchange: () => { const redraw = ['ha', 'page'].includes(k.type) !== ['ha', 'page'].includes(t.value) || ['ha', 'page'].includes(t.value); const was = k.type; k.type = t.value; if (redraw) k.value = ''; if (k.type === 'park') k.value = ''; if (redraw || k.type === 'park' || was === 'park') draw(); } }, KEYTYPES.map(([a, b]) => h('option', { value: a }, b))); t.value = k.type || 'blf';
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
              if (k.type === 'park') return h('span', { class: 'muted' }, parkCode() ? `Dials ${parkCode()}` : h('span', {}, 'Call park is off. ', h('a', { href: '#/featurecodes' }, 'Turn it on under Star codes')));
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
        } }, icon('plus'), 'Everyone, with busy lights'),
        h('button', { class: 'btn small', type: 'button', onclick: () => {
          for (const e of L.extensions) if (!rows.some((r) => r.type === 'intercom' && r.value === e.number)) rows.push({ type: 'intercom', value: e.number, label: ('Intercom ' + e.name).slice(0, 24) });
          draw();
        } }, icon('plus'), 'Intercom for everyone'),
        parkCode() ? h('button', { class: 'btn small', type: 'button', onclick: () => {
          if (!rows.some((r) => r.type === 'park')) rows.push({ type: 'park', value: '', label: 'Park' });
          ['71', '72', '73'].forEach((n, i) => { if (!rows.some((r) => r.type === 'blf' && r.value === n)) rows.push({ type: 'blf', value: n, label: 'Parked ' + (i + 1) }); });
          draw();
        } }, icon('plus'), 'Call park and 3 spots') : null));
    };
    draw();
    return { el: h('div', { class: 'field' }, h('label', {}, label), map.el, box, hint ? h('div', { class: 'hint' }, hint) : null),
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
    // Or use a recording you already have: upload it right here.
    const file = h('input', { type: 'file', accept: 'audio/*,.wav,.mp3,.m4a,.ogg,.flac,.aac', hidden: true });
    const upload = h('button', { class: 'btn small', type: 'button', title: 'Use a recording you already have' }, icon('upload'), 'Upload');
    upload.onclick = () => file.click();
    file.onchange = () => busy(upload, async () => {
      const f = file.files[0];
      file.value = '';
      if (!f) return;
      const fd = new FormData(); fd.append('file', f);
      const kind = cat === '*' ? 'prompt' : cat;
      try {
        const [m] = await api('POST', '/media?category=' + encodeURIComponent(kind), fd);
        L.media.push(m);
        fill(m.id);
        sel.dispatchEvent(new Event('change', { bubbles: true }));
        toast(`Added ${m.name}`);
      } catch (e) { toast(`${f.name}: ${e.message}`, true); }
    });
    // A menu can draft its greeting from its keys ("Press 1 for …").
    let fromKeys = null;
    if (ctx && ctx().draft) {
      fromKeys = h('button', { class: 'btn small', type: 'button', title: 'Write the greeting from this menu’s keys' }, icon('sparkle'), 'Write from choices');
      fromKeys.onclick = async () => {
        const d = ctx();
        const text = d.draft();
        if (!text) { toast('Add a key to the menu first.', true); return; }
        const cur = L.media.find((m) => m.id === sel.value);
        const tts = cur && cur.text;
        const m = await ttsSheet({ title: 'Greeting from the menu’s choices', text, voice: tts ? cur.voice : d.voice, style: tts ? cur.style : d.style,
          name: tts ? cur.name : [d.name, label].filter(Boolean).join(' — '), fixedCategory: cat === '*' ? '' : cat, category: cat === '*' ? 'prompt' : cat,
          replace: tts ? cur.id : '', replaceName: tts ? cur.name : '' });
        if (!m) return;
        const i = L.media.findIndex((x) => x.id === m.id);
        if (i >= 0) L.media[i] = m; else L.media.push(m);
        fill(m.id);
        d.onDraft?.(text);
      };
    }
    return { el: h('div', { class: 'field' }, h('label', {}, label), h('div', { class: 'inline-field' }, sel, play, write, upload, file, fromKeys), hint ? h('div', { class: 'hint' }, hint) : null),
      get: () => sel.value };
  } };
}

// ---------------- pages ----------------
PAGES.dashboard = async (c) => {
  await lookups('extensions', 'trunks');
  const since = new Date(Date.now() - 864e5).toISOString().replace(/\.\d{3}Z$/, 'Z');
  const [first, phones, messages, missed] = await Promise.all([api('GET', '/status'), api('GET', '/phones'), api('GET', '/voicemail').catch(() => []),
    api('GET', `/calls?disp=missed&dir=in&limit=20&since=${since}`).then((r) => r.calls, () => [])]);
  let s = first;
  let live = null;
  const exts = [...L.extensions].sort((a, b) => a.number.localeCompare(b.number, undefined, { numeric: true }));

  // The panel: a key and a lamp for everyone, kept current while you watch.
  const title = h('h1', {});
  const line = h('p', { class: 'lede' });
  const keys = exts.map((e) => [e, roomKey(e)]);
  const deck = h('nav', { class: 'deck', 'aria-label': 'People and rooms' }, keys.map(([, k]) => k.el),
    h('button', { class: 'linekey add', type: 'button', onclick: async () => { if (await editPerson(null)) route(); } }, icon('plus'), h('span', { class: 'key-name' }, 'Add a person or room')));
  const look = h('section', { class: 'attention' });
  const paint = () => {
    const states = new Map(exts.map((e) => [e.number, roomState(e, s, live)]));
    keys.forEach(([e, k]) => k.set(states.get(e.number)));
    const t = headline(exts, states, s);
    if (title.textContent !== t) title.textContent = t;
  };
  const drawLook = () => attention(look, { s, exts, phones: phones || [], messages: messages || [], missed, apply: applyChanges, route });
  paint();
  line.append(...lineSentence(L.trunks, s).flat());
  drawLook();
  everySecond(deck, () => keys.forEach(([, k]) => k.tick()));
  // Only redraw the list when it would say something different.
  const gist = (x) => JSON.stringify([x.asterisk, x.dirty, x.counts, x.health?.items, x.registrations, x.today, (x.contacts || []).map((y) => y.endpoint + y.status).sort()]);
  const onStatus = (ev) => {
    if (!deck.isConnected) { window.removeEventListener('sipdeck:status', onStatus); return; }
    const changed = gist(ev.detail) !== gist(s);
    s = ev.detail;
    paint();
    if (changed) { line.replaceChildren(...lineSentence(L.trunks, s).flat()); drawLook(); }
  };
  c.append(h('div', { class: 'house-head' }, title, line), deck);
  window.addEventListener('sipdeck:status', onStatus);
  liveCalls(c, { exts: L.extensions, quiet: true, onLive: (r) => { live = r; paint(); } });

  // Only what's left to do, and only the things needed to make calls.
  const left = [
    ['Add people and rooms', 'Each gets a short number to dial', s.counts.extensions > 0, 'extensions'],
    ['Add your desk phones', 'SipDeck finds them on your network', (s.counts.phones || 0) > 0 || (s.contacts || []).length > 0, 'phones'],
    ['Connect your phone number', 'So calls can come in and go out', s.counts.trunks > 0, 'trunks'],
  ].filter((x) => !x[2]);
  if (left.length) {
    c.append(h('div', { class: 'card setup-left' }, h('div', { class: 'row' }, h('h2', {}, 'Finish setting up'), h('span', { class: 'spacer' }),
      h('a', { class: 'btn small primary', href: '#/welcome', id: 'guided-setup' }, 'Guided setup')),
    h('div', { class: 'checklist' }, left.map(([t, sub, , r]) => h('a', { class: 'step', href: '#/' + r },
      h('span', { class: 'tick' }), h('div', {}, h('div', { class: 't' }, t), h('div', { class: 'muted small-text' }, sub)), h('span', { class: 'go' }, icon('chevron')))))));
  }
  await moveCard(c);
  c.append(look);
  c.append(h('div', { class: 'section-head mt' }, h('h2', {}, 'Recent calls'), h('a', { class: 'btn small', href: '#/calls' }, 'See all')));
  c.append(table(callCols(true), s.recent_calls || [], 'No calls yet.', { class: 'calls compact', icon: 'phone' }));
  if (s.upcoming_wakeups?.length) {
    c.append(h('h2', {}, 'Next wake-up calls'));
    c.append(table([{ label: 'When', get: (w) => fmtTime(w.at) }, { label: 'For', get: (w) => extName(w.extension_id) }, { label: 'Status', get: (w) => pill(w.status) }], s.upcoming_wakeups, '', { icon: 'alarm', class: 'compact' }));
  }
  const tip = installHint();
  if (tip) c.append(tip);
};

const personFields = (o) => [
  { key: 'name', label: 'Name', placeholder: 'Kitchen', half: true },
  { key: 'number', label: 'Number to dial', placeholder: '101', half: true },
  { key: 'outbound', label: 'Can call outside numbers', type: 'checkbox', hint: 'Turn off for phones that should only reach the house. They can’t dial 911 either.' },
  { key: 'voicemail', label: 'Voicemail', type: 'checkbox' },
  ...(L.mailboxes.length ? [{ key: 'mailbox_id', label: 'Voicemail goes to', type: 'select', blank: 'Their own', options: () => L.mailboxes.map((m) => [m.id, `${m.name} · ${m.number}`]) }] : []),
  { key: 'vm_pin', label: 'Voicemail PIN', placeholder: 'Made for you if blank', half: true },
  { key: 'email', label: 'E-mail voicemail to', type: 'email', placeholder: 'Optional', half: true, hint: 'Needs e-mail set up in Settings.' },
  { key: 'cell', label: 'Cell phone', placeholder: '(555) 555-0123' },
  { key: 'texts_agreed', label: 'Agreed to texts', type: 'checkbox', hint: 'Tick only if they said yes to getting texts from this house. Their first text says how to stop. Changing the cell number clears this: tick it again once they say yes.' + (o.texts_stopped ? ' They replied STOP. Texts to them are off until they reply START.' : '') },
  { key: 'caller_id_num', label: 'Show this number when calling out', placeholder: 'Same as the phone line', advanced: true },
  { key: 'max_contacts', label: 'Phones that can share this number', type: 'number', min: 1, max: 10, advanced: true },
  { key: 'secret', label: 'SIP password', type: 'secret', placeholder: 'Made for you if blank', advanced: true, hint: 'Only needed to set up a phone by hand.',
    reveal: async () => (await api('POST', `/extensions/${o.id}/reveal`)).secret },
  { key: 'moh_class', label: 'Hold music', type: 'select', blank: 'Same as everyone', options: mohOpts, half: true, advanced: true },
  { key: 'pickup_group', label: 'Pickup group', type: 'number', min: 0, max: 63, half: true, advanced: true, hint: 'Anyone can answer a ringing phone with the pickup code and its number, or its busy light. The pickup code alone answers only phones in the same group. 0 = none.' },
  { key: 'codecs', label: 'Audio formats (codecs)', type: 'multi', options: CODECS, advanced: true },
];

// Add someone, or change their name, number and the rarely needed details.
async function editPerson(e) {
  await lookups('moh', 'mailboxes');
  const obj = e ? structuredClone(e) : { codecs: ['g722', 'ulaw'], max_contacts: 1, voicemail: true, outbound: true, pickup_group: 1 };
  const f = form(personFields(obj), obj);
  // The shared-box choice only matters while voicemail is on; it is kept when it's off.
  const goes = f.el.querySelector('select[id^="f-mailbox_id-"]')?.closest('.field'), vm = f.el.querySelector('input[id^="f-voicemail-"]');
  if (goes && vm) { const sync = () => { goes.hidden = !vm.checked; }; vm.addEventListener('change', sync); sync(); }
  const saved = await modal(e ? `Edit ${e.name}` : 'New person or room', f.el, { onSave: () => {
    const body = { ...obj, ...f.values() }; delete body.id;
    return e ? api('PUT', '/extensions/' + e.id, body) : api('POST', '/extensions', body);
  } });
  if (saved) toast('Saved');
  return saved;
}

PAGES.extensions = async (c) => {
  const [s] = await Promise.all([api('GET', '/status').catch(() => ({})), lookups('extensions', 'assistants')]);
  const on = connected(s);
  header(c, 'People & rooms', 'Everyone here has a short number (an “extension”). Dial it from any phone in the house to reach them.',
    h('button', { class: 'btn primary', onclick: async () => { if (await editPerson(null)) route(); } }, icon('plus'), 'Add'));
  c.append(table([
    { label: 'Number', class: 'r-side', get: (e) => h('span', { class: 'ext' }, e.number) },
    { label: 'Name', class: 'r-title', get: (e) => h('b', {}, e.name) },
    { label: 'Phone', class: 'r-sub', get: (e) => h('span', { class: 'lampline', 'data-lamp': on.has(e.number) ? 'ready' : 'off' }, on.has(e.number) ? 'Connected' : 'Not connected') },
    { label: 'Voicemail', get: (e) => (e.voicemail ? 'On' : h('span', { class: 'muted' }, 'Off')) }, { label: 'Can call', get: (e) => (e.outbound ? 'Anyone' : 'House only') },
    { label: '', class: 'actions', get: (e) => [h('a', { class: 'btn small', href: '#/person/' + e.id, 'aria-label': `Open ${e.name}` }, 'Open'),
      rowMenu(e.name, [['Edit', async () => { if (await editPerson(e)) route(); }], ['Set up iPhone app', () => phoneAppSheet(e, { route })], ['Delete', async () => {
        if (await confirmBox(`Delete “${e.name}”?`)) { await attempt(() => api('DELETE', '/extensions/' + e.id), 'Deleted'); route(); }
      }, true]])] },
  ], L.extensions, 'Nobody yet. Add a person or a room, like Kitchen.', { class: 'rows people', icon: 'person' }));
  await assistantsSection(c, { L, lookups, route });
};
PAGES.person = (c) => personPage(c, { L, lookups, route, editPerson, editPhone, keysField, keyText });

PAGES.ringgroups = crudPage({
  listClass: 'rows', title: 'Ring groups', path: 'ringgroups', needs: ['extensions', 'trunks', 'media', 'moh', 'ringgroups', 'ivrs', 'timerules', 'pagegroups', 'mailboxes'], editTitle: 'ring group',
  lede: 'Ring several phones at once with one number.',
  defaults: () => ({ ring_seconds: 25, members: [] }),
  cols: [{ label: 'Name', class: 'r-title', get: (g) => h('b', {}, g.name) }, { label: 'Number', class: 'r-side', get: (g) => g.number },
    { label: 'Rings', class: 'r-sub', get: (g) => g.members.map(extName).join(', ') }],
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
  const items = L.trunks.filter((t) => !t.assistant_id); // an assistant's own line lives with the assistant
  const st = await api('GET', '/status').catch(() => ({}));
  // Coming back from Telnyx's sign-in page.
  const back = takeSignInResult('#/trunks');
  const tx = await telnyxLoad();
  const edit = async (item, kind) => {
    const obj = item ? structuredClone(item) : { kind, name: KIND[kind], enabled: true, match: [], headers: [], ...TRUNK_PRESETS[kind] };
    const k = obj.kind;
    const specs = [
      { key: 'name', label: 'Name' }, ...(item ? [{ key: 'enabled', label: 'In use', type: 'checkbox' }] : []),
      { key: 'host', advanced: k === 'telnyx', label: k === 'homeassistant' ? 'Home Assistant IP address' : 'Server address', placeholder: k === 'ai' ? 'agent.example.com' : '',
        hint: k === 'homeassistant' ? 'Turn on the VoIP integration in Home Assistant first.' : k === 'telnyx' ? 'Already filled in for Telnyx.' : 'Your provider gives you this, along with the user name and password.' },
      { key: 'port', label: 'Port', type: 'number', half: true, advanced: true },
      { key: 'transport', label: 'Transport', type: 'select', half: true, advanced: true, options: [['udp', 'UDP'], ['tcp', 'TCP'], ['tls', 'TLS (encrypted signalling + SRTP)']] },
      ...(k === 'homeassistant' ? [] : [
        { key: 'username', label: 'User name', half: true, placeholder: k === 'ai' ? 'Optional' : '', hint: k === 'telnyx' ? 'From a Telnyx SIP connection that uses “Credentials”.' : '' },
        { key: 'secret', label: 'Password', type: 'secret', half: true, placeholder: k === 'ai' ? 'Optional' : '' },
        { key: 'caller_id_num', label: 'Your phone number', placeholder: '+15551234567', hint: 'People you call see this number.' },
        { key: 'register', label: 'Sign in to the provider (register)', type: 'checkbox', advanced: true, hint: 'Needed to receive calls with a user name and password.' },
        { key: 'e164', label: 'Add +1 to US and Canada numbers', type: 'checkbox', advanced: true },
        { key: 'from_domain', label: 'From domain', placeholder: 'Optional', advanced: true }]),
      ...(k === 'ai' ? [{ key: 'call_house', label: 'Let it ring people and groups', type: 'checkbox', hint: 'It can call phones in the house by number. It can’t call outside. Turn this on only if that address is used by your AI alone. Anything that calls from it can ring the house phones.' }] : []),
      { key: 'match', label: 'Accept incoming calls from', type: 'list', advanced: true, placeholder: 'IPs, CIDRs or host names', hint: 'Blank means the server address above.' },
      ...(k === 'ai' || k === 'generic' ? [{ key: 'headers', label: 'Extra SIP headers', type: 'custom', advanced: true, render: (v) => {
        const rows = (v || []).map((x) => ({ ...x })); const box = h('div');
        const draw = () => { clear(box); rows.forEach((r, i) => box.append(h('div', { class: 'row ordrow' },
          h('input', { type: 'text', placeholder: 'X-Agent-Id', value: r.name, oninput: (e) => { r.name = e.target.value.trim(); } }),
          h('input', { type: 'text', placeholder: 'value', value: r.value, oninput: (e) => { r.value = e.target.value; } }),
          h('button', { class: 'btn small danger', type: 'button', onclick: () => { rows.splice(i, 1); draw(); } }, '✕'))));
        box.append(h('button', { class: 'btn small', type: 'button', onclick: () => { rows.push({ name: 'X-', value: '' }); draw(); } }, icon('plus'), 'Header')); };
        draw();
        return { el: h('div', { class: 'field' }, h('label', {}, 'Extra SIP headers (sent on every call — e.g. which AI agent or prompt to use)'), box), get: () => rows };
      } }] : []),
      { key: 'codecs', label: 'Audio formats (codecs)', type: 'multi', options: CODECS, advanced: true },
    ];
    const f = form(specs, obj);
    const ok = await modal(item ? `Edit ${item.name}` : `Connect ${k === 'generic' ? 'a provider' : KIND[k]}`, f.el, { onSave: () => {
      const body = { ...obj, ...f.values() }; delete body.id;
      return item ? api('PUT', `/trunks/${item.id}`, body) : api('POST', '/trunks', body);
    } });
    if (!ok) return;
    toast('Saved — press Apply changes');
    // A new outside line does nothing until calls are told to use it.
    if (!item && (k === 'telnyx' || k === 'generic') && !(await api('GET', '/outbound'))?.length) { sessionStorage.setItem('flowSide', 'out'); location.hash = '#/flow'; return; }
    route();
  };
  const add = async () => {
    let ctrl;
    const row = (k, ic, t, sub) => h('button', { class: 'group-row link', type: 'button', onclick: () => { ctrl.close(null); edit(null, k); } }, tile(ic), h('div', { class: 'gt' }, h('div', { class: 't' }, t), h('div', { class: 'muted small-text' }, sub)), h('span', { class: 'go' }, icon('chevron')));
    await modal('What do you want to connect?', h('div', { class: 'group' },
      row('telnyx', 'phone', 'Telnyx', 'A real phone number, for calls in and out'), row('generic', 'cloud', 'Another phone provider', 'Any company that offers SIP'),
      row('ai', 'sparkle', 'AI voice agent', 'An assistant that answers or that you can call'), row('homeassistant', 'bolt', 'Home Assistant', 'Talk to your house from a phone')), { init: (x) => { ctrl = x; } });
  };
  header(c, 'Connections', 'How SipDeck reaches the outside: phone lines, AI services and the internet.');
  c.append(h('div', { class: 'section-head' }, h('h2', {}, 'Phone lines'), h('span', { class: 'row' },
      h('button', { class: 'btn', id: 'add-telnyx-line', onclick: () => addTelnyxLine(route) }, icon('cloud'), 'Add a Telnyx line'),
      h('button', { class: 'btn primary', onclick: add }, icon('plus'), 'Add a line'))),
    h('p', { class: 'muted' }, 'A line connects the house to the outside. The same line carries calls in and out.'));
  if (items.length) c.append(h('div', { class: 'explain' }, icon('tree'), h('p', {}, 'To choose who rings, or what people can dial, go to ', h('a', { href: '#/flow' }, 'Where calls go'), '.')));
  c.append(table([{ label: 'Name', class: 'r-title', get: (t) => h('b', {}, t.name) }, { label: 'Connects to', get: (t) => (t.kind === 'generic' ? t.host : KIND[t.kind]) }, { label: 'Your number', class: 'r-sub', get: (t) => [prettyNumber(t.caller_id_num) || h('span', { class: 'muted' }, '—'), telnyxTrunkExtras(t, tx, route)] },
    { label: 'Status', class: 'r-side', get: (t) => {
      if (!t.enabled) return pill('Off');
      if (!t.register) return pill('Ready', 'ok');
      const r = st.registrations?.['trunk-' + t.id];
      return r === 'Registered' ? pill('Working', 'ok') : pill(st.asterisk ? (/reject/i.test(r || '') ? 'Wrong user name or password' : 'Not connected') : 'Unknown', 'warn');
    } },
    { label: '', class: 'actions', get: (t) => [h('button', { class: 'btn small', onclick: () => edit(t) }, 'Edit'),
      rowMenu(t.name, [['Delete', async () => { if (await confirmBox(`Delete “${t.name}”? Calls stop using it.`)) { await attempt(() => api('DELETE', '/trunks/' + t.id), 'Deleted'); route(); } }, true]])] }],
  items, 'No lines yet. Phones in the house can still call each other.', { class: 'rows' }));
  await thunderPhoneCard(c, 'AI services');
  await textingCard(c);
  await tunnelCard(c);
  // Pick up what the person was doing when they left to sign in.
  if (back) {
    let pend = null;
    try { pend = JSON.parse(sessionStorage.getItem('txPending') || 'null'); } catch { /* ignore */ }
    sessionStorage.removeItem('txPending');
    if (!back.ok) toast(signInFailure(back), true);
    else if (pend?.id && items.find((t) => t.id === pend.id)) runMove(items.find((t) => t.id === pend.id), pend.kind, route);
    else addTelnyxLine(route, back);
  }
};
PAGES.connections = PAGES.trunks;

// Routes used to be their own page; both directions now live in Where calls go.
PAGES.routes = () => { location.replace('#/flow'); };

function destLabel(d) {
  if (!d) return '—';
  const n = { extension: () => extName(d.target), voicemail: () => 'Voicemail ' + (L.mailboxes.find((m) => m.id === d.target) ? `${L.mailboxes.find((m) => m.id === d.target).number} · ${L.mailboxes.find((m) => m.id === d.target).name}` : extName(d.target)), ringgroup: () => 'Ring group ' + (L.ringgroups.find((g) => g.id === d.target)?.name || ''),
    trunk: () => `${L.trunks.find((t) => t.id === d.target)?.name || 'Phone line'} → ${prettyNumber(d.number)}`, playback: () => 'Play ' + (L.media.find((m) => m.id === d.target)?.name || ''),
    moh: () => 'Hold music ' + (L.moh.find((m) => m.id === d.target)?.name || ''), wakeup: () => 'Wake-up menu', hangup: () => 'Hang up',
    assistant: () => 'AI assistant ' + (L.assistants.find((a) => a.id === d.target)?.name || ''),
    ivr: () => 'Menu ' + (L.ivrs.find((m) => m.id === d.target)?.name || ''), page: () => 'Page ' + (L.pagegroups.find((g) => g.id === d.target)?.name || ''), timerule: () => 'Schedule ' + (L.timerules.find((r) => r.id === d.target)?.name || '') }[d.type];
  return n ? n() : d.type;
}

// What each built-in code does, for somebody holding a phone.
const STAR = {
  vm_own: () => 'Plays this phone’s messages. Asks for the PIN',
  vm_any: () => 'Plays anyone’s messages. Asks for their number and PIN',
  wakeup: () => 'Books a wake-up call',
  echo: () => 'Repeats what you say, to test the sound',
  pickup: () => 'Answers a phone that’s ringing in another room',
  dnd: () => 'Stops this phone ringing. Dial again to undo',
  intercom: (code) => `Talks through someone’s speaker. Add their number, like ${code}101`,
  followme: () => 'Rings your cell too. Dial again to stop',
  block_last: () => 'Blocks the last outside number that called',
  park: (code) => `Parks your call so any phone can take it. Transfer the call to ${code}; it waits in a free spot, 71 to 79`,
};

PAGES.featurecodes = async (c) => {
  await lookups('extensions', 'trunks', 'ringgroups', 'media', 'moh', 'ivrs', 'timerules', 'pagegroups');
  return crudPage({ listClass: 'rows', title: 'Star codes', path: 'featurecodes', needs: ['mailboxes'], editTitle: 'star code',
    lede: 'Shortcuts you dial from any phone in the house, like *97 for voicemail. You can add your own.',
    defaults: { code: '*', enabled: true, dest: { type: 'trunk' } },
    cols: [{ label: 'Dial', class: 'r-side', get: (f) => h('span', { class: 'ext' }, f.code) }, { label: 'Name', class: 'r-title', get: (f) => [h('b', {}, f.name), f.enabled ? null : [' ', pill('Off')]] },
      { label: 'What it does', class: 'r-sub', get: (f) => (!f.builtin ? destLabel(f.dest) : STAR[f.action] ? STAR[f.action](f.code) : 'Added by a newer SipDeck. Not used by this one') }],
    fields: (o) => [{ key: 'code', label: 'Code', placeholder: '*200', half: true }, { key: 'name', label: 'Name', half: true }, { key: 'enabled', label: 'Enabled', type: 'checkbox' },
      ...(o.builtin ? [] : [destField('When dialled', 'dest', { wakeup: true })])],
  })(c);
};

PAGES.keyprofiles = crudPage({
  title: 'Phone buttons', path: 'keyprofiles', needs: ['extensions', 'pagegroups', 'haactions', 'featurecodes'], editTitle: 'button layout',
  lede: 'What the buttons beside a phone’s screen do. Make a layout here, then choose it for a phone under Desk phones.',
  defaults: { keys: [] },
  cols: [{ label: 'Name', get: (k) => h('b', {}, k.name) }, { label: 'Keys', get: (k) => h('div', { class: 'chips' }, k.keys.slice(0, 10).map((x) => pill(`${x.label || x.value || x.type}`)), k.keys.length > 10 ? pill(`+${k.keys.length - 10}`) : null) }],
  fields: [{ key: 'name', label: 'Name', placeholder: 'Family layout' }, keysField('Keys', 'keys', 'A busy light shows when that person is on a call. Press it to call them, or to answer their phone when it rings.')],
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
PAGES.move = (c) => movePage(c, { header, route, refreshStatus });
PAGES.wizard = (c) => PAGES.welcome(c); // Telnyx sends the person back here
PAGES.welcome = (c) => wizardPage(c, { refreshStatus, onDone: () => { session.onboarding = false; } });
PAGES.updates = (c) => updatesPage(c, { header });
PAGES.music = (c) => musicPage(c, { header });
PAGES.health = (c) => healthPage(c, { header, route });
PAGES.activity = (c) => activityPage(c, { header, route });

const BRANDS = { yealink: 'Yealink', grandstream: 'Grandstream', poly: 'Poly', generic: 'SIP device' };
async function editPhone(p) {
  const obj = p ? structuredClone(p) : { vendor: 'yealink', key_overrides: [] };
  const f = form([{ key: 'name', label: 'Name', placeholder: 'Kitchen phone', half: true },
    { key: 'extension_id', label: 'Whose phone is it?', type: 'select', blank: 'Nobody yet', options: extOpts, half: true },
    { key: 'key_profile_id', label: 'Buttons', type: 'select', blank: 'Standard', options: () => L.keyprofiles.map((k) => [k.id, k.name]) },
    { key: 'mac', label: 'MAC address', hint: 'On the label under the phone.', advanced: !!p },
    { key: 'vendor', label: 'Brand', type: 'select', options: [['yealink', 'Yealink'], ['grandstream', 'Grandstream'], ['poly', 'Poly / Polycom'], ['generic', 'Other (set up by hand)']], half: true, advanced: !!p },
    { key: 'model', label: 'Model', half: true, advanced: !!p },
    { ...keysField('Buttons just for this phone', 'key_overrides', 'If you add any, they replace the layout above.', obj), advanced: true }], obj);
  const ok = await modal(p ? 'Edit phone' : 'Add a phone by hand', f.el, { wide: true, onSave: () => {
    const body = { ...obj, ...f.values() }; delete body.id;
    return p ? api('PUT', '/phones/' + p.id, body) : api('POST', '/phones', body);
  } });
  if (ok) { if (p) await api('POST', `/phones/${p.id}/resync`).catch(() => {}); toast('Saved'); route(); }
}

PAGES.phones = async (c) => {
  await lookups('extensions', 'keyprofiles', 'settingprofiles', 'pagegroups', 'haactions', 'featurecodes');
  const [phones, found, prov] = await Promise.all([api('GET', '/phones'), api('GET', '/discovery'), api('GET', '/provisioning')]);
  const wiz = await api('GET', '/wizard').catch(() => ({}));
  const settings = await api('GET', '/settings').catch(() => ({}));
  const net = (wiz.addresses || []).find((a) => a.ip === wiz.pbx_host) || (wiz.addresses || [])[0];
  const scanBtn = h('button', { class: 'btn primary', type: 'button', id: 'scan', onclick: () => busy(scanBtn, async () => {
    if (!cidr.value.trim()) { help.open = true; cidr.focus(); toast('Type the network to search first', true); return; }
    localStorage.setItem('scanCidr', cidr.value);
    try { const r = await api('POST', '/discovery/scan', { cidrs: cidr.value.split(/[\s,]+/).filter(Boolean) }); toast(r.found ? `${r.found} ${r.found === 1 ? 'phone' : 'phones'} answered` : 'No phones answered. See “Phone not showing up?” below.'); route(); } catch (ex) { toast(ex.message, true); }
  }) }, icon('radar'), 'Look for phones');
  header(c, 'Desk phones', 'Plug a phone into your network, press Look for phones, then add it.', scanBtn);

  const cidr = h('input', { type: 'text', id: 'scan-net', placeholder: '192.168.1.0/24', value: (settings.scan_networks || []).join(', ') || localStorage.getItem('scanCidr') || net?.cidr || '' });
  if (found?.length) {
    c.append(h('h2', {}, found.length === 1 ? 'New phone found' : `${found.length} new phones found`));
    for (const d of found) {
      c.append(setupCard(d, {
        people: extOpts,
        addPerson: async () => { const e = await editPerson(null); if (!e || e === true) return null; await lookups('extensions'); return e.id || null; },
        onDone: () => { setTimeout(route, 1500); },
        adoptLater: (x) => adopt(x),
        menu: rowMenu(d.ip, [['Ignore this phone', async () => { await attempt(() => api('POST', `/discovery/${d.id}/ignore`)); route(); }]]),
      }));
    }
  }

  // Adopted phones + bulk editing
  const selected = new Set();
  const bulkBar = h('div', { class: 'toolbar card mt', hidden: true });
  const updateBar = () => { bulkBar.hidden = selected.size === 0; bulkCount.textContent = `${selected.size} selected`; };
  const bulkCount = h('b');
  const bulk = async (body, msg) => { const r = await attempt(() => api('POST', '/phones/bulk', { ids: [...selected], ...body })); toast(msg(r)); route(); };
  bulkBar.append(bulkCount,
    h('button', { class: 'btn', onclick: async () => {
      const f = form([{ key: 'key_profile_id', label: 'Button layout', type: 'select', blank: '(none)', options: () => L.keyprofiles.map((k) => [k.id, k.name]) },
        { key: 'clear', label: 'Replace buttons set on single phones', type: 'checkbox' }]);
      if (await modal('Button layout', f.el, { saveLabel: 'Apply to selected' })) { const v = f.values(); await bulk({ key_profile_id: v.key_profile_id, clear_overrides: v.clear }, (r) => `Updated ${r.updated} phone(s)`); }
    } }, 'Buttons…'),
    h('button', { class: 'btn', onclick: () => { sessionStorage.setItem('psSel', JSON.stringify([...selected])); sessionStorage.setItem('psTab', 'settings'); location.hash = '#/phonesettings'; } }, 'Settings…'),
    h('button', { class: 'btn', onclick: async () => {
      const f = form([{ key: 'pos', label: 'Key position', type: 'number', min: 1, max: 64, default: 1 },
        { key: 'type', label: 'Type', type: 'select', options: KEYTYPES }, { key: 'value', label: 'Value', placeholder: 'extension or number' }, { key: 'label', label: 'Label' }]);
      if (await modal('Set one button on these phones', f.el, { saveLabel: 'Apply to selected' })) {
        const v = f.values();
        await bulk({ set_keys: { [String(v.pos)]: { type: v.type, value: VALUED.includes(v.type) ? v.value : '', label: v.label } } }, (r) => `Updated ${r.updated} phone(s)`);
      }
    } }, 'One button…'),
    h('button', { class: 'btn primary', onclick: () => bulk({ resync: true }, (r) => `${r.resynced} updating` + (r.resync_failed ? `, ${r.resync_failed} not reachable` : '')) }, 'Update now'));

  if (found?.length) c.append(h('h2', {}, 'Your phones'));
  const all = h('input', { type: 'checkbox', title: 'Select all', onchange: (e) => {
    for (const cb of c.querySelectorAll('input[data-phone]')) { cb.checked = e.target.checked; cb.dispatchEvent(new Event('change')); }
  } });
  c.append(bulkBar);
  c.append(table([
    { label: all, class: 'r-check', get: (p) => h('input', { type: 'checkbox', 'data-phone': p.id, 'aria-label': `Select ${p.name || p.mac}`, onchange: (e) => { e.target.checked ? selected.add(p.id) : selected.delete(p.id); updateBar(); } }) },
    { label: 'Phone', class: 'r-title', get: (p) => [h('b', {}, p.name || `${BRANDS[p.vendor] || p.vendor} ${p.model}`), h('div', { class: 'muted small-text' }, `${BRANDS[p.vendor] || p.vendor} ${p.model || ''}`)] },
    { label: 'Belongs to', class: 'r-sub', get: (p) => (p.extension_id ? h('a', { href: '#/person/' + p.extension_id }, extName(p.extension_id)) : pill('Nobody yet', 'warn')) },
    { label: 'Buttons', get: (p) => [L.keyprofiles.find((k) => k.id === p.key_profile_id)?.name || h('span', { class: 'muted' }, 'Standard'), p.key_overrides?.length ? h('span', { class: 'muted' }, ' + own') : null] },
    { label: 'Last updated', class: 'r-side', get: (p) => p.last_provisioned ? fmtTime(p.last_provisioned) : h('span', { title: 'Restart the phone so it picks up its setup' }, pill('Restart the phone', 'warn')) },
    { label: '', class: 'actions', get: (p) => [
      h('button', { class: 'btn small', onclick: () => editPhone(p) }, 'Edit'),
      rowMenu(p.name || p.mac, [
        ['Ring, screen & picture', () => { sessionStorage.setItem('psSel', JSON.stringify([p.id])); sessionStorage.setItem('psTab', 'settings'); location.hash = '#/phonesettings'; }],
        ['Update now', () => attempt(() => api('POST', `/phones/${p.id}/resync`), 'The phone is updating')],
        p.vendor === 'grandstream' ? null : ['Put it back the way it was', () => putBackSheet(p, route)],
        ['View technical setup', async () => { const r = await attempt(() => api('GET', `/phones/${p.id}/config`)); modal('Generated config (secrets hidden)', h('pre', { class: 'config' }, r.config), { wide: true }); }],
        ['Remove', async () => { if (await confirmBox('Remove this phone? The person or room it belongs to is kept.', 'Remove')) { await attempt(() => api('DELETE', '/phones/' + p.id), 'Removed'); route(); } }, true]])] }],
  phones || [], 'No desk phones yet.', { class: 'rows' }));

  const pu = provURL(prov);
  const help = drawer('Phone not showing up?', null,
    h('div', { class: 'field' }, h('label', { for: 'scan-net' }, 'Network to search'), cidr, h('div', { class: 'hint' }, 'Filled in when SipDeck can tell. Usually your router’s address with 0/24 at the end. Phones on more than one network? Type each one, with a comma between.'), h('div', { class: 'hint', id: 'ports-note' })),
    h('p', { class: 'mt' }, h('b', {}, 'Or point the phone at SipDeck. '), 'Open the phone’s own web page, find “Auto Provision”, paste this as the server address and restart the phone. If your router supports DHCP option 66, you can put it there for every phone.'),
    h('div', { class: 'row' }, pu.code, pu.show, pu.copy),
    h('div', { class: 'mt', id: 'router-help' }),
    h('div', { class: 'row mt' }, h('button', { class: 'btn small', type: 'button', onclick: () => editPhone(null) }, icon('plus'), 'Add a phone by hand'),
      h('button', { class: 'btn small', type: 'button', onclick: async () => { if (await confirmBox('Phones using the old address stop updating until you give them the new one.', 'Change password')) { await attempt(() => api('POST', '/provisioning/rotate'), 'Password changed'); route(); } } }, 'Change this address’s password')));
  help.id = 'phone-help';
  c.append(help);
  routerHelp().then((el) => help.querySelector('#router-help')?.replaceChildren(el));
  portsNote().then((t) => { const n = help.querySelector('#ports-note'); if (n) n.textContent = t; });

  async function adopt(d) {
    const f = form([
      { key: 'name', label: 'Name', placeholder: 'Kitchen phone' },
      ...(d.mac ? [] : [{ key: 'mac', label: 'MAC address', hint: 'Not detected automatically — check the label on the phone.' }]),
      { key: 'vendor', label: 'Brand', type: 'select', options: [['yealink', 'Yealink'], ['grandstream', 'Grandstream'], ['poly', 'Poly / Polycom'], ['generic', 'Other (set up by hand)']], advanced: d.vendor !== 'generic' },
      { key: 'extension_id', label: 'Whose phone is it?', type: 'select', options: () => [...extOpts(), ['new', 'Someone new (uses the name above)'], ['', 'Nobody yet']] },
      { key: 'key_profile_id', label: 'Buttons', type: 'select', blank: 'Standard', advanced: true, options: () => L.keyprofiles.map((k) => [k.id, k.name]) },
      { key: 'setting_profile_id', label: 'Saved set of settings', type: 'select', blank: 'None', advanced: true, options: () => L.settingprofiles.map((k) => [k.id, k.name]) },
    ], { vendor: d.vendor, extension_id: L.extensions.find((e) => !phones?.some((p) => p.extension_id === e.id))?.id || 'new' });
    const ok = await modal(`Add ${BRANDS[d.vendor] || d.vendor} ${d.model || ''}`, f.el, { saveLabel: 'Add', onSave: () => api('POST', `/discovery/${d.id}/adopt`, { mac: '', ...f.values() }) });
    if (ok) { toast('Added. Press Apply changes, then restart the phone.'); route(); }
  }
};

PAGES.media = async (c) => {
  await lookups('media', 'moh');
  header(c, 'Recordings & hold music', 'Sounds callers hear: hold music, menus and greetings. Upload, record, or type the words.',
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

PAGES.voicemail = (c) => voicemailPage(c, { header, route });
PAGES.messages = (c) => messagesPage(c, { header, route });

PAGES.wakeup = async (c) => {
  await lookups('extensions', 'media', 'characters', 'menus', 'moh');
  const tab = sessionStorage.getItem('wakeTab') || 'calls';
  header(c, 'Wake-up calls', 'Guests dial the wake-up code (default *62), pick a character, and key in a time. SipDeck calls back at that time with the character’s recording.');
  c.append(h('div', { class: 'tabs' }, [['calls', 'Scheduled calls'], ['characters', 'Characters'], ['menus', 'Menus'], ['settings', 'Settings & prompts']].map(([k, l]) =>
    h('button', { class: k === tab ? 'active' : '', onclick: () => { sessionStorage.setItem('wakeTab', k); route(); } }, l))));
  const inner = h('div'); c.append(inner);
  const charOpts = () => L.characters.map((x) => [x.id, x.name]);

  if (tab === 'calls') {
    const calls = (await api('GET', '/wakeupcalls')) || [];
    const add = async () => {
      const f = form([{ key: 'extension_id', label: 'Who to call', type: 'select', options: extOpts },
        { key: 'time', label: 'Time', type: 'time', half: true }, { key: 'repeat', label: 'Repeat', type: 'select', options: [['once', 'Once'], ['daily', 'Every day'], ['weekdays', 'Weekdays']], half: true },
        { key: 'character_id', label: 'Character', type: 'select', blank: 'Default (time announcement)', options: charOpts }]);
      if (await modal('Schedule a wake-up call', f.el, { onSave: () => api('POST', '/wakeupcalls', f.values()) })) { toast('Scheduled'); route(); }
    };
    inner.append(h('div', { class: 'toolbar' }, h('span', { class: 'spacer' }), h('button', { class: 'btn primary', onclick: add }, icon('plus'), 'Schedule')));
    const kind = { scheduled: 'ok', calling: 'warn', missed: 'bad', done: '', cancelled: '' };
    inner.append(table([
      { label: 'When', get: (w) => [h('b', {}, fmtTime(w.at)), w.repeat !== 'once' ? [' ', pill(w.repeat)] : null] },
      { label: 'For', get: (w) => extName(w.extension_id) },
      { label: 'Character', get: (w) => L.characters.find((x) => x.id === w.character_id)?.name || 'Default' },
      { label: 'Status', get: (w) => [pill(w.status, kind[w.status]), h('div', { class: 'muted' }, w.last_result || '')] },
      { label: 'Set from', get: (w) => w.source },
      { label: '', class: 'actions', get: (w) => [
        h('button', { class: 'btn small', onclick: async () => { await attempt(() => api('POST', `/wakeupcalls/${w.id}/now`), 'Calling within 10 seconds'); route(); } }, 'Call now'), ' ',
        h('button', { class: 'btn small danger', onclick: async () => { await attempt(() => api('DELETE', '/wakeupcalls/' + w.id), 'Removed'); route(); } }, 'Remove')] }],
    calls, 'No wake-up calls yet.'));
  } else if (tab === 'characters') {
    await crudPage({ title: 'Characters', path: 'characters', needs: [], editTitle: 'character',
      lede: 'A character is who calls you back. The simplest is one recording, written, uploaded or picked from your library; setting the time and the rest use the general prompts. Music can play after it.',
      defaults: { simple: true },
      cols: [{ label: 'Name', get: (x) => h('b', {}, x.name) }, { label: 'Voice', get: (x) => x.voice ? pill(voiceLabel(x.voice), 'accent') : h('span', { class: 'muted' }, 'default') },
        { label: 'Wake-up message', get: (x) => { const m = L.media.find((y) => y.id === x.wake); return m ? h('div', { class: 'row' }, playButton(() => `/api/media/${m.id}/audio`), m.name) : h('span', { class: 'muted' }, 'time announcement'); } }],
      fields: (o) => {
        // The character's voice + style become the defaults whenever you press "Write".
        const cur = {};
        const ctx = () => ({ voice: cur.voice?.() || '', style: cur.style?.() || '', name: cur.name?.() || o.name || '' });
        // "One recording" hides the lines a simple character doesn't use.
        const only = (spec) => ({ ...spec, render: (v) => { const r = spec.render(v); r.el.classList.add('full-only'); return r; } });
        const kind = { key: 'simple', label: 'Kind', type: 'custom', render: (v) => {
          const sel = h('select', { 'aria-label': 'Kind' }, h('option', { value: '1' }, 'One recording'), h('option', { value: '' }, 'A full set of lines'));
          sel.value = v ? '1' : '';
          const apply = () => sel.closest('.form')?.parentElement?.querySelectorAll('.full-only').forEach((e) => { e.hidden = !!sel.value; });
          sel.onchange = apply; setTimeout(apply, 0);
          return { el: h('div', { class: 'field' }, h('label', {}, 'Kind'), sel, h('div', { class: 'hint' }, 'One recording: setting the time uses the general prompts. A full set gives the character its own lines for every step.')), get: () => !!sel.value };
        } };
        return [kind, { key: 'name', label: 'Name', type: 'custom', half: true, render: (v) => { const f = field({ key: 'name', label: 'Name', placeholder: 'Pirate Pete' }, v); cur.name = f.get; return f; } },
          { key: 'voice', label: 'Voice', type: 'custom', half: true, render: (v) => { const p = voicePicker(v); cur.voice = p.get; return { el: h('div', { class: 'field' }, h('label', {}, 'Voice'), p.el), get: p.get }; } },
          only({ key: 'style', label: 'Style', type: 'custom', render: (v) => { const f = field({ key: 'style', label: 'Personality / style', placeholder: 'e.g. a jolly old pirate with a gravelly voice', hint: 'Used by OpenAI voices when you write this character’s lines.' }, v); cur.style = f.get; return f; } }),
          only(mediaSelect('Intro (played when chosen)', 'intro', 'wakeup', 'e.g. “Ahoy! Cap’n Pete at yer service.”', ctx)),
          only(mediaSelect('Ask for the time', 'ask_time', 'wakeup', 'e.g. “Arr, what hour shall I wake ye? Enter it as four digits.”', ctx)),
          only(mediaSelect('Confirmation', 'confirm', 'wakeup', 'Played before the scheduled time is read back.', ctx)),
          mediaSelect('Wake-up recording', 'wake', 'wakeup', 'What plays when the call is answered. Write it, upload one you have, or pick one.', ctx),
          only(mediaSelect('Snooze reply', 'snooze', 'wakeup', '', ctx)), only(mediaSelect('Goodbye', 'goodbye', 'wakeup', '', ctx)),
          { key: 'music', label: 'Then play', type: 'select', blank: 'Nothing', options: mohOpts, half: true, hint: 'A hold-music playlist, Music Assistant ones included. 1 = I’m up, 2 = snooze still work.' },
          { key: 'music_minutes', label: 'For (minutes)', type: 'number', min: 1, max: 60, half: true, placeholder: '5' }];
      },
    })(inner);
  } else if (tab === 'menus') {
    const ctx = { L, route, mediaSelect, charOpts };
    if (localStorage.getItem('wakeView') !== 'list') { await wakeMenusMap(inner, ctx); return; }
    await crudPage({ title: 'Menus', path: 'menus', needs: [], editTitle: 'menu',
      lede: 'Menus let callers choose a character, hear their scheduled calls, or cancel them. Pick the starting menu under Settings & prompts.',
      defaults: { options: [{ digit: '1', action: 'character', target: '' }] },
      cols: [{ label: 'Name', get: (m) => h('b', {}, m.name) }, { label: 'Keys', get: (m) => m.options.map((o) => `${o.digit}: ${o.action === 'character' ? (L.characters.find((x) => x.id === o.target)?.name || '?') : o.action === 'menu' ? '→ ' + (L.menus.find((x) => x.id === o.target)?.name || '?') : (MENU_ACTIONS.find((x) => x[0] === o.action)?.[1] || o.action)}`).join(' · ') }],
      fields: (o) => wakeMenuFields(o, ctx),
      below: (cc) => cc.append(h('div', { class: 'row mt' }, h('button', { class: 'btn', type: 'button', onclick: () => { localStorage.removeItem('wakeView'); route(); } }, icon('tree'), 'Show as a map'))),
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
      { key: 'intercom', label: 'Come on by itself on the speaker', type: 'checkbox', hint: 'Like an intercom call: the phone answers itself and plays the recording and music out loud. Hanging up then counts as awake. Phones that can’t answer by themselves just ring.' },
    ], w);
    const pf = form([
      mediaSelect('Enter the time (HHMM)', 'enter_time', 'prompt', 'Used when the character has no own prompt.'),
      mediaSelect('AM or PM? (1 = AM, 2 = PM)', 'am_pm', 'prompt', 'If blank, times are 24-hour.'),
      mediaSelect('Repeat? (1 once, 2 daily, 3 weekdays)', 'repeat', 'prompt', 'If blank, calls are one-off.'),
      mediaSelect('Confirmed', 'confirmed', 'prompt'), mediaSelect('Wake menu (1 = I’m up, 2 = snooze)', 'wake_menu', 'prompt'),
      mediaSelect('Invalid entry', 'invalid', 'prompt'), mediaSelect('All calls cancelled', 'cancelled', 'prompt'),
      mediaSelect('No calls scheduled', 'none_set', 'prompt'), mediaSelect('Goodbye', 'goodbye', 'prompt'),
    ], pr);
    const writeAll = h('button', { class: 'btn small', type: 'button', onclick: async () => {
      const next = await writeAllPrompts({ ...pr, ...pf.values() }, { voicePicker });
      if (!next) return;
      await attempt(() => api('PUT', '/wakeup/settings', { ...f.values(), prompts: next }), 'Prompts recorded and saved');
      L.media = (await api('GET', '/media')) || L.media;
      route();
    } }, icon('sparkle'), 'Write them all in one voice');
    inner.append(h('div', { class: 'card' }, f.el), h('div', { class: 'row between mt' }, h('h2', {}, 'General prompts'), writeAll), h('div', { class: 'card' }, pf.el),
      h('div', { class: 'row mt' }, h('button', { class: 'btn primary', onclick: () => attempt(() => api('PUT', '/wakeup/settings', { ...f.values(), prompts: pf.values() }), 'Saved') }, 'Save')));
  }
};

PAGES.voice = (c) => voicePage(c, { header });

PAGES.flow = async (c) => { await lookups('media'); return flowPage(c, { header, route, mediaSelect }); };

PAGES.settings = async (c) => {
  const s = await api('GET', '/settings');
  await lookups('moh');
  header(c, 'Settings', null);
  const f = form([
    { key: 'pbx_host', label: 'This box’s address', placeholder: '192.168.1.10', hint: 'Phones connect here. Change it only if your network changes.' },
    { key: 'sip_port', label: 'SIP port', type: 'number', half: true, advanced: true },
    { key: 'external_address', label: 'Public address', placeholder: s.detected_address || 'Found by itself', half: true, advanced: true, hint: s.detected_address ? `SipDeck found your internet address, ${s.detected_address}, and tells your phone company to send call sound there. Type one here only to override it.` : 'SipDeck finds your internet address by itself once a phone line is on. Type one here only if outside calls have no sound.' },
    { key: 'enable_tcp', label: 'Also listen on TCP', type: 'checkbox', advanced: true },
    { key: 'local_nets', label: 'Home networks', type: 'list', advanced: true },
    { key: 'ring_seconds', label: 'Seconds to ring before voicemail', type: 'number', half: true },
    { key: 'default_moh', label: 'Hold music', type: 'select', blank: 'Built-in', options: mohOpts, half: true },
    { key: 'vm_max_messages', label: 'Most messages per mailbox', type: 'number', half: true, advanced: true },
    { key: 'vm_max_seconds', label: 'Longest message (seconds)', type: 'number', half: true, advanced: true },
    { key: 'language', label: 'Language of built-in prompts', placeholder: 'en', advanced: true },
    { key: 'ha_webhook_url', label: 'Home Assistant webhook', advanced: true, placeholder: 'http://homeassistant.local:8123/api/webhook/sipdeck', hint: 'Optional. SipDeck tells this address about new voicemail and wake-up calls, so Home Assistant can react.' },
  ], s);
  c.append(h('div', { class: 'card' }, f.el, h('div', { class: 'row mt' }, h('button', { class: 'btn primary', onclick: () => attempt(() => api('PUT', '/settings', { ...s, ...f.values() }), 'Saved — press Apply changes') }, 'Save'))));
  await mailCard(c);

  c.append(h('a', { class: 'card linkcard mt', href: '#/accounts' }, tile('shield'),
    h('div', { class: 'gt' }, h('div', { class: 't' }, 'Accounts & sign-in'), h('div', { class: 'muted small-text' }, 'Your password, the people who can sign in, and signed-in devices.')),
    h('span', { class: 'go' }, icon('chevron'))));
};

PAGES.accounts = (c) => accountsPage(c, { header, route });

// "More" on phones: every section as an iOS-style grouped list.
PAGES.more = (c) => {
  header(c, 'More');
  let group = null;
  for (const [sect, label, r, ic] of NAV) {
    if (label === null) { c.append(h('div', { class: 'group-label' }, sect)); group = h('div', { class: 'group' }); c.append(group); continue; }
    if (!group) { group = h('div', { class: 'group' }); c.append(group); }
    group.append(h('a', { class: 'group-row link', href: '#/' + r }, h('span', { class: 'ic-cell' }, icon(ic)), h('div', { class: 'gt' }, h('div', { class: 't' }, label)), h('span', { class: 'go' }, icon('chevron'))));
  }
  c.append(h('div', { class: 'group mt' }, h('button', { class: 'group-row link danger', type: 'button', onclick: logout }, h('span', { class: 'ic-cell' }, icon('logout')), h('div', { class: 'gt' }, h('div', { class: 't' }, 'Sign out')))));
  if (!isStandalone()) c.append(installCard());
};

boot().catch((e) => { app.replaceChildren(h('div', { class: 'boot' }, 'Could not load SipDeck: ' + e.message)); });
