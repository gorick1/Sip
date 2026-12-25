// Accounts: your profile and password, signed-in devices, the people who
// can manage SipDeck (with one-time invite links), plus the "Confirm it's
// you" sheet, the invite screen and the Home Screen install hints.
import { h, clear, api, toast, attempt, modal, confirmBox, fmtTime, pill, form, icon, busy, setCSRF } from './ui.js';

const METHOD = { password: 'Password', invite: 'Invite link', setup: 'First setup', totp: 'Password + code', recovery: 'Recovery code', sso: 'Login system' };

// ---------------- your own login system (Pocket ID…) ----------------

// What the server says when the browser comes back from the login system.
const SSO_RESULT = {
  connected: (n) => `${n} is connected. You can sign in with it from now on.`,
  denied: (n) => `The sign-in with ${n} was cancelled or refused.`,
  unknown: (n) => `That ${n} login isn’t connected to a SipDeck account. Sign in with your password, then connect it under Accounts.`,
  taken: (n) => `That ${n} login is already connected to another SipDeck account.`,
  expired: () => 'That sign-in took too long or was started in another browser. Try again.',
  failed: (n) => `Signing in with ${n} didn’t work. The Activity log has the reason.`,
  other: (n) => `That was someone else’s ${n} login.`,
  stale: (n) => `${n} didn’t ask you to sign in again. Use your password, or sign out of SipDeck and back in.`,
  ok: () => 'Confirmed.',
};

// takeSSOResult reads ?sso=… from the address and removes it.
export function takeSSOResult(name) {
  const m = location.hash.match(/[?&]sso=([a-z]+)/);
  if (!m) return null;
  history.replaceState(null, '', location.hash.replace(/[?&]sso=[a-z]+/, ''));
  const text = SSO_RESULT[m[1]];
  return text ? { text: text(name || 'your login system'), bad: m[1] !== 'connected' && m[1] !== 'ok' } : null;
}

// ssoButton starts a sign-in and leaves for the login system's page.
export function ssoButton(name, path, body, showErr, cls = 'btn wide') {
  const btn = h('button', { class: cls, type: 'button', onclick: () => busy(btn, async () => {
    showErr('');
    try { location.assign((await api('POST', path, body, { allow401: true })).url); } catch (e) { showErr(e.message); }
  }) }, icon('person'), `Sign in with ${name}`);
  return btn;
}

