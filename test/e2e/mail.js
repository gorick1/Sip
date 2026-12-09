// Browser test for voicemail to e-mail. Run it against a FRESH test install
// (Asterisk not needed) with the fake SMTP server running:
//   go run ./test/fakesmtp -addr 127.0.0.1:2526 -dir /tmp/mails &
//   SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_SETUP_TOKEN_FILE=/var/lib/sipdeck/setup-token \
//   SIPDECK_SMTP_PORT=2526 SIPDECK_SMTP_DIR=/tmp/mails SIPDECK_VM_DIR=/var/spool/asterisk/voicemail/sipdeck node test/e2e/mail.js
// SIPDECK_SHOTS=/some/dir saves screenshots.
const { chromium, devices } = require('playwright');
const fs = require('fs');
const path = require('path');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const TOKEN = fs.readFileSync(process.env.SIPDECK_SETUP_TOKEN_FILE, 'utf8').trim();
const DATA = path.dirname(process.env.SIPDECK_SETUP_TOKEN_FILE);
const SMTP_PORT = Number(process.env.SIPDECK_SMTP_PORT || 2526);
const SMTP_DIR = process.env.SIPDECK_SMTP_DIR;
const VM = process.env.SIPDECK_VM_DIR;
const SHOTS = process.env.SIPDECK_SHOTS || ''; let fails = 0;
const check = (ok, m) => { console.log((ok ? 'PASS ' : 'FAIL ') + m); if (!ok) fails++; };
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const mails = () => fs.readdirSync(SMTP_DIR).filter((f) => f.endsWith('.eml')).sort((a, b) => parseInt(a) - parseInt(b));
const waitMails = async (n, ms = 25000) => { const end = Date.now() + ms; while (Date.now() < end) { if (mails().length >= n) return true; await sleep(300); } return false; };
const b64parts = (eml) => [...eml.matchAll(/\r\n\r\n([A-Za-z0-9+/=\r\n]+?)\r\n(?:\r\n)?--/g)].map((m) => Buffer.from(m[1].replace(/\r\n/g, ''), 'base64'));

