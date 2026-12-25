// Security: addresses blocked for failed SIP sign-in.
import { h, clear, api, toast, attempt, modal, pill, table, icon, fmtTime, form, busy, confirmBox, drawer } from './ui.js';

const quiet = (pr) => pr.catch(() => null);
const EVENTS = { ChallengeResponseFailed: 'Wrong password', InvalidAccountID: 'Unknown account', InvalidPassword: 'Wrong password' };
const until = (b) => b.until ? fmtTime(b.until) : 'Until removed';

export async function securityPage(c, { header }) {
  header(c, 'Security', 'Stop browser warnings, and keep strangers off your phone system.');
  const tlsBox = h('div', { id: 'tls-card' });
  const ssoBox = h('div', { id: 'sso-card' });
  const box = h('div', { id: 'sip-guard' });
  c.append(tlsBox, ssoBox, box);
  quiet(api('GET', '/sso')).then((v) => v && drawSSO(ssoBox, v));
  quiet(api('GET', '/tls')).then((t) => t && drawTLS(tlsBox, t));
  const open = new Set();
  const draw = (v) => {
    clear(box);
    const s = v.settings;
    const n = v.blocks.length;
    box.append(h('h2', {}, 'Password guessing'));
    if (v.reload_error) box.append(h('div', { class: 'note warn mb' }, v.reload_error));
    if (!s.enabled) {
      box.append(h('div', { class: 'note warn mb row' }, h('div', { class: 'grow' }, h('b', {}, 'Automatic blocking is off. '), 'Anyone who can reach your phone system can keep guessing.'),
        h('button', { class: 'btn small primary', type: 'button', onclick: (e) => busy(e.currentTarget, async () => { const r = await quiet(attempt(() => api('PUT', '/security/sip/settings', { ...s, enabled: true }), 'Blocking is on')); if (r) draw(r); }) }, 'Turn on')));
    } else {
      box.append(h('p', { class: 'guard-line' }, `SipDeck blocks an address after ${s.max_failures} wrong phone passwords. `, n ? `${n} ${n === 1 ? 'address is' : 'addresses are'} blocked now.` : 'Nothing is blocked.'));
    }
    if (n) box.append(table([
      { label: 'Address', get: (b) => h('code', {}, b.prefix.replace(/\/(32|128)$/, '')) },
      { label: 'Why', get: (b) => b.reason === 'auto' ? [pill('Automatic', 'bad'), h('div', { class: 'muted small-text' }, `${b.failures} failed sign-ins${b.account ? ' as ' + b.account : ''}`)] : [pill('By hand'), b.note ? h('div', { class: 'muted small-text' }, b.note) : null] },
      { label: 'Since', get: (b) => fmtTime(b.at) },
      { label: 'Until', get: until },
      { label: '', class: 'actions', get: (b) => h('button', { class: 'btn small', type: 'button', onclick: async () => {
        if (!await confirmBox(`Unblock ${b.prefix.replace(/\/(32|128)$/, '')}?`, 'Unblock')) return;
        const r = await quiet(attempt(() => api('DELETE', '/security/sip/blocks?prefix=' + encodeURIComponent(b.prefix)), 'Unblocked'));
        if (r) draw(r);
      } }, 'Unblock') },
    ], v.blocks));
    box.append(h('div', { class: 'row mt' }, h('button', { class: 'btn', type: 'button', onclick: () => addBlock(v, draw) }, icon('ban'), 'Block an address')));

    // Folded away; stays open across a save.
    const fold = (id, title, sub, ...body) => { const d = drawer(title, sub, ...body); d.id = id; d.open = open.has(id); d.addEventListener('toggle', () => (d.open ? open.add(id) : open.delete(id))); return d; };
    box.append(fold('sip-failures', 'Failed sign-ins', v.recent.length ? `${Math.min(v.recent.length, 50)} recent` : 'None since SipDeck started', v.recent.length ? table([
      { label: 'When', get: (f) => fmtTime(f.time) },
      { label: 'Address', get: (f) => h('code', {}, f.ip) },
      { label: 'Account', get: (f) => f.account || h('span', { class: 'muted' }, '—') },
      { label: 'What', get: (f) => [EVENTS[f.event] || f.event, f.blocked ? [' ', pill('Blocked', 'bad')] : null, f.trusted ? [' ', pill('Trusted')] : null] },
    ], v.recent.slice(0, 50)) : h('p', { class: 'muted' }, 'A phone with a wrong password, or a stranger trying one, shows up here.')));

    const f = form([
      { key: 'enabled', label: 'Block addresses that keep failing', type: 'checkbox' },
      { key: 'max_failures', label: 'Failed sign-ins before blocking', type: 'number', min: 2, max: 100, half: true },
      { key: 'window_minutes', label: 'Within (minutes)', type: 'number', min: 1, max: 1440, half: true },
      { key: 'block_minutes', label: 'Block for (minutes)', type: 'number', min: 1, max: 10080, half: true, hint: 'Each repeat within a week is blocked 4× longer, up to 7 days.' },
      { key: 'trust_lan', label: 'Never block my local network', type: 'checkbox', hint: 'Addresses like 192.168.x.x. A phone with a wrong password on your LAN keeps working elsewhere instead of locking itself out.' },
      { key: 'trusted', label: 'Never block these addresses', type: 'list', placeholder: 'e.g. your SIP provider: 203.0.113.0/24', hint: `Your address right now is ${v.your_ip}.` },
    ], s);
    box.append(fold('sip-settings', 'Blocking settings', 'When to block, and who never to block', f.el, h('div', { class: 'row mt' }, h('button', { class: 'btn primary', type: 'button', onclick: (e) => busy(e.currentTarget, async () => {
      const r = await quiet(attempt(() => api('PUT', '/security/sip/settings', f.values()), 'Saved'));
      if (r) draw(r);
    }) }, 'Save'))));
  };
  draw(await api('GET', '/security/sip'));
}