// The small window "Confirm it’s you" opens ends here.
export function confirmedScreen(app, name) {
  const r = takeSSOResult(name);
  app.replaceChildren(h('div', { class: 'login' }, h('div', { class: 'card' },
    h('h1', {}, r && !r.bad ? 'Confirmed' : 'Not confirmed'),
    h('p', { class: r && !r.bad ? 'muted center' : 'err' }, r && !r.bad ? 'You can close this window and go back to SipDeck.' : r?.text || SSO_RESULT.expired()),
    h('button', { class: 'btn wide', type: 'button', onclick: () => window.close() }, 'Close this window'))));
  if (r && !r.bad) window.close();
}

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
  const acct = await api('GET', '/account');
  const err = h('div', { class: 'err', hidden: true });
  let ctrl; let timer;
  // The login system opens in a small window, so nothing typed here is lost.
  const viaSSO = acct.sso_connected ? h('button', { class: 'btn wide', type: 'button', onclick: async () => {
    clearInterval(timer);
    err.hidden = true;
    const win = window.open('about:blank', '_blank', 'popup,width=480,height=720');
    try {
      if (!win) throw new Error('Your browser blocked the window. Allow pop-ups for SipDeck and try again.');
      win.location = (await api('POST', '/reauth/sso', {})).url;
      const until = Date.now() + 10 * 60000;
      timer = setInterval(async () => {
        if (Date.now() > until) return clearInterval(timer);
        try { if ((await api('GET', '/account')).recent) { clearInterval(timer); ctrl.close(true); } } catch { clearInterval(timer); }
      }, 1500);
    } catch (e) { win?.close(); err.textContent = e.message; err.hidden = false; }
  } }, icon('person'), `Confirm with ${acct.sso}`) : null;
  const usePw = acct.password || !viaSSO;
  const r = await modal('Confirm it’s you', h('div', { class: 'form' },
    h('p', { class: 'muted' }, 'This change needs to know it’s really you.'), err, viaSSO, usePw ? pw : null), {
    saveLabel: 'Confirm', init: (c) => { ctrl = c; if (!usePw) c.save.hidden = true; },
    onSave: async () => { await api('POST', '/reauth', { password: pw.value }); return true; },
  });
  clearInterval(timer);
  return !!r;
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
    h('div', { class: 'gt' }, h('div', { class: 't' }, 'Password'), h('div', { class: 'muted small-text' }, acct.password ? 'Changed ' + fmtTime(acct.password_at) : `Not set. You sign in with ${acct.sso || 'your login system'}.`)),
    h('button', { class: 'btn small', onclick: () => passwordSheet(route, !acct.password) }, acct.password ? 'Change' : 'Set'))));

  // --- the login system ---
  if (acct.sso) {
    c.append(h('div', { class: 'group', id: 'sso-group' }, h('div', { class: 'group-row' }, h('span', { class: 'ic-cell' }, icon('person')),
      h('div', { class: 'gt' }, h('div', { class: 't' }, acct.sso, ' ', acct.sso_connected ? pill('Connected', 'ok') : pill('Not connected')),
        h('div', { class: 'muted small-text' }, acct.sso_connected ? `You can sign in${acct.sso_as ? ' as ' + acct.sso_as : ''}.${acct.password ? ' Your password works too.' : ''}` : `Connect your ${acct.sso} login once, then use it to sign in.`)),
      acct.sso_connected ? h('button', { class: 'btn small danger', onclick: async () => {
        if (!await confirmBox(`Disconnect ${acct.sso}? You’ll sign in with your password.`, 'Disconnect')) return;
        await attempt(() => api('DELETE', '/account/sso'), 'Disconnected'); route();
      } }, 'Disconnect') : h('button', { class: 'btn small primary', onclick: async () => { location.assign((await attempt(() => api('POST', '/account/sso', {}))).url); } }, 'Connect'))));
  }

  // --- two-step sign-in ---
  c.append(h('div', { class: 'group', id: 'totp-group' }, h('div', { class: 'group-row' }, h('span', { class: 'ic-cell' }, icon('shield')),
    h('div', { class: 'gt' }, h('div', { class: 't' }, 'Two-step sign-in ', acct.totp ? pill('On', 'ok') : pill('Off')),
      h('div', { class: 'muted small-text' }, acct.totp ? `A code from your authenticator app is needed after your password. ${acct.recovery_left} recovery code${acct.recovery_left === 1 ? '' : 's'} left.` : 'Ask for a code from an authenticator app (iPhone Passwords, Google Authenticator, 1Password…) after your password.')),
    acct.totp ? h('div', { class: 'row' },
      h('button', { class: 'btn small', onclick: () => newRecovery(route) }, 'New recovery codes'),
      h('button', { class: 'btn small danger', onclick: () => totpOff(route) }, 'Turn off'))
      : h('button', { class: 'btn small primary', onclick: () => totpOn(route) }, 'Turn on'))));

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
        u.invite_pending || u.totp || u.sso ? h('div', { class: 'chips mt-xs' }, u.invite_pending ? pill('Invite pending', 'warn') : null, u.totp ? pill('Two-step', 'ok') : null, u.sso ? pill(acct.sso, 'ok') : null) : null),
      u.totp && !u.you ? h('button', { class: 'btn small', title: 'For a lost phone: they sign in with just their password and can set it up again', onclick: async () => {
        if (!await confirmBox(`Turn off two-step sign-in for ${u.name || u.username}? Use this if they lost their phone and their recovery codes.`, 'Turn off')) return;
        await attempt(() => api('POST', `/users/${u.id}/totp/reset`, {}), 'Two-step sign-in turned off'); route();
      } }, 'Turn off two-step') : null,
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

