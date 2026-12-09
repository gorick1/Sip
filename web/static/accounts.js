// Accounts: your profile and sign-in methods (password, passkeys, Google,
// Apple), signed-in devices, the people who can manage SipDeck, and the
// sign-in settings. Also the "Confirm it's you" sheet and invite screen.
import { h, clear, api, toast, attempt, modal, confirmBox, fmtTime, pill, form, icon, tile, brand, busy, setCSRF } from './ui.js';
import { passkeySupported, createPasskey, getPasskey, passkeyError, deviceName, describeAgent } from './webauthn.js';

const PROVIDERS = { google: 'Google', apple: 'Apple' };
const METHOD = { password: 'Password', passkey: 'Passkey', google: 'Google', apple: 'Apple', invite: 'Invite link' };

export const OAUTH_ERRORS = {
  not_linked: 'That account isn’t linked to anyone in SipDeck yet. Sign in another way, then link it under Accounts.',
  blocked: 'Sign-in has to start from SipDeck itself.',
  not_configured: 'That sign-in option isn’t set up yet (Accounts → Sign-in settings).',
  host: 'Open SipDeck at its web address to use this sign-in option.',
  locked: 'Too many failed attempts. Try again in a few minutes.',
  provider_unreachable: 'Couldn’t reach Google/Apple. Check that SipDeck can reach the Internet.',
  expired: 'That sign-in took too long or finished in a different browser. Please try again.',
  cancelled: 'Sign-in was cancelled.',
  exchange: 'Google/Apple rejected the sign-in. Check the client ID and secret in Sign-in settings.',
  token: 'The sign-in response couldn’t be verified.',
  session: 'Your session ended. Please sign in again.',
  reauth: 'Please confirm it’s you first, then link the account again.',
  in_use: 'That account is already linked to someone else in SipDeck.',
  link_failed: 'Linking failed; see the SipDeck log.',
  mismatch: 'That isn’t the account linked to you.',
  busy: 'SipDeck is busy; try again in a moment.',
  provider: 'Unknown sign-in provider.',
};
export const OAUTH_OK = { linked: 'Account linked — you can now sign in with it.', confirmed: 'Thanks — confirmed.' };

// Read ?e= / ?ok= from the hash once, then tidy the URL.
export function takeHashMessage() {
  const m = location.hash.match(/\?(e|ok)=([a-z_]+)/);
  if (!m) return null;
  history.replaceState(null, '', location.pathname + location.hash.replace(/\?.*$/, ''));
  return m[1] === 'e' ? { bad: true, text: OAUTH_ERRORS[m[2]] || 'Sign-in failed.' } : { bad: false, text: OAUTH_OK[m[2]] || 'Done.' };
}

export const oauthHref = (p, mode = 'login') => `/api/oauth/${p}/start${mode === 'login' ? '' : '?mode=' + mode}`;

export function providerButton(p, label, mode) {
  return h('a', { class: 'btn provider ' + p, href: oauthHref(p, mode) }, brand(p), label || `Continue with ${PROVIDERS[p]}`);
}

export const initial = (s) => (s || '?').trim().slice(0, 1).toUpperCase();
const avatar = (s, big) => h('span', { class: 'avatar' + (big ? ' xl' : '') }, initial(s));

// ---------------- confirm it's you ----------------

export async function reauthSheet() {
  let acct;
  try { acct = await api('GET', '/account'); } catch { return false; }
  const err = h('div', { class: 'err', hidden: true });
  const opts = [];
  let ctrl;
  if (acct.passkeys.length && acct.available.passkey && passkeySupported()) {
    const b = h('button', { class: 'btn primary big wide', type: 'button' }, icon('faceid'), 'Use passkey');
    b.onclick = () => busy(b, async () => {
      err.hidden = true;
      try {
        const begin = await api('POST', '/reauth/passkey/begin', {});
        const cred = await getPasskey(begin.options);
        await api('POST', '/reauth/passkey/finish', { ceremony: begin.ceremony, credential: cred });
        ctrl.close(true);
      } catch (e) { const m = passkeyError(e); if (m) { err.textContent = m; err.hidden = false; } }
    });
    opts.push(b);
  }
  for (const id of acct.identities) {
    if (acct.available[id.provider]) opts.push(providerButton(id.provider, `Confirm with ${PROVIDERS[id.provider]}`, 'reauth'));
  }
  let pw = null;
  if (acct.has_password) {
    pw = h('input', { type: 'password', autocomplete: 'current-password', placeholder: 'Your password', 'aria-label': 'Password' });
    if (opts.length) opts.push(h('div', { class: 'or' }, 'or'));
    opts.push(pw);
  }
  if (!opts.length) opts.push(h('p', { class: 'muted' }, 'Open SipDeck at its web address to confirm with your passkey or linked account.'));
  return !!(await modal('Confirm it’s you', h('div', { class: 'form' }, h('p', { class: 'muted' }, 'This change affects how people sign in, so SipDeck needs to check it’s really you.'), err, opts), {
    saveLabel: 'Confirm', init: (c) => { ctrl = c; if (!pw) c.save.hidden = true; },
    onSave: pw ? async () => { await api('POST', '/reauth', { password: pw.value }); return true; } : undefined,
  }));
}