// The owner's own login system (Pocket ID, Authentik…).
function drawSSO(box, v) {
  clear(box);
  const s = v.settings;
  const name = s.name || 'Pocket ID';
  box.append(h('h2', {}, 'Sign in with your own login system'));
  if (v.problem) { box.append(h('div', { class: 'card' }, h('p', { class: 'muted' }, v.problem))); return; }
  box.append(h('p', { class: 'guard-line' }, v.on ? `People can sign in with ${name} once they connect it under Accounts. ${v.connected === 1 ? '1 account is' : v.connected + ' accounts are'} connected. Passwords keep working.`
    : 'Use Pocket ID, Authentik or another OpenID Connect login instead of typing a password.'));
  const cb = h('input', { type: 'text', value: v.callback, readonly: true, 'aria-label': 'Callback address' });
  const copy = h('button', { class: 'btn', type: 'button', onclick: async () => { try { await navigator.clipboard.writeText(v.callback); toast('Copied'); } catch { cb.select(); } } }, 'Copy');
  const f = form([
    { key: 'name', label: 'Name on the sign-in button', placeholder: 'Pocket ID', half: true },
    { key: 'issuer', label: 'Address', placeholder: 'https://id.example.com', half: true },
    { key: 'client_id', label: 'Client ID', half: true },
    { key: 'client_secret', label: 'Client secret', type: 'secret', half: true, hint: 'Leave empty only if you made a public client.' },
  ], { ...s, name });
  const save = (e) => busy(e.currentTarget, async () => {
    const r = await quiet(attempt(() => api('PUT', '/sso', f.values())));
    if (!r) return;
    toast(r.note || 'Saved. Now connect your own login under Accounts.');
    drawSSO(box, r);
  });
  const test = (e) => busy(e.currentTarget, async () => {
    const r = await quiet(attempt(() => api('POST', '/sso/test', f.values())));
    if (r) toast(r.note || 'It works: the address, client ID and secret are right.');
  });
  const d = drawer(v.on ? 'Login system settings' : 'Set it up', v.on ? s.issuer : 'Takes about two minutes',
    h('ol', { class: 'steps' }, h('li', {}, 'In your login system, add an app (Pocket ID: OIDC Clients → Add) with this callback address:'),
      h('li', {}, 'Copy the client ID and secret it gives you into the boxes below.')),
    h('div', { class: 'secret mt' }, cb, copy),
    h('p', { class: 'muted small-text' }, 'It has to match the address you open SipDeck with. If you use more than one, add a callback for each.'),
    f.el, h('div', { class: 'row mt' }, h('button', { class: 'btn primary', type: 'button', onclick: save }, 'Save'), h('button', { class: 'btn', type: 'button', onclick: test }, 'Test'),
      v.on ? h('a', { class: 'btn', href: '#/accounts' }, 'Connect my login') : null,
      v.on ? h('button', { class: 'btn danger', type: 'button', onclick: async () => {
        if (!await confirmBox(`Turn off ${name}? Everyone signs in with their password again.`, 'Turn off')) return;
        const r = await quiet(attempt(() => api('DELETE', '/sso'), 'Turned off'));
        if (r) drawSSO(box, r);
      } }, 'Turn off') : null));
  d.id = 'sso-settings';
  box.append(d);
}