(async () => {
  for (const f of fs.readdirSync(SMTP_DIR)) fs.unlinkSync(path.join(SMTP_DIR, f));
  const host = new globalThis.URL(URL).hostname;
  const b = await chromium.launch({ ...(process.env.HTTPS_PROXY ? { proxy: { server: process.env.HTTPS_PROXY, bypass: host } } : {}) });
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
  const shot = async (n) => { if (SHOTS) await p.screenshot({ path: `${SHOTS}/${n}.png`, fullPage: true }); };
  const ext = (number, name, email) => ({ number, name, codecs: ['ulaw'], max_contacts: 1, voicemail: true, outbound: false, email });
  check((await api('POST', '/extensions', ext('100', 'Kitchen', 'me@example.com'))).status === 201, 'extension with an e-mail address');
  await api('POST', '/extensions', ext('101', 'Office', ''));
  check((await api('POST', '/extensions', ext('102', 'Bad', 'x@y.z\r\nBcc: a@b.co'))).status === 422, 'address with a line break refused');

  // Defaults and validation.
  const g = (await api('GET', '/mail')).body;
  check(g.settings.port === 587 && g.settings.security === 'starttls' && g.settings.attach && !g.settings.enabled, 'defaults: 587, STARTTLS, attach, off');
  check((await api('PUT', '/mail', { ...g.settings, enabled: true })).status === 422, 'turning on without a server is refused');
  check((await api('PUT', '/mail', { ...g.settings, host: 'a b' })).status === 422, 'bad server name refused');
  check((await api('PUT', '/mail', { ...g.settings, from: 'pbx@example.com\r\nBcc: x@y.co' })).status === 422, 'sender with a line break refused');
  check((await api('PUT', '/mail', { ...g.settings, security: 'ssl3' })).status === 422, 'unknown security refused');

  // The settings card.
  await p.goto(URL + '/#/settings');
  const card = p.locator('#mail-card');
  await card.getByLabel('Mail server').waitFor();
  check(await card.getByText('100 · Kitchen → me@example.com').isVisible() && await card.getByText('no address (set it on the extension)').isVisible(), 'mailboxes and their addresses listed');
  await card.getByLabel('Security').selectOption('tls');
  check(await card.getByLabel('Port').inputValue() === '465', 'choosing TLS fills in port 465');
  await card.getByLabel('Security').selectOption('starttls');
  await card.getByLabel('Mail server').fill('127.0.0.1');
  await card.getByLabel('Port').fill(String(SMTP_PORT));
  await card.getByLabel('Send from').fill('pbx@example.com');
  await card.getByRole('button', { name: 'Save' }).click();
  await p.getByText('Saved').first().waitFor();
  check((await api('GET', '/mail')).body.settings.host === '127.0.0.1', 'settings saved from the card');

  // The fake server offers no STARTTLS: refused, not silently sent in the clear.
  await card.getByLabel('Send a test message to').fill('me@example.com');
  await card.getByRole('button', { name: 'Send test' }).click();
  await p.locator('.toast', { hasText: 'STARTTLS' }).waitFor({ timeout: 15000 });
  check(mails().length === 0, 'no STARTTLS: test refused with a clear message, nothing sent');
  const again = await api('POST', '/mail/test', { to: 'me@example.com' });
  check(again.status === 429, 'tests are rate-limited -> ' + again.status);

  // A password is never sent without encryption.
  await sleep(10500);
  let cur = (await api('GET', '/mail')).body.settings;
  check((await api('PUT', '/mail', { ...cur, security: 'none', username: 'me', password: 'hunter2hunter2' })).status === 200, 'saved with a password');
  cur = (await api('GET', '/mail')).body.settings;
  check(cur.password === '••••••••', 'password masked when read back');
  const stj = JSON.parse(fs.readFileSync(path.join(DATA, 'state.json'), 'utf8'));
  check(stj.mail.password === 'hunter2hunter2' && (fs.statSync(path.join(DATA, 'state.json')).mode & 0o077) === 0, 'mask keeps the stored password (state.json is 0600)');
  const clear = await api('POST', '/mail/test', { to: 'me@example.com' });
  check(clear.status === 502 && /never sent without encryption/.test(clear.body.error) && mails().length === 0, 'password refused over an unencrypted connection');

  // Local relay without a password works.
  await sleep(10500);
  check((await api('PUT', '/mail', { ...cur, security: 'none', username: '', password: '••••••••' })).status === 200, 'switch to a local relay');
  check(JSON.parse(fs.readFileSync(path.join(DATA, 'state.json'), 'utf8')).mail.password === undefined, 'clearing the user name drops the password');
  await p.reload();
  await card.getByLabel('Send a test message to').fill('me@example.com');
  await card.getByRole('button', { name: 'Send test' }).click();
  await p.getByText('Test message sent').waitFor({ timeout: 15000 });
  check(await waitMails(1) && /Subject: SipDeck test message/.test(fs.readFileSync(path.join(SMTP_DIR, mails()[0]), 'utf8')), 'test message delivered');
  const env1 = JSON.parse(fs.readFileSync(path.join(SMTP_DIR, mails()[0].replace('.eml', '.json')), 'utf8'));
  check(env1.from === 'pbx@example.com' && env1.to[0] === 'me@example.com', 'envelope from/to');

  // A voicemail left before e-mail is turned on is never sent later.
  const write = (box, n, msgid, caller, ageSec, wav) => {
    const d = path.join(VM, box, 'INBOX'); fs.mkdirSync(d, { recursive: true });
    const t = Math.floor(Date.now() / 1000) - ageSec;
    fs.writeFileSync(path.join(d, `msg000${n}.txt`), `[message]\ncallerid=${caller}\norigtime=${t}\nduration=42\nmsg_id=${msgid}\n`);
    fs.writeFileSync(path.join(d, `msg000${n}.wav`), wav);
  };
  write('100', 0, '1765000000-0a', '"Before" <5550001>', 30, Buffer.from('RIFFold'));
  await sleep(16000); // one scan while off
  // Turn it on in the UI, then a new message arrives.
  await p.reload();
  await card.getByRole('switch', { name: /E-mail voicemail/ }).check();
  await card.getByRole('button', { name: 'Save' }).click();
  await p.getByText('Saved').first().waitFor();
  check(await card.getByText('1 mailbox has no address').waitFor({ timeout: 5000 }).then(() => true, () => false), 'warns about mailboxes without an address');
  const wav = Buffer.concat([Buffer.from('RIFF\x24\x00\x00\x00WAVEfmt '), Buffer.alloc(2000, 7)]);
  write('100', 1, '1765000001-0b', '"Alice <b>" <5551234>', 5, wav);
  write('101', 0, '1765000002-0c', '"Bob" <5550000>', 5, Buffer.from('RIFFbob'));
  check(await waitMails(2), 'new voicemail e-mailed within a scan');
  await sleep(1500);
  check(mails().length === 2, 'only the new message for the mailbox with an address: ' + mails().join(','));
  const eml = fs.readFileSync(path.join(SMTP_DIR, mails()[1]), 'utf8');
  const parts = b64parts(eml);
  check(/^To: me@example.com\r$/m.test(eml) && /^Subject: Voicemail from "Alice <b>" <5551234> \(42 s\)\r$/m.test(eml), 'to the extension address, subject with caller and length');
  check(/filename=voicemail-100-\d{8}-\d{4}\.wav/.test(eml) && /Content-Type: audio\/wav/.test(eml), 'recording attached as voicemail-100-….wav');
  check(parts.some((x) => x.equals(wav)), 'attachment is the exact recording');
  check(parts.some((x) => /Kitchen \(100\)/.test(x.toString()) && /Alice <b>/.test(x.toString()) && /42 s/.test(x.toString())), 'text has mailbox, caller and length');
  await p.reload();
  await card.getByText('Last voicemail e-mailed').waitFor();
  check(true, 'card shows the last e-mail sent');

  // Restart-safe: the handled list is on disk, 0600.
  const hf = path.join(DATA, 'voicemail-mailed.json');
  check(fs.existsSync(hf) && (fs.statSync(hf).mode & 0o077) === 0 && /1765000001-0b/.test(fs.readFileSync(hf, 'utf8')), 'handled messages remembered (0600)');

  // Extension form has the field with a hint.
  await p.goto(URL + '/#/extensions');
  await p.getByRole('button', { name: 'Add', exact: true }).click();
  check(await p.getByRole('dialog').getByText('Needs e-mail set up in Settings.').isVisible(), 'extension form points to the e-mail settings');
  await p.keyboard.press('Escape');

  // iPhone layout.
  const ip = await b.newContext({ ...devices['iPhone 14'], ignoreHTTPSErrors: true, storageState: await ctx.storageState() });
  const ipp = await ip.newPage();
  await ipp.goto(URL + '/#/settings');
  await ipp.locator('#mail-card').getByLabel('Mail server').waitFor();
  const overflow = await ipp.evaluate(() => document.documentElement.scrollWidth > window.innerWidth + 1);
  check(!overflow, 'iPhone: e-mail card fits the screen');
  if (SHOTS) { await ipp.locator('#mail-card').screenshot({ path: `${SHOTS}/mail-iphone.png` }); await shot('mail-desktop'); }
  check(errs.length === 0, 'no page errors: ' + errs.join(' | '));
  await b.close();
  console.log(fails ? `${fails} FAILED` : 'ALL PASSED');
  process.exit(fails ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