// ---------------- the page ----------------

export async function accountsPage(c, { header, route }) {
  const [acct, sessions, users, settings] = await Promise.all([api('GET', '/account'), api('GET', '/account/sessions'), api('GET', '/users'), api('GET', '/auth/settings')]);
  header(c, 'Accounts', 'Who can manage SipDeck, and how they sign in.');

  // --- profile ---
  const nameIn = h('input', { type: 'text', value: acct.name || '', placeholder: 'Your name', maxlength: 60, 'aria-label': 'Your name' });
  c.append(h('div', { class: 'card profile' }, avatar(acct.name || acct.username, true),
    h('div', { class: 'who' }, h('div', { class: 'big' }, acct.name || acct.username), h('div', { class: 'muted' }, '@' + acct.username + ' · Administrator')),
    h('form', { class: 'row', onsubmit: (e) => { e.preventDefault(); attempt(() => api('PUT', '/account', { name: nameIn.value }), 'Saved').then(route); } },
      nameIn, h('button', { class: 'btn', type: 'submit' }, 'Save'))));

  // --- sign-in methods ---
  c.append(h('h2', {}, 'Sign-in & security'));
  const list = h('div', { class: 'group' });
  c.append(list);

  // Passkeys
  const pkAvail = acct.available.passkey && passkeySupported();
  list.append(h('div', { class: 'group-head' }, tile('faceid', 'green'), h('div', { class: 'gt' }, h('div', { class: 't' }, 'Passkeys'),
    h('div', { class: 'muted small-text' }, 'Sign in with Face ID, Touch ID or your device PIN. Nothing to type, nothing to steal.')),
  h('button', { class: 'btn primary small', disabled: !pkAvail, onclick: (e) => addPasskey(e.currentTarget, route) }, icon('plus'), 'Add')));
  if (!pkAvail) {
    list.append(h('div', { class: 'group-row note-row' }, acct.public_url
      ? ['Passkeys only work at ', h('a', { href: acct.public_url + '/#/accounts' }, acct.public_url), '.']
      : 'To use passkeys, give SipDeck a web address with a trusted certificate in Sign-in settings below.'));
  }
  for (const p of acct.passkeys) {
    list.append(h('div', { class: 'group-row' }, h('span', { class: 'ic-cell' }, icon('key')),
      h('div', { class: 'gt' }, h('div', { class: 't' }, p.name), h('div', { class: 'muted small-text' },
        (p.synced ? 'Synced (e.g. iCloud Keychain)' : 'This device only') + ' · ' + (p.last_used ? 'last used ' + fmtTime(p.last_used) : 'added ' + fmtTime(p.created_at)))),
      h('button', { class: 'btn small', onclick: async () => {
        const f = form([{ key: 'name', label: 'Name' }], { name: p.name });
        if (await modal('Rename passkey', f.el, { onSave: () => api('PUT', `/account/passkeys/${p.id}`, f.values()) })) route();
      } }, 'Rename'),
      h('button', { class: 'btn small danger', onclick: async () => {
        if (await confirmBox(`Remove the passkey “${p.name}”? That device will no longer sign in with it.`, 'Remove')) { await attempt(() => api('DELETE', `/account/passkeys/${p.id}`), 'Passkey removed'); route(); }
      } }, 'Remove')));
  }

  // Password
  list.append(h('div', { class: 'group-row' }, h('span', { class: 'ic-cell' }, icon('lock')),
    h('div', { class: 'gt' }, h('div', { class: 't' }, 'Password'), h('div', { class: 'muted small-text' }, acct.has_password ? 'Changed ' + fmtTime(acct.password_at) : 'Not set — you sign in with a passkey or linked account')),
    h('button', { class: 'btn small', onclick: () => passwordSheet(acct, route) }, acct.has_password ? 'Change' : 'Set'),
    acct.has_password && (acct.passkeys.length || acct.identities.length) ? h('button', { class: 'btn small danger', onclick: async () => {
      if (await confirmBox('Remove your password? You’ll sign in with your passkey or linked account only.', 'Remove')) { await attempt(() => api('DELETE', '/account/password'), 'Password removed'); route(); }
    } }, 'Remove') : null));

  // Linked accounts
  for (const p of ['google', 'apple']) {
    const linked = acct.identities.find((i) => i.provider === p);
    const configured = acct.configured[p];
    list.append(h('div', { class: 'group-row' }, h('span', { class: 'ic-cell' }, brand(p)),
      h('div', { class: 'gt' }, h('div', { class: 't' }, PROVIDERS[p]), h('div', { class: 'muted small-text' },
        linked ? `Linked${linked.email ? ' as ' + linked.email : ''} · ${fmtTime(linked.linked_at)}` : configured ? 'Not linked' : 'Not set up yet — see Sign-in settings')),
      linked ? h('button', { class: 'btn small danger', onclick: async () => {
        if (await confirmBox(`Unlink ${PROVIDERS[p]}? You won’t be able to sign in with it any more.`, 'Unlink')) { await attempt(() => api('DELETE', `/account/identities/${p}`), 'Unlinked'); route(); }
      } }, 'Unlink')
        : acct.available[p] ? h('button', { class: 'btn small', onclick: async () => {
          // Linking needs a recent sign-in; confirm first so the trip to
          // Google/Apple doesn't bounce back with "confirm it's you".
          if (!acct.recent && !(await reauthSheet())) return;
          location.href = oauthHref(p, 'link');
        } }, 'Link') : null));
  }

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
    const badges = [u.passkeys ? pill(`${u.passkeys} passkey${u.passkeys > 1 ? 's' : ''}`, 'ok') : null, u.password ? pill('Password') : null,
      ...u.linked.map((p) => pill(PROVIDERS[p])), u.invite_pending ? pill('Invite pending', 'warn') : null];
    ppl.append(h('div', { class: 'group-row' }, avatar(u.name || u.username),
      h('div', { class: 'gt' }, h('div', { class: 't' }, u.name || u.username, u.you ? h('span', { class: 'muted' }, ' (you)') : null),
        h('div', { class: 'muted small-text' }, '@' + u.username + ' · ' + (u.last_login ? 'last signed in ' + fmtTime(u.last_login) : 'never signed in')),
        h('div', { class: 'chips mt-xs' }, badges)),
      h('button', { class: 'btn small', title: 'Create a link they can use to set a password or passkey', onclick: async () => {
        const r = await attempt(() => api('POST', `/users/${u.id}/invite`, {}));
        await showLink(u.name || u.username, r.invite_url, false); route();
      } }, 'Sign-in link'),
      u.you ? null : h('button', { class: 'btn small danger', onclick: async () => {
        if (await confirmBox(`Remove ${u.name || u.username}? They’ll be signed out everywhere.`, 'Remove')) { await attempt(() => api('DELETE', `/users/${u.id}`), 'Removed'); route(); }
      } }, 'Remove')));
  }
  c.append(ppl);
  c.append(h('p', { class: 'muted small-text' }, 'Everyone listed here is an administrator with full access.'));

  // --- install ---
  if (!isStandalone()) c.append(installCard());

  // --- sign-in settings ---
  c.append(h('h2', {}, 'Sign-in settings'));
  c.append(settingsCard(settings, route));
}

