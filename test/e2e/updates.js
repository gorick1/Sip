// Browser test for signed updates. Needs a FRESH install built with a test
// release key and version 1.0.0, pointed at the fake GitHub this test runs:
//   go run ./cmd/sipdeck-release keygen -out /tmp/test.key   (prints PUB)
//   go build -ldflags "-X main.version=1.0.0 -X github.com/gorick1/Sip/internal/update.KeyList=PUB" ./cmd/sipdeck
//   SIPDECK_UPDATE_API=http://127.0.0.1:18124 SIPDECK_UPDATE_REPO=o/r SIPDECK_UPDATE_MODE=systemd ./sipdeck
//   SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_SETUP_TOKEN_FILE=… SIPDECK_RELEASE_KEY=/tmp/test.key node test/e2e/updates.js
const { chromium, devices } = require('playwright');
const fs = require('fs');
const path = require('path');
const http = require('http');
const zlib = require('zlib');
const crypto = require('crypto');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const TOKEN = fs.readFileSync(process.env.SIPDECK_SETUP_TOKEN_FILE, 'utf8').trim();
const DATA = path.dirname(process.env.SIPDECK_SETUP_TOKEN_FILE);
const SEED = Buffer.from(fs.readFileSync(process.env.SIPDECK_RELEASE_KEY, 'utf8').trim(), 'base64');
const SHOTS = process.env.SIPDECK_SHOTS || ''; let fails = 0;
const check = (ok, m) => { console.log((ok ? 'PASS ' : 'FAIL ') + m); if (!ok) fails++; };
const PLAT = 'linux-' + (process.arch === 'x64' ? 'amd64' : process.arch);

// Release signing, the same way sipdeck-release does it.
const key = crypto.createPrivateKey({ key: Buffer.concat([Buffer.from('302e020100300506032b657004220420', 'hex'), SEED]), format: 'der', type: 'pkcs8' });
const otherKey = crypto.generateKeyPairSync('ed25519').privateKey;
const signRel = (raw, k = key) => crypto.sign(null, Buffer.concat([Buffer.from('sipdeck-release-v1\n'), raw]), k).toString('base64');
function makeRelease(version, bin, notes) {
  const m = { version, date: new Date().toISOString().replace(/\.\d+Z$/, 'Z'), notes,
    files: { [PLAT]: { name: 'sipdeck-' + PLAT, sha256: crypto.createHash('sha256').update(bin).digest('hex'), size: bin.length } } };
  const raw = Buffer.from(JSON.stringify(m, null, 2));
  return { raw, sig: signRel(raw), bin };
}
function tarGz(files) {
  const blocks = [];
  for (const [name, data] of Object.entries(files)) {
    const hdr = Buffer.alloc(512);
    hdr.write(name, 0); hdr.write('0000644\0', 100); hdr.write('0000000\0', 108); hdr.write('0000000\0', 116);
    hdr.write(data.length.toString(8).padStart(11, '0') + '\0', 124); hdr.write('00000000000\0', 136);
    hdr.write('        ', 148); hdr.write('0', 156); hdr.write('ustar\0', 257); hdr.write('00', 263);
    let sum = 0; for (const b of hdr) sum += b;
    hdr.write(sum.toString(8).padStart(6, '0') + '\0 ', 148);
    blocks.push(hdr, data, Buffer.alloc((512 - (data.length % 512)) % 512));
  }
  blocks.push(Buffer.alloc(1024));
  return zlib.gzipSync(Buffer.concat(blocks));
}