// Trusted HTTPS: SipDeck's own certificate authority, trusted once per device.
const STEPS = [
  ['iPhone and iPad', [
    'Scan the code with the Camera, or open the profile link in Safari.',
    'Open Settings → Profile Downloaded → Install.',
    'Then Settings → General → About → Certificate Trust Settings, and turn on SipDeck.',
  ]],
  ['Mac', [
    'Download the certificate and open it. Keychain Access adds it to the System keychain.',
    'Double-click “SipDeck…”, open Trust, and set “When using this certificate” to Always Trust.',
  ]],
  ['Windows', [
    'Download the certificate and open it, then choose Install Certificate.',
    'Pick Local Machine, then “Place all certificates in the following store” → Trusted Root Certification Authorities.',
  ]],
  ['Android', [
    'Download the certificate.',
    'Settings → Security → More security settings → Encryption & credentials → Install a certificate → CA certificate.',
  ]],
  ['Linux and Firefox', [
    'Firefox: Settings → Privacy & Security → Certificates → View Certificates → Authorities → Import, and tick “Trust this CA to identify websites”.',
    'Linux: copy the file to /usr/local/share/ca-certificates/ and run sudo update-ca-certificates.',
  ]],
];

function drawTLS(box, t) {
  clear(box);
  box.append(h('h2', {}, t.mode === 'local' ? 'Trust SipDeck on this device' : 'Secure connection'));
  if (t.mode === 'proxy') {
    box.append(h('div', { class: 'card' }, h('p', { class: 'muted' }, 'SipDeck is behind your own HTTPS proxy, which looks after the certificate.')));
    return;
  }
  if (t.mode === 'custom') {
    box.append(h('div', { class: 'card' }, h('p', { class: 'muted' }, 'SipDeck is using the certificate you set with SIPDECK_TLS_CERT.')));
    return;
  }
  if (t.mode !== 'local' || !t.info) return;
  const i = t.info;
  const days = Math.round((new Date(i.cert_expires) - Date.now()) / 86400000);
  const names = [...(i.names || []), ...(i.addresses || [])];
  const here = thisDevice();
  const steps = STEPS.find((x) => x[0] === here);
  const cert = (cls) => h('a', { class: 'btn ' + cls, href: '/api/tls/ca.crt', download: 'sipdeck-ca.crt' }, icon('lock'), 'Download certificate');
  const profile = (cls) => h('a', { class: 'btn ' + cls, href: '/api/tls/ca.mobileconfig', download: 'sipdeck.mobileconfig' }, 'Get the iPhone profile');
  const main = here === STEPS[0][0] ? profile('primary') : cert('primary');
  main.id = 'tls-download';
  // On the device itself there's nothing to scan.
  const list = here === STEPS[0][0] ? ['Press the button above and allow the download.', ...steps[1].slice(1)] : steps[1];
  box.append(h('div', { class: 'card tls-card' },
    h('p', {}, 'Do this once on each phone and computer. After that, the browser stops warning that the connection isn’t private.'),
    h('div', { class: 'row' }, main),
    h('ol', { class: 'tls-here' }, list.map((x) => h('li', {}, x))),
    drawerId('tls-others', drawer('Other devices', 'iPhone code, Mac, Windows, Android, Linux',
      h('div', { class: 'tls-grid' },
        h('div', { class: 'tls-steps' }, STEPS.map(([name, l]) => h('details', {}, h('summary', {}, name), h('ol', {}, l.map((x) => h('li', {}, x))))), h('div', { class: 'row mt' }, here === STEPS[0][0] ? cert('small') : profile('small'))),
        t.profile_qr ? h('div', { class: 'tls-qr' }, h('img', { src: t.profile_qr, alt: 'Code for the iPhone profile', width: 150, height: 150 }), h('div', { class: 'muted small-text' }, 'Scan with an iPhone camera'), h('code', { class: 'small-text' }, t.profile_url)) : null))),
    drawerId('tls-details', drawer('Certificate details', `Renews by itself, good for ${days} more days`,
      h('p', { class: 'muted' }, 'SipDeck made its own certificate authority. It can only vouch for addresses on your home network, never for real websites.'),
      h('dl', { class: 'facts' },
        h('dt', {}, 'Fingerprint'), h('dd', {}, h('code', { class: 'fp', id: 'tls-fp' }, i.ca_fingerprint)),
        h('dt', {}, 'Works for'), h('dd', { id: 'tls-names', class: 'chips' }, names.map((n) => h('code', { class: 'chip' }, n))),
        h('dt', {}, 'Authority'), h('dd', {}, `${i.ca_name}, until ${fmtTime(i.ca_expires)}`)),
      h('div', { class: 'row mt' }, h('button', { class: 'btn small', type: 'button', id: 'tls-renew', onclick: (e) => busy(e.currentTarget, async () => {
        if (!await confirmBox('Make a new certificate for this box now? Devices that trust SipDeck keep working.', 'Renew')) return;
        const r = await quiet(attempt(() => api('POST', '/tls/renew'), 'New certificate made'));
        if (r) drawTLS(box, { ...t, info: r.info });
      }) }, 'Renew now'))))));
}