async function addPasskey(btn, route) {
  await busy(btn, async () => {
    try {
      const begin = await api('POST', '/account/passkeys/begin', {});
      const cred = await createPasskey(begin.options);
      await api('POST', '/account/passkeys/finish', { ceremony: begin.ceremony, name: deviceName(), credential: cred });
      toast('Passkey added — next time, just use Face ID / Touch ID');
      route();
    } catch (e) { const m = passkeyError(e); if (m) toast(m, true); }
  });
}

async function passwordSheet(acct, route) {
  const specs = acct.has_password
    ? [{ key: 'current', label: 'Current password', type: 'secret' }, { key: 'new', label: 'New password (12+ characters)', type: 'secret' }]
    : [{ key: 'new', label: 'New password (12+ characters)', type: 'secret' }];
  const f = form(specs);
  const r = await modal(acct.has_password ? 'Change password' : 'Set a password', f.el, { onSave: () => api('POST', '/password', f.values()) });
  if (r) { setCSRF(r.csrf); toast('Password saved; your other devices were signed out'); route(); }
}

async function addPerson(route) {
  const f = form([{ key: 'name', label: 'Name', placeholder: 'Sam' }, { key: 'username', label: 'Username', placeholder: 'sam', hint: '3–32 lowercase letters, digits, dot, dash or underscore.' }]);
  const r = await modal('Add person', h('div', { class: 'form' }, f.el, h('p', { class: 'muted small-text' }, 'You’ll get a one-time link (valid 3 days). They open it on their phone to set up Face ID or a password.')),
    { saveLabel: 'Create', onSave: () => api('POST', '/users', f.values()) });
  if (r) { await showLink(f.values().name || f.values().username, r.invite_url, true); route(); }
}

