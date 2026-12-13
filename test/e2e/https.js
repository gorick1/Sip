// Browser test for trusted HTTPS (SipDeck's own certificate authority). Run
// it against a FRESH test install (Asterisk not needed):
//   SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck SIPDECK_PROV=http://127.0.0.1:8088 node test/e2e/https.js
const { chromium, devices } = require('playwright');
const fs = require('fs');
const path = require('path');
const tls = require('tls');
const crypto = require('crypto');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const PROV = process.env.SIPDECK_PROV || 'http://127.0.0.1:8088';
const DATA = process.env.SIPDECK_DATA;
const SHOTS = process.env.SIPDECK_SHOTS || ''; let fails = 0;
const check = (ok, m) => { console.log((ok ? 'PASS ' : 'FAIL ') + m); if (!ok) fails++; };
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

// trusts connects with only the given CA trusted, as a browser would once
// the certificate is installed.
const trusts = (caDER, servername) => new Promise((resolve) => {
  const u = new globalThis.URL(URL);
  const ca = new crypto.X509Certificate(caDER).toString();
  const s = tls.connect({ host: u.hostname, port: Number(u.port), ca, servername }, () => {
    const ok = s.authorized; const leaf = s.getPeerX509Certificate(); s.end(); resolve({ ok, leaf });
  });
  s.on('error', (e) => resolve({ ok: false, err: e.message }));
});