// Fake GitHub.
let current = makeRelease('1.1.0', Buffer.from('#!/bin/sh\necho new sipdeck\n'), 'Faster call history.\nFixes a doorbell bug.');
let tamper = false;
const gh = http.createServer((req, res) => {
  const base = 'http://127.0.0.1:18124';
  if (req.url === '/repos/o/r/releases/latest') {
    res.setHeader('Content-Type', 'application/json');
    return res.end(JSON.stringify({ tag_name: 'v' + JSON.parse(current.raw).version, assets: [
      { name: 'manifest.json', browser_download_url: base + '/dl/manifest.json' },
      { name: 'manifest.json.sig', browser_download_url: base + '/dl/manifest.json.sig' },
      { name: 'sipdeck-' + PLAT, browser_download_url: base + '/dl/bin' },
      { name: 'evil', browser_download_url: 'file:///etc/passwd' }] }));
  }
  if (req.url === '/dl/manifest.json') return res.end(current.raw);
  if (req.url === '/dl/manifest.json.sig') return res.end(current.sig);
  if (req.url === '/dl/bin') return res.end(tamper ? Buffer.from('#!/bin/sh\necho EVIL!!!!!!!!!!\n') : current.bin);
  res.statusCode = 404; res.end();
}).listen(18124, '127.0.0.1');