async function showLink(who, url, isNew) {
  const box = h('input', { type: 'text', value: url, readonly: true, 'aria-label': 'Sign-in link' });
  const copy = h('button', { class: 'btn', type: 'button', onclick: async () => {
    try { await navigator.clipboard.writeText(url); toast('Copied'); } catch { box.select(); }
  } }, 'Copy');
  const share = navigator.share ? h('button', { class: 'btn', type: 'button', onclick: () => navigator.share({ title: 'SipDeck', text: `Your SipDeck sign-in link`, url }).catch(() => {}) }, icon('share'), 'Share') : null;
  await modal(isNew ? `${who} was added` : `Sign-in link for ${who}`, h('div', { class: 'form' },
    h('p', {}, 'Send this link to ', h('b', {}, who), ' privately (e.g. iMessage). It works once and expires in 3 days.'),
    h('div', { class: 'secret' }, box, copy, share),
    h('p', { class: 'muted small-text' }, 'Anyone with this link can set up access, so don’t post it publicly.')));
}

function settingsCard(s, route) {
  const f = form([
    { key: 'public_url', label: 'SipDeck web address', placeholder: 'https://sipdeck.example.com:8443',
      hint: 'Needed for passkeys and Google/Apple. Must be a host name (not an IP) with a trusted certificate — e.g. a Tailscale name with `tailscale cert`, or your own domain.' },
    { key: 'google_client_id', label: 'Google client ID', placeholder: '1234-abc.apps.googleusercontent.com', half: true },
    { key: 'google_client_secret', label: 'Google client secret', type: 'secret', half: true },
    { key: 'apple_services_id', label: 'Apple Services ID', placeholder: 'com.example.sipdeck', half: true },
    { key: 'apple_team_id', label: 'Apple Team ID', placeholder: 'ABCDE12345', half: true },
    { key: 'apple_key_id', label: 'Apple Key ID', placeholder: 'KEY1234567', half: true },
    { key: 'apple_private_key', label: 'Apple private key (.p8 contents)', type: 'secret', half: true, placeholder: '-----BEGIN PRIVATE KEY-----…' },
  ], s);
  const here = s.current_origin;
  const tips = h('div', { class: 'form' },
    !s.host_ok ? h('div', { class: 'note' }, 'You’re using SipDeck at ', h('b', {}, here), '. ',
      /^https:\/\/\d|\[/.test(here) ? 'That’s an IP address, which passkeys and Google/Apple don’t accept.' : h('button', { class: 'btn small', type: 'button', onclick: () => { f.el.querySelector('input').value = here; } }, 'Use this address')) : null,
    s.google_redirect ? h('div', { class: 'small-text' }, h('b', {}, 'Google: '), 'in Google Cloud Console → APIs & Services → Credentials, create an OAuth client (Web application) with this redirect URI: ', h('code', {}, s.google_redirect)) : null,
    s.apple_redirect ? h('div', { class: 'small-text' }, h('b', {}, 'Apple: '), 'in Certificates, Identifiers & Profiles create a Services ID with Sign in with Apple, add your domain and this return URL: ', h('code', {}, s.apple_redirect),
      '. Then create a key with Sign in with Apple enabled and paste the .p8 file here.') : null);
  return h('div', { class: 'card' }, f.el, h('div', { class: 'mt' }, tips),
    h('div', { class: 'row mt' }, h('button', { class: 'btn primary', onclick: (e) => busy(e.currentTarget, async () => {
      await attempt(() => api('PUT', '/auth/settings', f.values()), 'Sign-in settings saved'); route();
    }) }, 'Save')));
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
    h('p', { class: 'muted center' }, info.has_password ? 'Set up a new way to sign in to SipDeck.' : `Set up how you’ll sign in as @${info.username}.`), err];
  if (info.passkey && passkeySupported()) {
    const b = h('button', { class: 'btn primary big wide', type: 'button' }, icon('faceid'), 'Use Face ID / passkey');
    b.onclick = () => busy(b, async () => {
      err.hidden = true;
      try {
        const begin = await api('POST', '/invite/passkey/begin', { token }, { allow401: true });
        const cred = await createPasskey(begin.options);
        done(await api('POST', '/invite/passkey/finish', { ceremony: begin.ceremony, token, name: deviceName(), credential: cred }, { allow401: true }));
      } catch (e) { const m = passkeyError(e); if (m) { err.textContent = m; err.hidden = false; } }
    });
    parts.push(b, h('p', { class: 'muted small-text center' }, 'Recommended. Your phone’s Face ID or Touch ID becomes your key — no password to remember.'), h('div', { class: 'or' }, 'or choose a password'));
  }
  const pw = h('input', { type: 'password', autocomplete: 'new-password', placeholder: 'New password (12+ characters)', 'aria-label': 'New password' });
  const user = h('input', { type: 'text', autocomplete: 'username', value: info.username, hidden: true, readonly: true });
  const save = h('button', { class: 'btn wide', type: 'submit' }, 'Save password');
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
