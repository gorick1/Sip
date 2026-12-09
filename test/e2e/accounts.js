// Browser test for accounts, invite links and the phone layout. Run it
// against a FRESH test install (it performs first-run setup):
//   SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_SETUP_TOKEN_FILE=/var/lib/sipdeck/setup-token node test/e2e/accounts.js
const { chromium, devices } = require('playwright');
const fs = require('fs');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const TOKEN = fs.readFileSync(process.env.SIPDECK_SETUP_TOKEN_FILE, 'utf8').trim();
const SHOTS = process.env.SIPDECK_SHOTS || '';
let fails = 0;
const check = (ok, msg) => { console.log((ok ? 'PASS ' : 'FAIL ') + msg); if (!ok) fails++; };
const shot = (p, name, opts = {}) => (SHOTS ? p.screenshot({ path: `${SHOTS}/${name}.png`, ...opts }) : null);

(async () => {
  const host = new globalThis.URL(URL).hostname;
  const browser = await chromium.launch({ ...(process.env.HTTPS_PROXY ? { proxy: { server: process.env.HTTPS_PROXY, bypass: host } } : {}) });
  // The test install uses SipDeck's self-signed certificate.
  const ctx = await browser.newContext({ ignoreHTTPSErrors: true, viewport: { width: 1280, height: 860 } });
  const page = await ctx.newPage();
  const errors = [];
  page.on('pageerror', (e) => errors.push(e.message));
  page.on('console', (m) => { if (m.type() === 'error' && !/service worker|ServiceWorker|SSL certificate/i.test(m.text())) errors.push(m.text()); });

  await page.goto(URL);
  await page.getByLabel('Setup token').fill(TOKEN);
  await page.getByLabel('Admin username').fill('garrett');
  await page.getByLabel('Password').fill('correct horse battery');
  await page.getByRole('button', { name: 'Create admin' }).click();
  await page.getByRole('heading', { name: 'Let’s get your phones ringing' }).waitFor();
  check(true, 'first-run setup opens guided setup');

  await page.goto(URL + '/#/accounts');
  await page.getByRole('heading', { name: 'Accounts' }).waitFor();
  check(await page.getByText('This device').isVisible(), 'devices list shows this browser');
  await page.getByRole('button', { name: 'Add person' }).click();
  await page.locator('.modal').getByLabel('Name', { exact: true }).fill('Sam');
  await page.locator('.modal').getByLabel('Username').fill('sam');
  await page.getByRole('button', { name: 'Create' }).click();
  const link = await page.getByLabel('Sign-in link').inputValue();
  check(link.startsWith(URL + '/#/invite/'), 'invite link uses the address in the browser');
  await page.getByRole('button', { name: 'Done' }).click();
  await shot(page, 'desktop-accounts', { fullPage: true });

  // Sam opens the link on an iPhone and picks a password.
  const phone = await browser.newContext({ ...devices['iPhone 15 Pro'], ignoreHTTPSErrors: true });
  const pp = await phone.newPage();
  pp.on('pageerror', (e) => errors.push('phone: ' + e.message));
  await pp.goto(link);
  await pp.getByText('Welcome, Sam!').waitFor();
  await shot(pp, 'phone-invite');
  await pp.getByLabel('New password').fill('sams long passphrase 1');
  await pp.getByRole('button', { name: 'Save password' }).click();
  await pp.getByRole('heading', { name: 'Accounts' }).waitFor();
  const s2 = await pp.evaluate(() => fetch('/api/session').then((r) => r.json()));
  check(s2.username === 'sam', 'invitee signed in after choosing a password');
  const reuse = await pp.evaluate((t) => fetch('/api/invite/check', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ token: t }) }).then((r) => r.status), link.split('/invite/')[1]);
  check(reuse === 404, 'invite link is single-use');
  await shot(pp, 'phone-accounts', { fullPage: true });

  // Sign out and back in with the password.
  await pp.goto(URL + '/#/more');
  await pp.getByRole('heading', { name: 'More' }).waitFor();
  await shot(pp, 'phone-more');
  await pp.getByRole('button', { name: 'Sign out' }).click();
  await pp.getByLabel('Username').fill('sam');
  await pp.getByLabel('Password').fill('sams long passphrase 1');
  await pp.getByRole('button', { name: 'Sign in' }).click();
  await pp.locator('.tabbar').waitFor();
  await shot(pp, 'phone-overview');
  check(await pp.locator('.tabbar').isVisible() && !(await pp.locator('.side').isVisible()), 'phone layout: tab bar, no sidebar');
  await pp.goto(URL + '/#/extensions');
  await pp.getByRole('button', { name: 'Add' }).click();
  await pp.locator('.modal').waitFor();
  await shot(pp, 'phone-sheet');
  check(!(await pp.evaluate(() => document.documentElement.scrollWidth > window.innerWidth + 1)), 'no sideways scrolling on phone');

  const man = await pp.evaluate(() => fetch('/manifest.webmanifest').then(async (r) => [r.headers.get('content-type'), (await r.json()).display]));
  check(man[0].includes('manifest+json') && man[1] === 'standalone', 'home-screen manifest served');
  check(errors.length === 0, 'no console errors ' + JSON.stringify(errors));
  await browser.close();
  console.log(fails ? `FAILS: ${fails}` : 'ALL PASS');
  process.exit(fails ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(2); });