(async () => {
  const host = new globalThis.URL(URL).hostname;
  const b = await chromium.launch(process.env.HTTPS_PROXY ? { proxy: { server: process.env.HTTPS_PROXY, bypass: host } } : {});
  const ctx = await b.newContext({ viewport: { width: 1280, height: 900 }, ignoreHTTPSErrors: true });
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
  const upload = (buf) => p.evaluate(async (b64) => {
    const s = await (await fetch('/api/session')).json();
    const bytes = Uint8Array.from(atob(b64), (c) => c.charCodeAt(0));
    const r = await fetch('/api/update/upload', { method: 'POST', headers: { 'X-CSRF-Token': s.csrf, 'Content-Type': 'application/gzip' }, body: bytes });
    return { status: r.status, body: await r.json().catch(() => null) };
  }, buf.toString('base64'));
  const updDir = path.join(DATA, 'updates');

  const v0 = (await api('GET', '/update')).body;
  check(v0.version === '1.0.0' && v0.keys && v0.mode === 'systemd' && v0.platform === PLAT, 'running 1.0.0 with a release key, helper mode');
  check((await api('POST', '/update/install')).status === 409, 'install with nothing downloaded refused');
  check((await api('POST', '/update/download')).status === 409, 'download before checking refused');

  // Page.
  await p.locator('nav').getByRole('link', { name: 'Updates' }).click();
  await p.getByRole('heading', { name: 'Latest release' }).waitFor();
  check((await p.locator('#upd-version').innerText()).includes('1.0.0'), 'page shows the running version');
  check(await p.getByText('Not checked yet.').isVisible(), 'not checked yet');
  await p.locator('#upd-check').click();
  await p.getByText('Faster call history.').waitFor();
  check(await p.locator('#upd-latest .pill', { hasText: 'New' }).isVisible(), '1.1.0 found and marked new, with notes');
  if (SHOTS) await p.screenshot({ path: path.join(SHOTS, 'updates-found.png'), fullPage: true });

  // A tampered binary is refused at download.
  tamper = true;
  await p.locator('#upd-download').click();
  await p.getByText("doesn't match the signed release").waitFor();
  check(!fs.existsSync(path.join(updDir, 'staged', 'manifest.json')) || !(await api('GET', '/update')).body.staged, 'tampered download not staged');
  tamper = false;

  // Good download → staged → install request for the root helper.
  await p.locator('#upd-download').click();
  await p.locator('#upd-staged').waitFor();
  check(await p.getByRole('heading', { name: 'Version 1.1.0 is ready' }).isVisible(), 'staged after verification');
  const staged = fs.readFileSync(path.join(updDir, 'staged', 'sipdeck'));
  check(staged.equals(current.bin), 'staged program is byte-exact');
  check((fs.statSync(path.join(updDir, 'staged', 'sipdeck')).mode & 0o002) === 0, 'staged program not world-writable');
  await p.locator('#upd-install').click();
  await p.getByRole('dialog').getByRole('button', { name: 'Install' }).click();
  await p.locator('#upd-pending').waitFor();
  check(fs.readFileSync(path.join(updDir, 'request'), 'utf8').trim() === 'install', 'install request written for the helper');
  check((await p.locator('#upd-pending').innerText()).includes('Installing'), 'page says installing');

  // The helper reports a failure (as sipdeck install-update would).
  fs.unlinkSync(path.join(updDir, 'request'));
  fs.writeFileSync(path.join(updDir, 'result.json'), JSON.stringify({ time: new Date().toISOString(), action: 'install', from: '1.0.0', to: '1.1.0', ok: false, message: 'the new version didn\'t start (no answer within 1m0s), so 1.0.0 was put back' }));
  await p.locator('#upd-result').waitFor({ timeout: 10000 });
  check((await p.locator('#upd-result').innerText()).includes('was put back'), 'helper result shown');
  if (SHOTS) await p.screenshot({ path: path.join(SHOTS, 'updates-result.png'), fullPage: true });

  // Uploads.
  const good = makeRelease('1.2.0', Buffer.from('#!/bin/sh\necho 1.2.0\n'), 'From a file');
  const files = (r) => ({ 'manifest.json': r.raw, 'manifest.json.sig': Buffer.from(r.sig), ['sipdeck-' + PLAT]: r.bin });
  let u = await upload(tarGz({ ...files(good), ['sipdeck-' + PLAT]: Buffer.from('swapped') }));
  check(u.status === 422, 'bundle with a swapped program refused -> ' + u.status);
  u = await upload(tarGz({ ...files(good), 'manifest.json.sig': Buffer.from(signRel(good.raw, otherKey)) }));
  check(u.status === 422 && /signature/.test(u.body.error), 'bundle signed by another key refused');
  const old = makeRelease('0.9.0', Buffer.from('old'), '');
  u = await upload(tarGz(files(old)));
  check(u.status === 409 && /isn’t newer|isn't newer/.test(u.body.error), 'older version refused (no downgrade)');
  u = await upload(Buffer.from('not a release'));
  check(u.status === 422, 'junk upload refused');
  u = await upload(tarGz(files(good)));
  check(u.status === 200 && u.body.staged.version === '1.2.0', 'good bundle staged');
  await p.reload();
  await p.getByRole('heading', { name: 'Version 1.2.0 is ready' }).waitFor();
  check(true, 'page shows the uploaded release');

  // Re-checking GitHub with a bad signature shows the error.
  current = { ...makeRelease('1.3.0', Buffer.from('x'), ''), };
  current.sig = signRel(current.raw, otherKey);
  await new Promise((r) => setTimeout(r, 10500)); // checks are rate-limited to one per 10 s
  await p.locator('#upd-check').click();
  await p.locator('#upd-latest .note.warn').waitFor();
  check(/signature/.test(await p.locator('#upd-latest .note.warn').innerText()), 'bad GitHub signature reported');

  // No previous version yet: rollback refused.
  check((await api('POST', '/update/rollback')).status === 409, 'rollback without a previous version refused');

  // Activity log.
  const audit = JSON.stringify((await api('GET', '/audit')).body);
  check(audit.includes('Downloaded an update') && audit.includes('Installed an update') && audit.includes('Uploaded an update'), 'activity log');

  // Phone layout.
  const m = await b.newContext({ ...devices['iPhone 13'], ignoreHTTPSErrors: true });
  await m.addCookies(await ctx.cookies());
  const mp = await m.newPage();
  await mp.goto(URL + '/#/updates');
  await mp.getByRole('heading', { name: 'Latest release' }).waitFor();
  const over = await mp.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  check(over <= 1, 'no sideways scroll on a phone (' + over + 'px)');
  await m.close();

  check(!errs.length, 'no page errors ' + JSON.stringify(errs));
  await b.close(); gh.close();
  console.log('FAILS:', fails); process.exit(fails ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
