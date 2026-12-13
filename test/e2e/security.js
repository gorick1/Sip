// Browser test for Security (SIP blocking). Run it against a FRESH test
// install (Asterisk not needed; automatic blocking is tested with Asterisk):
//   SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck SIPDECK_ASTERISK_DIR=/etc/asterisk node test/e2e/security.js
const { chromium, devices } = require('playwright');
const fs = require('fs');
const path = require('path');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const DATA = process.env.SIPDECK_DATA;
const AST = process.env.SIPDECK_ASTERISK_DIR;
const SHOTS = process.env.SIPDECK_SHOTS || ''; let fails = 0;
const check = (ok, m) => { console.log((ok ? 'PASS ' : 'FAIL ') + m); if (!ok) fails++; };
const acl = () => fs.readFileSync(path.join(AST, 'sipdeck_acl.conf'), 'utf8');

(async () => {
  const host = new globalThis.URL(URL).hostname;
  const b = await chromium.launch({ ...(process.env.HTTPS_PROXY ? { proxy: { server: process.env.HTTPS_PROXY, bypass: host } } : {}) });
  const ctx = await b.newContext({ viewport: { width: 1280, height: 900 }, ignoreHTTPSErrors: true });
  const p = await ctx.newPage(); const errs = [];
  p.on('pageerror', (e) => errs.push(e.message));
  p.on('dialog', (d) => { errs.push('unexpected dialog: ' + d.message()); d.dismiss(); });
  p.on('console', (m) => { if (m.type() === 'error' && !/service ?worker|SSL|502|503|Bad Gateway|status of 4\d\d|not connected to Asterisk/i.test(m.text())) errs.push(m.text()); });
  await p.goto(URL + '/');
  await p.getByLabel('Username').fill('garrett');
  await p.getByLabel('Password').fill('correct horse battery');
  await p.getByRole('button', { name: 'Create account' }).click();
  await p.waitForSelector('.content');
  const api = (m, path, body) => p.evaluate(async ([m, path, body]) => {
    const s = await (await fetch('/api/session')).json();
    const r = await fetch('/api' + path, { method: m, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf }, body: body ? JSON.stringify(body) : undefined });
    return { status: r.status, body: r.status === 204 ? null : await r.json().catch(() => null) };
  }, [m, path, body]);

  check(fs.existsSync(path.join(AST, 'sipdeck_acl.conf')) && !/deny/.test(acl()), 'empty block list written at start');
  const g = (await api('GET', '/security/sip')).body;
  check(g.settings.enabled && g.settings.max_failures === 5 && g.settings.window_minutes === 10 && g.settings.block_minutes === 60 && g.settings.trust_lan, 'defaults: on, 5 in 10 min, 1 hour, LAN trusted');

  await p.goto(URL + '/#/security');
  await p.getByRole('heading', { name: 'Password guessing' }).waitFor();
  check(await p.getByText(/Nothing is blocked\./).isVisible(), 'empty list');
  check(await p.getByText('None since SipDeck started').isVisible(), 'no failures yet');

  // Block by hand, with refusals shown in the sheet.
  const blockVia = async (addr, forLabel, note) => {
    await p.getByRole('button', { name: 'Block an address' }).click();
    const d = p.getByRole('dialog');
    await d.getByLabel('Address or network').fill(addr);
    if (forLabel) await d.getByLabel('For').selectOption({ label: forLabel });
    if (note) await d.getByLabel('Note').fill(note);
    await d.getByRole('button', { name: 'Block' }).click();
    return d;
  };
  let d = await blockVia('1.2.3');
  await d.locator('.err', { hasText: 'enter an address' }).waitFor();
  check(true, 'bad address refused in the sheet');
  await d.getByLabel('Address or network').fill('10.0.0.0/8');
  await d.getByRole('button', { name: 'Block' }).click();
  await d.locator('.err', { hasText: 'too large' }).waitFor();
  check(true, 'too-wide network refused');
  await d.getByLabel('Address or network').fill('127.0.0.1');
  await d.getByRole('button', { name: 'Block' }).click();
  await d.locator('.err', { hasText: "can't be blocked" }).waitFor();
  check(true, "this computer's address refused");
  await d.getByRole('button', { name: 'Cancel' }).click();

  d = await blockVia('203.0.113.9', '1 hour', '<img src=x onerror=alert(1)> scanner');
  await d.waitFor({ state: 'detached' });
  const row = p.locator('tbody tr', { hasText: '203.0.113.9' });
  await row.waitFor();
  check(await row.getByText('By hand').isVisible() && await row.getByText('<img src=x onerror=alert(1)> scanner').isVisible(), 'block listed, note shown as text');
  check(/\[sipdeck-blocked\]\ntype=acl\ndeny=203\.0\.113\.9\/32\n/.test(acl()), 'Asterisk ACL has the address');
  check((fs.statSync(path.join(DATA, 'sip-blocks.json')).mode & 0o077) === 0, 'block list saved 0600');
  await blockVia('2001:db8:5::/48', 'Until removed');
  await p.locator('tbody tr', { hasText: '2001:db8:5::/48' }).getByText('Until removed').waitFor();
  check(/deny=2001:db8:5::\/48/.test(acl()), 'IPv6 network blocked until removed');
  const inj = await api('POST', '/security/sip/blocks', { prefix: '203.0.113.10\ndeny=0.0.0.0/0', minutes: 0, note: '' });
  check(inj.status === 422 && !/0\.0\.0\.0/.test(acl()), 'line-break injection refused');

  // Unblock.
  await row.getByRole('button', { name: 'Unblock' }).click();
  await p.getByRole('dialog').getByRole('button', { name: 'Unblock' }).click();
  await row.waitFor({ state: 'detached' });
  check(!/203\.0\.113\.9/.test(acl()), 'unblocked and removed from the ACL');
  check((await api('DELETE', '/security/sip/blocks?prefix=203.0.113.9')).status === 404, 'unblocking twice -> 404');

  // Settings.
  check((await api('PUT', '/security/sip/settings', { ...g.settings, max_failures: 1 })).status === 422, 'one failure is too few');
  check((await api('PUT', '/security/sip/settings', { ...g.settings, trusted: ['not an address'] })).status === 422, 'bad trusted address refused');
  await p.locator('#sip-settings > summary').click();
  await p.getByLabel('Failed sign-ins before blocking').fill('8');
  await p.getByLabel('Never block these addresses').fill('198.51.100.0/24, 192.0.2.7');
  await p.getByRole('button', { name: 'Save' }).click();
  await p.getByText('Saved').first().waitFor();
  const s2 = (await api('GET', '/security/sip')).body.settings;
  check(s2.max_failures === 8 && s2.trusted.join() === '198.51.100.0/24,192.0.2.7', 'settings saved');
  check(await p.getByText(/Your address right now is 127\.0\.0\.1/).isVisible(), 'shows your own address');
  await p.getByRole('switch', { name: 'Block addresses that keep failing' }).uncheck();
  await p.getByRole('button', { name: 'Save' }).click();
  await p.getByText('Automatic blocking is off.').waitFor();
  check(true, 'warning when automatic blocking is off');
  await p.getByRole('button', { name: 'Turn on' }).click();
  await p.getByText(/after 8 wrong phone passwords/).waitFor();
  check((await api('GET', '/security/sip')).body.settings.enabled, 'one button turns it back on and keeps the other settings');

  // iPhone layout.
  const m = await b.newContext({ ...devices['iPhone 14'], ignoreHTTPSErrors: true, storageState: await ctx.storageState() });
  const mp = await m.newPage();
  await mp.goto(URL + '/#/security');
  await mp.getByRole('heading', { name: 'Password guessing' }).waitFor();
  const over = await mp.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  check(over <= 1, `fits an iPhone screen (${over})`);
  if (SHOTS) { await mp.screenshot({ path: `${SHOTS}/security-iphone.png`, fullPage: true }); await p.screenshot({ path: `${SHOTS}/security.png`, fullPage: true }); }
  await m.close();
  check(errs.length === 0, 'no page errors: ' + errs.join(' | '));
  await b.close();
  console.log(fails ? `${fails} FAILED` : 'ALL PASSED');
  process.exit(fails ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