async function totpOn(route) {
  const st = await api('POST', '/totp/start', {});
  const code = h('input', { type: 'text', id: 'totp-setup-code', inputmode: 'numeric', autocomplete: 'one-time-code', maxlength: 6, placeholder: '123456' });
  const body = h('div', { class: 'form' },
    h('p', {}, '1. Scan this with your authenticator app. On an iPhone, the camera or Settings → Passwords can do it.'),
    h('img', { class: 'qr', src: st.qr, alt: 'QR code for your authenticator app', width: 220, height: 220 }),
    h('p', { class: 'muted small-text' }, 'Can’t scan? Enter this key by hand: ', h('code', { class: 'secret-key' }, st.secret)),
    h('div', { class: 'field' }, h('label', { for: 'totp-setup-code' }, '2. Type the 6-digit code it shows'), code));
  const r = await modal('Turn on two-step sign-in', body, { saveLabel: 'Turn on', onSave: () => api('POST', '/totp/enable', { code: code.value.trim() }) });
  if (r) { await showRecovery(r.recovery_codes, true); route(); }
}

async function showRecovery(codes, first) {
  const text = codes.join('\n');
  const copy = h('button', { class: 'btn', type: 'button', onclick: async () => { try { await navigator.clipboard.writeText(text); toast('Copied'); } catch { toast('Select the codes and copy them', true); } } }, 'Copy');
  await modal('Recovery codes', h('div', { class: 'form' },
    h('p', {}, first ? 'Two-step sign-in is on. ' : '', 'Keep these somewhere safe, like your password manager. Each one signs you in once if you lose your phone.'),
    h('ul', { class: 'recovery', id: 'recovery-codes' }, codes.map((c) => h('li', {}, h('code', {}, c)))),
    h('div', { class: 'row' }, copy),
    h('p', { class: 'muted small-text' }, 'They won’t be shown again. Making new ones replaces these.')));
}

async function askCode(title, label, action) {
  const code = h('input', { type: 'text', id: 'totp-confirm-code', inputmode: 'numeric', autocomplete: 'one-time-code', maxlength: 12 });
  return modal(title, h('div', { class: 'form' }, h('div', { class: 'field' }, h('label', { for: 'totp-confirm-code' }, 'Code from your authenticator app, or a recovery code'), code)),
    { saveLabel: label, onSave: () => action(code.value.trim()) });
}

async function totpOff(route) {
  const r = await askCode('Turn off two-step sign-in', 'Turn off', (code) => api('POST', '/totp/disable', { code }));
  if (r) { toast('Two-step sign-in is off'); route(); }
}

async function newRecovery(route) {
  const r = await askCode('New recovery codes', 'Make new codes', (code) => api('POST', '/totp/recovery', { code }));
  if (r) { await showRecovery(r.recovery_codes, false); route(); }
}

async function passwordSheet(route, first) {
  const f = form([...(first ? [] : [{ key: 'current', label: 'Current password', type: 'secret' }]), { key: 'new', label: 'New password (12+ characters)', type: 'secret' }]);
  const r = await modal(first ? 'Set a password' : 'Change password', f.el, { onSave: () => api('POST', '/password', f.values()) });
  if (r) { setCSRF(r.csrf); toast(`Password ${first ? 'set' : 'changed'}; your other devices were signed out`); route(); }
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

// A hint on the Overview in iPhone Safari, until dismissed.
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
  if (info.sso) parts.push(h('p', { class: 'muted center' }, 'or'), ssoButton(info.sso, '/invite/sso', { token }, (m) => { err.textContent = m; err.hidden = !m; }));
  card.append(...parts);
}

export { clear };
