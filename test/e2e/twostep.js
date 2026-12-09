// Browser test for two-step sign-in and the activity log. Run it against a
// FRESH test install (Asterisk not needed):
//   SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_SETUP_TOKEN_FILE=/var/lib/sipdeck/setup-token node test/e2e/twostep.js
const { chromium, devices } = require('playwright');
const crypto = require('crypto');
const fs = require('fs');
const path = require('path');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const TOKEN = fs.readFileSync(process.env.SIPDECK_SETUP_TOKEN_FILE, 'utf8').trim();
const DATA = path.dirname(process.env.SIPDECK_SETUP_TOKEN_FILE);
const SHOTS = process.env.SIPDECK_SHOTS || ''; let fails = 0;
const check = (ok, m) => { console.log((ok ? 'PASS ' : 'FAIL ') + m); if (!ok) fails++; };
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

function b32decode(s) {
  const A = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'; let bits = ''; const out = [];
  for (const ch of s.replace(/\s/g, '')) bits += A.indexOf(ch).toString(2).padStart(5, '0');
  for (let i = 0; i + 8 <= bits.length; i += 8) out.push(parseInt(bits.slice(i, i + 8), 2));
  return Buffer.from(out);
}
const step = () => Math.floor(Date.now() / 30000);
function totp(secret, st = step()) {
  const msg = Buffer.alloc(8); msg.writeBigUInt64BE(BigInt(st));
  const hm = crypto.createHmac('sha1', b32decode(secret)).update(msg).digest();
  const off = hm[hm.length - 1] & 15;
  return String((hm.readUInt32BE(off) & 0x7fffffff) % 1000000).padStart(6, '0');
}
// A code from a step that hasn't been used yet.
let lastStep = 0;
async function freshCode(secret) { while (step() <= lastStep) await sleep(500); lastStep = step(); return totp(secret, lastStep); }

