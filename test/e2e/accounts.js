const { chromium, devices } = require('playwright');
const fs = require('fs');
// Browser test for accounts, passkeys (virtual Face ID authenticator),
// invites and the phone layout. Run against a FRESH test install:
//   SIPDECK_E2E_DIR=/path/with/{data/setup-token,spki.txt} node test/e2e/accounts.js
// spki.txt is the base64 SHA-256 of the test certificate's public key, so
// Chromium trusts it (passkeys refuse certificate errors). See docs/TESTING.md.
const S = process.env.SIPDECK_E2E_DIR;
const URL = process.env.SIPDECK_URL || 'https://sipdeck.test:9443';
const spki = fs.readFileSync(S + '/spki.txt', 'utf8').trim();
const HOST = new globalThis.URL(URL).hostname;
const log = (...a) => console.log(...a);
let fails = 0;
const check = (ok, msg) => { log((ok ? 'PASS ' : 'FAIL ') + msg); if (!ok) fails++; };

async function authenticator(page) {
  const cdp = await page.context().newCDPSession(page);
  await cdp.send('WebAuthn.enable');
  const { authenticatorId } = await cdp.send('WebAuthn.addVirtualAuthenticator', { options: {
    protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true } });
  return { cdp, authenticatorId };
}

(async () => {
  const browser = await chromium.launch({ ...(process.env.HTTPS_PROXY ? { proxy: { server: process.env.HTTPS_PROXY, bypass: HOST } } : {}), args: [`--host-resolver-rules=MAP ${HOST} 127.0.0.1`, `--ignore-certificate-errors-spki-list=${spki}`] });
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 860 } });
  const page = await ctx.newPage();
  const errors = [];
  page.on('pageerror', (e) => errors.push(e.message));
  page.on('console', (m) => { if (m.type() === 'error') errors.push(m.text()); });

  // First-run setup
  await page.goto(URL);
  await page.getByLabel('Setup token').fill(fs.readFileSync(S + '/data/setup-token', 'utf8').trim());
  await page.getByLabel('Admin username').fill('garrett');
  await page.getByLabel('Password').fill('correct horse battery');
  await page.getByRole('button', { name: 'Create admin' }).click();
  await page.getByText('Get set up').waitFor();
  check(true, 'setup created admin and opened overview');

  // Accounts: set web address so passkeys work here.
  await page.goto(URL + '/#/accounts');
  await page.getByRole('heading', { name: 'Accounts' }).waitFor();
  check(await page.getByRole('button', { name: 'Add' }).first().isDisabled(), 'passkey Add disabled before web address is set');
  await page.getByRole('button', { name: 'Use this address' }).click();
  await page.getByRole('button', { name: 'Save', exact: true }).last().click();
  await page.getByText('Sign-in settings saved').waitFor();
  await page.getByText('Google: ').waitFor();
  check(await page.getByText(URL + '/api/oauth/google/callback').isVisible(), 'Google redirect URI shown');

  // Add a passkey with a virtual Face ID authenticator.
  const a1 = await authenticator(page);
  await page.getByRole('button', { name: 'Add' }).first().click();
  await page.getByText('Passkey added').waitFor({ timeout: 10000 });
  const creds = await a1.cdp.send('WebAuthn.getCredentials', { authenticatorId: a1.authenticatorId });
  check(creds.credentials.length === 1 && creds.credentials[0].isResidentCredential, 'discoverable passkey created on authenticator');
  check(await page.getByText('This device only').isVisible() || await page.getByText('Synced').isVisible(), 'passkey listed on Accounts page');
  await page.screenshot({ path: S + '/desktop-accounts.png', fullPage: true });

  // Sign out, then sign in with the passkey (no username typed).
  await a1.cdp.send('WebAuthn.setAutomaticPresenceSimulation', { authenticatorId: a1.authenticatorId, enabled: false });
  await page.getByRole('button', { name: 'Log out' }).click();
  await page.getByRole('button', { name: 'Sign in with passkey' }).waitFor();
  await page.waitForTimeout(500);
  await page.screenshot({ path: S + '/desktop-login.png' });
  await a1.cdp.send('WebAuthn.setAutomaticPresenceSimulation', { authenticatorId: a1.authenticatorId, enabled: true });
  await page.getByRole('button', { name: 'Sign in with passkey' }).click();
  await page.locator('.shell').waitFor({ timeout: 10000 });
  await page.getByRole('heading', { name: 'Accounts' }).waitFor();
  await page.screenshot({ path: S + '/desktop-after-passkey.png' });
  const sess = await page.evaluate(() => fetch('/api/session').then((r) => r.json()));
  check(sess.authenticated && sess.username === 'garrett', 'signed in with passkey');

  // Devices list shows the passkey sign-in.
  await page.goto(URL + '/#/accounts');
  await page.getByText('Where you’re signed in').waitFor();
  check(await page.getByText(/Passkey · 127\.0\.0\.1/).isVisible(), 'session list shows passkey sign-in');

  // Invite a second person; they set up Face ID from the link on a "phone".
  await page.getByRole('button', { name: 'Add person' }).click();
  await page.locator('.modal').getByLabel('Name', { exact: true }).fill('Sam');
  await page.locator('.modal').getByLabel('Username').fill('sam');
  await page.getByRole('button', { name: 'Create' }).click();
  const link = await page.getByLabel('Sign-in link').inputValue();
  check(link.startsWith(URL + '/#/invite/'), 'invite link created');
  await page.getByRole('button', { name: 'Done' }).click();

  const phone = await browser.newContext({ ...devices['iPhone 15 Pro'] });
  const pp = await phone.newPage();
  pp.on('pageerror', (e) => errors.push('phone: ' + e.message));
  await authenticator(pp);
  await pp.goto(link);
  await pp.getByText('Welcome, Sam!').waitFor();
  await pp.screenshot({ path: S + '/phone-invite.png' });
  await pp.getByRole('button', { name: 'Use Face ID / passkey' }).click();
  await pp.getByRole('heading', { name: 'Accounts' }).waitFor({ timeout: 10000 });
  const s2 = await pp.evaluate(() => fetch('/api/session').then((r) => r.json()));
  check(s2.username === 'sam', 'invitee signed in with new passkey');
  await pp.screenshot({ path: S + '/phone-accounts.png', fullPage: true });
  // Link is now used up.
  const reuse = await pp.evaluate((t) => fetch('/api/invite/check', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ token: t }) }).then((r) => r.status), link.split('/invite/')[1]);
  check(reuse === 404, 'invite link is single-use');

  // Phone views
  await pp.goto(URL + '/#/dashboard');
  await pp.getByText('Get set up').waitFor();
  check(await pp.locator('.tabbar').isVisible(), 'tab bar visible on phone');
  check(!(await pp.locator('.side').isVisible()), 'sidebar hidden on phone');
  await pp.screenshot({ path: S + '/phone-overview.png' });
  await pp.locator('.tabbar a[data-route=more]').click();
  await pp.getByRole('heading', { name: 'More' }).waitFor();
  await pp.screenshot({ path: S + '/phone-more.png', fullPage: true });
  await pp.goto(URL + '/#/extensions');
  await pp.getByRole('button', { name: 'Add' }).click();
  await pp.locator('.modal').waitFor();
  await pp.screenshot({ path: S + '/phone-sheet.png' });
  const overflow = await pp.evaluate(() => document.documentElement.scrollWidth > window.innerWidth + 1);
  check(!overflow, 'no horizontal overflow on phone');

  // PWA bits
  const man = await pp.evaluate(() => fetch('/manifest.webmanifest').then(async (r) => [r.headers.get('content-type'), (await r.json()).display]));
  check(man[0].includes('manifest+json') && man[1] === 'standalone', 'manifest served (' + man[0] + ')');
  const sw = await pp.evaluate(async () => { const r = await navigator.serviceWorker.getRegistration(); return !!r; });
  check(sw, 'service worker registered');

  check(errors.length === 0, 'no console errors ' + JSON.stringify(errors));
  await browser.close();
  log(fails ? `FAILS: ${fails}` : 'ALL PASS');
  process.exit(fails ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(2); });
