// Browser test for Call history and the Overview dashboard. Run it against a
// FRESH test install (Asterisk not needed):
//   SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_SETUP_TOKEN_FILE=/var/lib/sipdeck/setup-token node test/e2e/calls.js
// SIPDECK_SHOTS=/some/dir saves screenshots.
const { chromium, devices } = require('playwright');
const fs = require('fs');
const path = require('path');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const TOKEN = fs.readFileSync(process.env.SIPDECK_SETUP_TOKEN_FILE, 'utf8').trim();
const SHOTS = process.env.SIPDECK_SHOTS || ''; let fails = 0;
const check = (ok, m) => { console.log((ok ? 'PASS ' : 'FAIL ') + m); if (!ok) fails++; };

// Seed the history before SipDeck first reads it (it loads on first use).
const DIR = path.join(path.dirname(process.env.SIPDECK_SETUP_TOKEN_FILE), 'calls');
fs.mkdirSync(DIR, { recursive: true, mode: 0o700 });
const now = Date.now();
const ago = (min) => new Date(now - min * 60e3).toISOString();
const recs = [
  { id: 'c1', start: ago(5), answered: true, duration: 95, talk: 80, from: '+15551112222', from_name: 'WIRELESS CALLER', to: '+15550000000', direction: 'in', disposition: 'answered', trunk: 'trunk-0123456789abcdef', answered_by: '101' },
  { id: 'c2', start: ago(15), duration: 20, talk: 0, from: '+15553334444', from_name: '<img src=x onerror=alert(1)>', to: '', direction: 'in', disposition: 'missed', trunk: 'trunk-0123456789abcdef' },
  { id: 'c3', start: ago(25), answered: true, duration: 40, talk: 35, from: '101', to: '18005550199', direction: 'out', disposition: 'answered', trunk: 'trunk-0123456789abcdef' },
  { id: 'c4', start: ago(35), answered: true, duration: 12, talk: 10, from: '101', to: '102', direction: 'internal', disposition: 'answered', answered_by: '102' },
  { id: 'c5', start: ago(45), answered: true, duration: 30, talk: 25, from: '+15553334444', to: '', direction: 'in', disposition: 'voicemail', trunk: 'trunk-0123456789abcdef' },
];
// Same month file SipDeck uses (UTC month of the start time).
for (const r of recs) fs.appendFileSync(`${DIR}/calls-${r.start.slice(0, 7)}.jsonl`, JSON.stringify(r) + '\n', { mode: 0o600 });