(async () => {
  const host = new globalThis.URL(URL).hostname;
  const b = await chromium.launch({ ...(process.env.HTTPS_PROXY ? { proxy: { server: process.env.HTTPS_PROXY, bypass: host } } : {}) });
  const ctx = await b.newContext({ viewport: { width: 1280, height: 900 }, ignoreHTTPSErrors: true, acceptDownloads: true });
  await ctx.grantPermissions(['clipboard-read', 'clipboard-write']);
  const p = await ctx.newPage(); const errs = [];
  p.on('pageerror', (e) => errs.push(e.message));
  p.on('dialog', (d) => { errs.push('unexpected dialog: ' + d.message()); d.dismiss(); });
  p.on('console', (m) => { if (m.type() === 'error' && !/service ?worker|SSL|502|503|Bad Gateway|status of 4\d\d|not connected to Asterisk/i.test(m.text())) errs.push(m.text()); });
  await p.goto(URL + '/');
  await p.getByLabel('Setup token').fill(TOKEN);
  await p.getByLabel('Admin username').fill('garrett');
  await p.getByLabel('Password').fill('correct horse battery');
  await p.getByRole('button', { name: 'Create admin' }).click();
  await p.waitForSelector('.content');
  const api = (m, path, body) => p.evaluate(async ([m, path, body]) => {
    const s = await (await fetch('/api/session')).json();
    const r = await fetch('/api' + path, { method: m, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf }, body: body ? JSON.stringify(body) : undefined });
    return { status: r.status, body: r.status === 204 ? null : await r.json().catch(() => null) };
  }, [m, path, body]);

  // Turn it on.
  await p.goto(URL + '/#/accounts');
  const grp = p.locator('#totp-group');
  await grp.getByText('Off').waitFor();
  await grp.getByRole('button', { name: 'Turn on' }).click();
  const d = p.getByRole('dialog');
  await d.getByAltText('QR code for your authenticator app').waitFor();
  const secret = (await d.locator('code.secret-key').textContent()).replace(/\s/g, '');
  check(/^[A-Z2-7]{32}$/.test(secret), 'QR code and a typeable key shown');
  await d.getByLabel('2. Type the 6-digit code it shows').fill('000000');
  await d.getByRole('button', { name: 'Turn on' }).click();
  await d.locator('.err', { hasText: "isn't right" }).waitFor();
  check(true, 'wrong code refused in the sheet');
  await d.getByLabel('2. Type the 6-digit code it shows').fill(await freshCode(secret));
  await d.getByRole('button', { name: 'Turn on' }).click();
  const rc = p.getByRole('dialog', { name: 'Recovery codes' });
  await rc.locator('#recovery-codes').waitFor();
  const codes = await rc.locator('#recovery-codes code').allTextContents();
  check(codes.length === 10 && codes.every((c) => /^[a-z2-9]{4}-[a-z2-9]{4}$/.test(c)), '10 recovery codes shown');
  await rc.getByRole('button', { name: 'Copy' }).click();
  check((await p.evaluate(() => navigator.clipboard.readText())).split('\n').length === 10, 'codes copied');
  await rc.getByRole('button', { name: 'Done' }).click();
  await grp.getByText('On').waitFor();
  check(await grp.getByText('10 recovery codes left').isVisible(), 'shows on, 10 codes left');
  const stj = JSON.parse(fs.readFileSync(path.join(DATA, 'state.json'), 'utf8'));
  check(stj.users[0].totp_secret === secret && !JSON.stringify(stj).includes(codes[0]), 'secret stored, recovery codes only as hashes');
  check(!JSON.stringify((await api('GET', '/users')).body).includes(secret) && (await api('GET', '/users')).body[0].totp === true, 'people list shows two-step, never the secret');

  // Sign out; sign in with password + code.
  await p.locator('.topbar, header').getByRole('button', { name: /Sign out|Log out/ }).first().click().catch(async () => { await api('POST', '/logout'); await p.goto(URL + '/'); });
  await p.getByLabel('Username').waitFor();
  const signIn = async () => {
    await p.getByLabel('Username').fill('garrett');
    await p.getByLabel('Password').fill('correct horse battery');
    await p.getByRole('button', { name: 'Sign in' }).click();
    await p.getByLabel('Code from your authenticator app').waitFor();
  };
  await signIn();
  check(await p.getByRole('heading', { name: 'Enter your sign-in code' }).isVisible(), 'password alone asks for a code');
  check((await p.evaluate(async () => (await fetch('/api/extensions')).status)) === 401, 'no access before the code');
  await p.getByLabel('Code from your authenticator app').fill('123456');
  await p.getByRole('button', { name: 'Continue' }).click();
  await p.locator('.err', { hasText: "isn't right" }).waitFor();
  check(true, 'wrong code refused');
  await p.getByLabel('Code from your authenticator app').fill(codes[0].toUpperCase());
  await p.getByRole('button', { name: 'Continue' }).click();
  await p.waitForSelector('.content');
  check(await p.getByText(/Signed in with a recovery code\. 9 left/).isVisible(), 'recovery code signs in, 9 left');

  // Activity log.
  await api('POST', '/extensions', { number: '150', name: 'Garage', codecs: ['ulaw'], max_contacts: 1 });
  await p.goto(URL + '/#/activity');
  await p.getByRole('heading', { name: 'Activity log' }).waitFor();
  const rowText = async () => (await p.locator('tbody').innerText());
  await p.locator('tbody tr').first().waitFor();
  let t = await rowText();
  check(/Added extension\s*150 · Garage/.test(t), 'change listed with the item name');
  check(/Signed in with a recovery code/.test(t) && /Turned on two-step sign-in/.test(t) && /Created the first admin and signed in/.test(t), 'sign-ins and two-step changes listed');
  await p.getByLabel('Failed only').check();
  await sleep(600);
  if (!(await p.locator('tbody').count())) console.log('DEBUG failed-only:', JSON.stringify((await api('GET', '/audit?failed=1')).body).slice(0, 400), await p.locator('.content').innerText());
  t = await rowText();
  check(/Sign-in failed/.test(t) && /wrong two-step code/.test(t) && !/Added extension/.test(t), 'failed-only filter');
  await p.getByLabel('Failed only').uncheck();
  await p.getByLabel('Search the activity log').fill('garage');
  await sleep(800); t = await rowText();
  check(/Garage/.test(t) && !/Signed in/.test(t), 'search');
  const dl = p.waitForEvent('download');
  await p.getByRole('link', { name: 'CSV' }).click();
  const csvText = fs.readFileSync(await (await dl).path(), 'utf8');
  check(/^time,user,address,action,item,result,detail/.test(csvText) && /Garage/.test(csvText) && !/Signed in/.test(csvText), 'CSV export follows the filters');
  const af = fs.readdirSync(path.join(DATA, 'audit'));
  check(af.length === 1 && (fs.statSync(path.join(DATA, 'audit', af[0])).mode & 0o077) === 0 && !fs.readFileSync(path.join(DATA, 'audit', af[0]), 'utf8').includes(secret), 'log file 0600, no secrets');

  // New recovery codes, then turn off, each needing a code.
  await p.goto(URL + '/#/accounts');
  await grp.getByRole('button', { name: 'New recovery codes' }).click();
  let cd = p.getByRole('dialog');
  await cd.getByLabel(/Code from your authenticator app/).fill('000000');
  await cd.getByRole('button', { name: 'Make new codes' }).click();
  await cd.locator('.err', { hasText: "isn't right" }).waitFor();
  await cd.getByLabel(/Code from your authenticator app/).fill(await freshCode(secret));
  await cd.getByRole('button', { name: 'Make new codes' }).click();
  const rc2 = p.getByRole('dialog', { name: 'Recovery codes' });
  await rc2.locator('#recovery-codes code').first().waitFor();
  const codes2 = await rc2.locator('#recovery-codes code').allTextContents();
  check(codes2.length === 10 && !codes2.includes(codes[1]), 'new recovery codes replace the old ones');
  await rc2.getByRole('button', { name: 'Done' }).click();
  // An old code no longer works for turning it off.
  await grp.getByRole('button', { name: 'Turn off' }).click();
  cd = p.getByRole('dialog');
  await cd.getByLabel(/Code from your authenticator app/).fill(codes[1]);
  await cd.getByRole('button', { name: 'Turn off' }).click();
  await cd.locator('.err', { hasText: "isn't right" }).waitFor();
  check(true, 'old recovery codes stop working');
  await cd.getByLabel(/Code from your authenticator app/).fill(codes2[0]);
  await cd.getByRole('button', { name: 'Turn off' }).click();
  await grp.getByText('Off').waitFor();
  check(true, 'turned off with a recovery code');

  // A code works once: re-enable, then a fresh login with the same code fails.
  await grp.getByRole('button', { name: 'Turn on' }).click();
  const s2 = (await p.getByRole('dialog').locator('code.secret-key').textContent()).replace(/\s/g, '');
  lastStep = 0;
  const c1 = await freshCode(s2);
  await p.getByRole('dialog').getByLabel('2. Type the 6-digit code it shows').fill(c1);
  await p.getByRole('dialog').getByRole('button', { name: 'Turn on' }).click();
  await p.getByRole('dialog', { name: 'Recovery codes' }).locator('#recovery-codes code').first().waitFor();
  await p.getByRole('dialog', { name: 'Recovery codes' }).getByRole('button', { name: 'Done' }).click();
  await api('POST', '/logout'); await p.goto(URL + '/');
  await signIn();
  await p.getByLabel('Code from your authenticator app').fill(c1);
  await p.getByRole('button', { name: 'Continue' }).click();
  await p.locator('.err', { hasText: "isn't right" }).waitFor();
  check(true, 'a code that was already used is refused');
  await p.getByLabel('Code from your authenticator app').fill(await freshCode(s2));
  await p.getByRole('button', { name: 'Continue' }).click();
  await p.waitForSelector('.content');
  check(true, 'next code signs in');

  // iPhone layouts.
  const m = await b.newContext({ ...devices['iPhone 14'], ignoreHTTPSErrors: true, storageState: await ctx.storageState() });
  const mp = await m.newPage();
  await mp.goto(URL + '/#/activity');
  await mp.getByRole('heading', { name: 'Activity log' }).waitFor();
  let over = await mp.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  check(over <= 1, `activity log fits an iPhone (${over})`);
  if (SHOTS) await mp.screenshot({ path: `${SHOTS}/activity-iphone.png`, fullPage: true });
  const m2 = await b.newContext({ ...devices['iPhone 14'], ignoreHTTPSErrors: true });
  const mp2 = await m2.newPage();
  await mp2.goto(URL + '/');
  await mp2.getByLabel('Username').fill('garrett');
  await mp2.getByLabel('Password').fill('correct horse battery');
  await mp2.getByRole('button', { name: 'Sign in' }).click();
  await mp2.getByLabel('Code from your authenticator app').waitFor();
  check(await mp2.getByLabel('Code from your authenticator app').getAttribute('autocomplete') === 'one-time-code', 'code field offers iPhone code autofill');
  over = await mp2.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  check(over <= 1, `code screen fits an iPhone (${over})`);
  if (SHOTS) await mp2.screenshot({ path: `${SHOTS}/code-iphone.png` });
  await m.close(); await m2.close();
  check(errs.length === 0, 'no page errors: ' + errs.join(' | '));
  await b.close();
  console.log(fails ? `${fails} FAILED` : 'ALL PASSED');
  process.exit(fails ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
