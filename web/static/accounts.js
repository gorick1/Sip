// Accounts: your profile and password, signed-in devices, the people who
// can manage SipDeck (with one-time invite links), plus the "Confirm it's
// you" sheet, the invite screen and the Home Screen install hints.
import { h, clear, api, toast, attempt, modal, confirmBox, fmtTime, pill, form, icon, busy, setCSRF } from './ui.js';

const METHOD = { password: 'Password', invite: 'Invite link' };

// "Safari on iPhone" from a user-agent string (for the devices list).
export function describeAgent(ua = '') {
  const dev = /iPhone/.test(ua) ? 'iPhone' : /iPad/.test(ua) ? 'iPad' : /Macintosh/.test(ua) ? 'Mac' : /Android/.test(ua) ? 'Android'
    : /Windows/.test(ua) ? 'Windows' : /CrOS/.test(ua) ? 'Chromebook' : /Linux/.test(ua) ? 'Linux' : 'Unknown device';
  const br = /Edg\//.test(ua) ? 'Edge' : /Firefox\//.test(ua) ? 'Firefox' : /CriOS|Chrome\//.test(ua) ? 'Chrome' : /Safari\//.test(ua) ? 'Safari' : '';
  return br ? `${br} on ${dev}` : dev;
}

export const initial = (s) => (s || '?').trim().slice(0, 1).toUpperCase();
const avatar = (s, big) => h('span', { class: 'avatar' + (big ? ' xl' : '') }, initial(s));

// ---------------- confirm it's you ----------------

export async function reauthSheet() {
  const pw = h('input', { type: 'password', autocomplete: 'current-password', placeholder: 'Your password', 'aria-label': 'Password' });
  return !!(await modal('Confirm it’s you', h('div', { class: 'form' },
    h('p', { class: 'muted' }, 'Adding or removing people needs your password again.'), pw), {
    saveLabel: 'Confirm', onSave: async () => { await api('POST', '/reauth', { password: pw.value }); return true; },
  }));
}

// ---------------- the page ----------------

export async function accountsPage(c, { header, route }) {
  const [acct, sessions, users] = await Promise.all([api('GET', '/account'), api('GET', '/account/sessions'), api('GET', '/users')]);
  header(c, 'Accounts', 'Who can manage SipDeck, and where they’re signed in.');

  // --- profile ---
  const nameIn = h('input', { type: 'text', value: acct.name || '', placeholder: 'Your name', maxlength: 60, 'aria-label': 'Your name' });
  c.append(h('div', { class: 'card profile' }, avatar(acct.name || acct.username, true),
    h('div', { class: 'who' }, h('div', { class: 'big' }, acct.name || acct.username), h('div', { class: 'muted' }, '@' + acct.username + ' · Administrator')),
    h('form', { class: 'row', onsubmit: (e) => { e.preventDefault(); attempt(() => api('PUT', '/account', { name: nameIn.value }), 'Saved').then(route); } },
      nameIn, h('button', { class: 'btn', type: 'submit' }, 'Save'))));

  // --- password ---
  c.append(h('h2', {}, 'Security'));
  c.append(h('div', { class: 'group' }, h('div', { class: 'group-row' }, h('span', { class: 'ic-cell' }, icon('lock')),
    h('div', { class: 'gt' }, h('div', { class: 't' }, 'Password'), h('div', { class: 'muted small-text' }, 'Changed ' + fmtTime(acct.password_at))),
    h('button', { class: 'btn small', onclick: () => passwordSheet(route) }, 'Change'))));

  // --- devices ---
  c.append(h('h2', {}, 'Where you’re signed in'));
  const dev = h('div', { class: 'group' });
  for (const s of sessions) {
    dev.append(h('div', { class: 'group-row' }, h('span', { class: 'ic-cell' }, icon(/iPhone|Android/.test(s.agent) ? 'phone' : 'devices')),
      h('div', { class: 'gt' }, h('div', { class: 't' }, describeAgent(s.agent), s.current ? [' ', pill('This device', 'ok')] : null),
        h('div', { class: 'muted small-text' }, `${METHOD[s.method] || s.method} · ${s.ip} · active ${fmtTime(s.last_seen)}`)),
      s.current ? null : h('button', { class: 'btn small danger', onclick: async () => { await attempt(() => api('DELETE', `/account/sessions/${s.id}`), 'Signed out'); route(); } }, 'Sign out')));
  }
  c.append(dev);
  if (sessions.length > 1) {
    c.append(h('div', { class: 'row mt' }, h('button', { class: 'btn danger', onclick: async () => {
      if (await confirmBox('Sign out everywhere except this device?', 'Sign out')) { await attempt(() => api('POST', '/account/sessions/revoke-others', {}), 'Other devices signed out'); route(); }
    } }, 'Sign out of all other devices')));
  }

  // --- people ---
  c.append(h('div', { class: 'page-head mt' }, h('div', { class: 'titles' }, h('h2', {}, 'People')),
    h('button', { class: 'btn primary small', onclick: () => addPerson(route) }, icon('plus'), 'Add person')));
  const ppl = h('div', { class: 'group' });
  for (const u of users) {
    ppl.append(h('div', { class: 'group-row' }, avatar(u.name || u.username),
      h('div', { class: 'gt' }, h('div', { class: 't' }, u.name || u.username, u.you ? h('span', { class: 'muted' }, ' (you)') : null),
        h('div', { class: 'muted small-text' }, '@' + u.username + ' · ' + (u.last_login ? 'last signed in ' + fmtTime(u.last_login) : 'never signed in')),
        u.invite_pending ? h('div', { class: 'chips mt-xs' }, pill('Invite pending', 'warn')) : null),
      h('button', { class: 'btn small', title: 'Create a link they can use to set a new password', onclick: async () => {
        const r = await attempt(() => api('POST', `/users/${u.id}/invite`, {}));
        await showLink(u.name || u.username, r.invite_url, false); route();
      } }, u.password ? 'Reset link' : 'New link'),
      u.you ? null : h('button', { class: 'btn small danger', onclick: async () => {
        if (await confirmBox(`Remove ${u.name || u.username}? They’ll be signed out everywhere.`, 'Remove')) { await attempt(() => api('DELETE', `/users/${u.id}`), 'Removed'); route(); }
      } }, 'Remove')));
  }
  c.append(ppl);
  c.append(h('p', { class: 'muted small-text' }, 'Everyone listed here is an administrator with full access.'));

  // --- install ---
  if (!isStandalone()) c.append(installCard());
}