const drawerId = (id, d) => { d.id = id; return d; };

// Which set of steps to show first. iPads say they're Macs, but have touch.
function thisDevice() {
  const ua = navigator.userAgent;
  if (/iPhone|iPad|iPod/.test(ua) || (/Macintosh/.test(ua) && navigator.maxTouchPoints > 1)) return 'iPhone and iPad';
  if (/Android/.test(ua)) return 'Android';
  if (/Firefox\//.test(ua)) return 'Linux and Firefox';
  return /Windows/.test(ua) ? 'Windows' : /Macintosh/.test(ua) ? 'Mac' : 'Linux and Firefox';
}

function addBlock(v, draw) {
  const f = form([
    { key: 'prefix', label: 'Address or network', placeholder: '203.0.113.9 or 203.0.113.0/24' },
    { key: 'minutes', label: 'For', type: 'select', options: [['0', 'Until removed'], ['60', '1 hour'], ['1440', '1 day'], ['10080', '1 week']] },
    { key: 'note', label: 'Note', placeholder: 'optional' },
  ], { minutes: '0' });
  modal('Block an address', f.el, {
    saveLabel: 'Block',
    onSave: async () => {
      const x = f.values();
      const r = await api('POST', '/security/sip/blocks', { ...x, minutes: Number(x.minutes) });
      toast('Blocked');
      draw(r);
    },
  });
}