(async () => {
  const host = new globalThis.URL(URL).hostname;
  const b = await chromium.launch({ ...(process.env.HTTPS_PROXY ? { proxy: { server: process.env.HTTPS_PROXY, bypass: host } } : {}) });
  const ctx = await b.newContext({ viewport: { width: 1280, height: 900 }, ignoreHTTPSErrors: true });
  const p = await ctx.newPage(); const errs = [];
  p.on('pageerror', (e) => errs.push(e.message));
  p.on('dialog', (d) => { errs.push('unexpected dialog: ' + d.message()); d.dismiss(); });
  p.on('console', (m) => { if (m.type() === 'error' && !/service ?worker|SSL|502|503|Bad Gateway|status of 404|not connected to Asterisk/i.test(m.text())) errs.push(m.text()); });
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
  await api('POST', '/extensions', { number: '101', name: 'Kitchen', codecs: ['ulaw'], max_contacts: 1, voicemail: false, outbound: true });
  await api('POST', '/extensions', { number: '102', name: 'Office', codecs: ['ulaw'], max_contacts: 1, voicemail: false, outbound: true });
  const ct = await api('POST', '/contacts', { name: 'Aunt May', numbers: [{ label: 'mobile', number: '+1 (555) 111-2222' }] });
  check(ct.status === 201 || ct.status === 200, 'contact created -> ' + ct.status);

  // Overview: live calls (Asterisk is off in this test), today, recent.
  await p.goto(URL + '/#/');
  await p.getByRole('heading', { name: 'Live calls' }).waitFor();
  await p.getByText('Asterisk is offline, so live calls can’t be shown.').waitFor();
  check(true, 'live calls explain when Asterisk is offline');
  const today = p.locator('a.stat', { hasText: 'Missed' });
  const sameDay = new Date(now - 45 * 60e3).toDateString() === new Date(now).toDateString();
  if (sameDay) {
    check((await p.locator('a.stat').filter({ has: p.locator('.l', { hasText: /^Calls$/ }) }).locator('.n').textContent()) === '5', 'today counts all 5 calls');
    check((await today.locator('.n').textContent()) === '2', 'missed counts the missed call and the voicemail');
  }
  const recent = p.locator('table').filter({ hasText: 'Aunt May' });
  check(await recent.count() === 1, 'recent calls show the contact name for a known number');
  check(await p.getByRole('cell', { name: /Kitchen 101/ }).count() >= 1, 'recent calls show extension names');
  await shot('calls-dashboard');

  // History page
  await p.getByRole('link', { name: 'Call history' }).first().click();
  await p.getByRole('heading', { name: 'Call history' }).waitFor();
  await p.getByText('5 calls').waitFor();
  check(await p.locator('tbody tr').count() === 5, 'history lists every seeded call');
  check(await p.getByText('<img src=x onerror=alert(1)>').count() === 1, 'a hostile caller name is shown as text');
  check(await p.locator('img[src=x]').count() === 0, 'no injected image element');
  await p.getByLabel('Search calls').fill('may');
  await p.getByText('1 call', { exact: true }).waitFor();
  check(await p.locator('tbody tr').count() === 1, 'search finds a call by contact name');
  await p.getByLabel('Search calls').fill('3334');
  await p.getByText('2 calls').waitFor();
  check(true, 'search by part of a number');
  await p.getByLabel('Search calls').fill('');
  await p.getByLabel('Result').selectOption('voicemail');
  await p.getByText('1 call', { exact: true }).waitFor();
  check(true, 'filter by result');
  await p.getByLabel('Result').selectOption('');
  await p.getByLabel('Call type').selectOption('out');
  await p.getByText('1 call', { exact: true }).waitFor();
  check(await p.getByRole('cell', { name: '18005550199' }).count() === 1, 'filter by direction');
  await p.getByLabel('Call type').selectOption('');
  await p.getByText('5 calls').waitFor();
  await shot('calls-history');

  const href = await p.getByRole('link', { name: 'Export CSV' }).getAttribute('href');
  const csv = await p.evaluate(async (u) => { const r = await fetch(u); return { ct: r.headers.get('content-type'), text: await r.text() }; }, href);
  check(csv.ct.startsWith('text/csv') && csv.text.split('\n').filter(Boolean).length === 6, 'CSV export has a header and 5 rows');
  check(csv.text.includes('Aunt May') && csv.text.includes('Kitchen'), 'CSV uses contact and extension names');

  await p.getByRole('button', { name: 'Delete all' }).click();
  await p.getByRole('dialog').getByRole('button', { name: 'Delete all' }).click();
  await p.getByText('No calls match').waitFor();
  check(fs.readdirSync(DIR).length === 0, 'Delete all removes the history files');

  // iPhone layout
  const m = await b.newContext({ ...devices['iPhone 14'], ignoreHTTPSErrors: true, storageState: await ctx.storageState() });
  const mp = await m.newPage();
  for (const r of ['calls', '']) {
    await mp.goto(URL + '/#/' + r);
    await mp.waitForSelector('.page-head');
    await mp.waitForTimeout(300);
    const over = await mp.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
    check(over <= 1, `#/${r} fits an iPhone screen (${over})`);
  }
  await m.close();

  check(!errs.length, 'no page errors' + (errs.length ? ': ' + errs.join(' | ') : ''));
  await b.close();
  console.log(fails ? `${fails} FAILED` : 'ALL PASSED');
  process.exit(fails ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