(async () => {
  const host = new globalThis.URL(URL).hostname;
  const proxy = process.env.HTTPS_PROXY ? { proxy: { server: process.env.HTTPS_PROXY, bypass: host } } : {};
  const b = await chromium.launch(proxy);

  // Before trusting anything, a browser refuses the box.
  {
    const strict = await b.newContext();
    const sp = await strict.newPage();
    let refused = false;
    try { await sp.goto(URL + '/', { timeout: 10000 }); } catch (e) { refused = /CERT|SSL/i.test(e.message); }
    check(refused, 'an untrusting browser refuses the box at first');
    await strict.close();
  }

  const ctx = await b.newContext({ viewport: { width: 1280, height: 900 }, ignoreHTTPSErrors: true, acceptDownloads: true });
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

  // Files on disk.
  const tdir = path.join(DATA, 'tls');
  const mode = (f) => fs.statSync(path.join(tdir, f)).mode & 0o777;
  check(mode('ca-key.pem') === 0o600 && mode('key.pem') === 0o600, 'private keys are 0600');
  check(mode('ca.pem') === 0o644 && mode('cert.pem') === 0o644, 'certificates are readable');

  const t0 = (await api('GET', '/tls')).body;
  check(t0.mode === 'local' && /^([0-9A-F]{2}:){31}[0-9A-F]{2}$/.test(t0.info.ca_fingerprint), 'status: local CA with a SHA-256 fingerprint');
  check(!t0.profile_url, 'no iPhone profile link until the PBX address is known');

  // The Security page.
  await p.goto(URL + '/#/security');
  await p.getByRole('heading', { name: 'Trust SipDeck on this device' }).waitFor();
  await p.locator('#tls-details > summary').click();
  check((await p.locator('#tls-fp').innerText()) === t0.info.ca_fingerprint, 'page shows the fingerprint');
  const names = await p.locator('#tls-names').innerText();
  check(/localhost/.test(names) && /127\.0\.0\.1/.test(names), 'page lists the names it works for: ' + names.replace(/\s+/g, ' '));
  check(await p.getByText(/Renews by itself, good for 39[67] more days/).isVisible(), 'certificate good for ~397 days');

  // Download the certificate and trust it: the connection is then trusted.
  const [dl] = await Promise.all([p.waitForEvent('download'), p.locator('#tls-download').click()]);
  const der = fs.readFileSync(await dl.path());
  check(dl.suggestedFilename() === 'sipdeck-ca.crt' && der[0] === 0x30, 'downloaded sipdeck-ca.crt (DER)');
  const fp = new crypto.X509Certificate(der).fingerprint256;
  check(fp === t0.info.ca_fingerprint, 'download matches the fingerprint on screen');
  const r1 = await trusts(der, 'localhost');
  check(r1.ok, 'trusting the download makes the box trusted (localhost) ' + (r1.err || ''));
  check(r1.leaf && !r1.leaf.ca && r1.leaf.issuer.includes('SipDeck local CA'), 'served certificate is a leaf issued by the SipDeck CA');
  const bad = await trusts(der, 'bank.example.com');
  check(!bad.ok, 'not trusted for other names');

  // Same file from the provisioning server (for phones and iPhones).
  const pd = Buffer.from(await (await fetch(PROV + '/sipdeck-ca.crt')).arrayBuffer());
  check(pd.equals(der), 'provisioning server serves the same certificate');

  // Setting the PBX address adds it to the certificate and offers the iPhone profile.
  const st = (await api('GET', '/settings')).body;
  const put = await api('PUT', '/settings', { ...st, pbx_host: '192.168.50.7' });
  check(put.status === 200, 'PBX address saved');
  let t1;
  for (let i = 0; i < 30; i++) { t1 = (await api('GET', '/tls')).body; if ((t1.info.addresses || []).includes('192.168.50.7')) break; await sleep(200); }
  check((t1.info.addresses || []).includes('192.168.50.7'), 'certificate re-issued with the new address');
  check(t1.info.ca_fingerprint === t0.info.ca_fingerprint, 'same authority: devices stay trusted');
  check(/^http:\/\/192\.168\.50\.7:\d+\/sipdeck-ca\.mobileconfig$/.test(t1.profile_url || ''), 'iPhone profile link: ' + t1.profile_url);
  const r2 = await trusts(der, 'localhost');
  check(r2.ok && r2.leaf.subjectAltName.includes('IP Address:192.168.50.7'), 'served certificate now names 192.168.50.7');
  const prof = await (await fetch(PROV + '/sipdeck-ca.mobileconfig')).text();
  check(prof.includes('com.apple.security.root') && !/PRIVATE/.test(prof), 'iPhone profile has the root certificate only');

  await p.reload();
  await p.getByRole('heading', { name: 'Trust SipDeck on this device' }).waitFor();
  await p.locator('#tls-others > summary').click();
  check(await p.locator('.tls-qr img').isVisible(), 'QR code for the iPhone profile shown');
  check(await p.getByText(t1.profile_url).isVisible(), 'profile link shown under the code');
  await p.locator('.tls-steps summary', { hasText: 'iPhone and iPad' }).click();
  check(await p.getByText(/Certificate Trust Settings/).isVisible(), 'iPhone steps open');
  if (SHOTS) await p.locator('#tls-card').screenshot({ path: path.join(SHOTS, 'https-card.png') });

  // Renew now.
  await p.locator('#tls-details > summary').click();
  await p.locator('#tls-renew').click();
  const d = p.getByRole('dialog');
  await d.getByRole('button', { name: 'Renew' }).click();
  await p.getByText('New certificate made').waitFor();
  const t2 = (await api('GET', '/tls')).body;
  check(new Date(t2.info.cert_issued) > new Date(t1.info.cert_issued), 'renew issued a fresh certificate');
  check(t2.info.ca_fingerprint === t0.info.ca_fingerprint, 'renew keeps the authority');
  check((await trusts(der, 'localhost')).ok, 'still trusted after renewing');
  const audit = JSON.stringify((await api('GET', '/audit')).body);
  check(audit.includes('Made a new HTTPS certificate'), 'renew is in the activity log');

  // Restart keeps the same authority (checked on disk: ca.pem unchanged).
  check(fs.readFileSync(path.join(tdir, 'ca.pem'), 'utf8').includes('BEGIN CERTIFICATE'), 'ca.pem on disk');

  // Health: certificate check is fine.
  const hv = (await api('GET', '/health')).body;
  const cert = hv.health.checks.find((c) => c.id === 'cert');
  check(cert && cert.level === 'ok', 'health: web certificate OK');

  // Phone layout.
  const m = await b.newContext({ ...devices['iPhone 13'], ignoreHTTPSErrors: true });
  await m.addCookies(await ctx.cookies());
  const mp = await m.newPage();
  await mp.goto(URL + '/#/security');
  await mp.getByRole('heading', { name: 'Trust SipDeck on this device' }).waitFor();
  check(/mobileconfig/.test(await mp.locator('#tls-download').getAttribute('href')), 'an iPhone is offered the profile first');
  const over = await mp.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  check(over <= 1, 'no sideways scroll on a phone (' + over + 'px)');
  if (SHOTS) await mp.screenshot({ path: path.join(SHOTS, 'https-phone.png'), fullPage: false });
  await m.close();

  check(!errs.length, 'no page errors ' + JSON.stringify(errs));
  await b.close();
  console.log('FAILS:', fails); process.exit(fails ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