async function passwordSheet(route) {
  const f = form([{ key: 'current', label: 'Current password', type: 'secret' }, { key: 'new', label: 'New password (12+ characters)', type: 'secret' }]);
  const r = await modal('Change password', f.el, { onSave: () => api('POST', '/password', f.values()) });
  if (r) { setCSRF(r.csrf); toast('Password changed; your other devices were signed out'); route(); }
}

async function addPerson(route) {
  const f = form([{ key: 'name', label: 'Name', placeholder: 'Sam' }, { key: 'username', label: 'Username', placeholder: 'sam', hint: '3–32 lowercase letters, digits, dot, dash or underscore.' }]);
  const r = await modal('Add person', h('div', { class: 'form' }, f.el, h('p', { class: 'muted small-text' }, 'You’ll get a one-time link (valid 3 days). They open it on their phone or computer at home and choose a password.')),
    { saveLabel: 'Create', onSave: () => api('POST', '/users', f.values()) });
  if (r) { await showLink(f.values().name || f.values().username, r.invite_url, true); route(); }
}

async function showLink(who, url, isNew) {
  const box = h('input', { type: 'text', value: url, readonly: true, 'aria-label': 'Sign-in link' });
  const copy = h('button', { class: 'btn', type: 'button', onclick: async () => {
    try { await navigator.clipboard.writeText(url); toast('Copied'); } catch { box.select(); }
  } }, 'Copy');
  const share = navigator.share ? h('button', { class: 'btn', type: 'button', onclick: () => navigator.share({ title: 'SipDeck', text: 'Your SipDeck sign-in link', url }).catch(() => {}) }, icon('share'), 'Share') : null;
  await modal(isNew ? `${who} was added` : `Sign-in link for ${who}`, h('div', { class: 'form' },
    h('p', {}, 'Send this link to ', h('b', {}, who), ' privately (e.g. iMessage). It works once, on your home network, and expires in 3 days.'),
    h('div', { class: 'secret' }, box, copy, share),
    h('p', { class: 'muted small-text' }, 'Anyone with this link can set a password for this account, so don’t post it publicly.')));
}

// ---------------- Home Screen app ----------------

export const isStandalone = () => window.matchMedia('(display-mode: standalone)').matches || navigator.standalone === true;
export const isIOS = () => /iPhone|iPad|iPod/.test(navigator.userAgent) || (/Macintosh/.test(navigator.userAgent) && navigator.maxTouchPoints > 1);

let installEvent = null;
window.addEventListener('beforeinstallprompt', (e) => { e.preventDefault(); installEvent = e; });

export function installCard() {
  if (installEvent) {
    return h('div', { class: 'card install mt' }, h('img', { src: '/icons/icon-192.png', alt: '', class: 'app-ic' }),
      h('div', { class: 'gt' }, h('h3', {}, 'Install SipDeck'), h('div', { class: 'muted small-text' }, 'Open it like an app, full screen, from your home screen.')),
      h('button', { class: 'btn primary', onclick: async () => { installEvent.prompt(); await installEvent.userChoice; installEvent = null; } }, 'Install'));
  }
  return h('div', { class: 'card install mt' }, h('img', { src: '/icons/icon-192.png', alt: '', class: 'app-ic' }),
    h('div', { class: 'gt' }, h('h3', {}, 'Put SipDeck on your iPhone'),
      h('ol', { class: 'steps small-text' }, h('li', {}, 'Open this page in Safari.'), h('li', {}, 'Tap ', icon('share', 'inline'), ' Share.'),
        h('li', {}, 'Choose ', h('b', {}, 'Add to Home Screen'), '.'), h('li', {}, 'Open SipDeck from your home screen and sign in with Face ID.'))));
}

// A one-time hint at the bottom of the screen on iPhone Safari.
export function installHint() {
  if (!isIOS() || isStandalone() || localStorage.getItem('sipdeck-install-hint') === 'no') return null;
  const el = h('div', { class: 'install-hint', role: 'note' }, h('img', { src: '/icons/icon-192.png', alt: '', class: 'app-ic sm' }),
    h('div', { class: 'gt' }, h('b', {}, 'Install SipDeck: '), 'tap ', icon('share', 'inline'), ' then “Add to Home Screen”.'),
    h('button', { class: 'btn icon plain', 'aria-label': 'Dismiss', onclick: () => { localStorage.setItem('sipdeck-install-hint', 'no'); el.remove(); } }, '✕'));
  return el;
}

// ---------------- invite screen (before sign-in) ----------------

export async function inviteScreen(app, token, onSignedIn) {
  const card = h('div', { class: 'card' });
  app.replaceChildren(h('div', { class: 'login' }, card));
  const brandEl = h('div', { class: 'brand' }, h('span', { class: 'brand-mark' }, icon('phone')), 'SipDeck');
  let info;
  try { info = await api('POST', '/invite/check', { token }, { allow401: true }); } catch (e) {
    card.append(brandEl, h('h1', {}, 'This link doesn’t work'), h('p', { class: 'err' }, e.message), h('a', { class: 'btn wide', href: '/#/' }, 'Go to sign in'));
    return;
  }
  const err = h('div', { class: 'err', hidden: true });
  const done = (r) => { setCSRF(r.csrf); history.replaceState(null, '', '/#/accounts'); onSignedIn(r); };
  const parts = [brandEl, h('h1', {}, `Welcome${info.name ? ', ' + info.name : ''}!`),
    h('p', { class: 'muted center' }, info.has_password ? `Choose a new password for @${info.username}.` : `Choose a password for @${info.username}.`), err];
  const pw = h('input', { type: 'password', autocomplete: 'new-password', placeholder: 'New password (12+ characters)', 'aria-label': 'New password' });
  const user = h('input', { type: 'text', autocomplete: 'username', value: info.username, hidden: true, readonly: true });
  const save = h('button', { class: 'btn primary wide', type: 'submit' }, 'Save password');
  parts.push(h('form', { class: 'form', onsubmit: (e) => {
    e.preventDefault();
    busy(save, async () => {
      err.hidden = true;
      try { done(await api('POST', '/invite/password', { token, password: pw.value }, { allow401: true })); } catch (ex) { err.textContent = ex.message; err.hidden = false; }
    });
  } }, user, pw, save));
  card.append(...parts);
}

export { clear };
