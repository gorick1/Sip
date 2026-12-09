// Browser test for the Doorbells page. Run it against a FRESH test install
// (Asterisk not needed):
//   SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_SETUP_TOKEN_FILE=/var/lib/sipdeck/setup-token \
//   SIPDECK_PROV=http://127.0.0.1:8088 node test/e2e/doors.js
// SIPDECK_SHOTS=/some/dir saves screenshots.
const { chromium, devices } = require('playwright');
const fs = require('fs');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const PROV = process.env.SIPDECK_PROV || '';
const TOKEN = fs.readFileSync(process.env.SIPDECK_SETUP_TOKEN_FILE, 'utf8').trim();
const SHOTS = process.env.SIPDECK_SHOTS || ''; let fails = 0;

// Seed the visit log before the server first reads it: one answered visit
// with a transcript and a picture, one missed.
const VISITS = require('path').join(require('path').dirname(process.env.SIPDECK_SETUP_TOKEN_FILE), 'visits');
fs.mkdirSync(VISITS, { recursive: true, mode: 0o700 });
const t0 = new Date(Date.now() - 3600e3);
const iso = (s) => new Date(t0.getTime() + s * 1000).toISOString();
fs.writeFileSync(`${VISITS}/aaaaaaaaaaaaaaa1.json`, JSON.stringify({ id: 'aaaaaaaaaaaaaaa1', door: '0123456789abcdef', door_name: 'Front Door', kind: 'ring', via: 'Webhook',
  time: iso(0), ring_seconds: 30, answered: iso(4), answered_by: 'Kitchen (101)', ended: iso(46), unlocked: true, snapshot: true, transcribe: true, pending: 0,
  lines: [{ at: 0.9, who: 'visitor', text: 'Hi, I have a parcel for Sam.' }, { at: 6.5, who: 'you', text: 'Leave it on the porch, thanks! <img src=x onerror=alert(1)>' }] }));
fs.writeFileSync(`${VISITS}/aaaaaaaaaaaaaaa1.jpg`, Buffer.from('/9j/4AAQSkZJRgABAgAAAQABAAD//gAQTGF2YzYwLjMxLjEwMgD/2wBDAAgEBAQEBAUFBQUFBQYGBgYGBgYGBgYGBgYHBwcICAgHBwcGBgcHCAgICAkJCQgICAgJCQoKCgwMCwsODg4RERT/xABMAAEBAAAAAAAAAAAAAAAAAAAABgEBAQAAAAAAAAAAAAAAAAAABgcQAQAAAAAAAAAAAAAAAAAAAAARAQAAAAAAAAAAAAAAAAAAAAD/wAARCAAIABADASIAAhEAAxEA/9oADAMBAAIRAxEAPwCtAR06f//Z', 'base64'));
fs.writeFileSync(`${VISITS}/aaaaaaaaaaaaaaa2.json`, JSON.stringify({ id: 'aaaaaaaaaaaaaaa2', door: '0123456789abcdef', door_name: 'Front Door', kind: 'ring', via: 'Doorbell button (binary_sensor.front_door_visitor)',
  time: iso(-600), ring_seconds: 30, ended: iso(-560), unlocked: false, snapshot: false, transcribe: false, pending: 0, lines: [] }));
const check = (ok, m) => { console.log((ok ? 'PASS ' : 'FAIL ') + m); if (!ok) fails++; };

(async () => {
  const host = new globalThis.URL(URL).hostname;
  const b = await chromium.launch({ ...(process.env.HTTPS_PROXY ? { proxy: { server: process.env.HTTPS_PROXY, bypass: host } } : {}) });
  const ctx = await b.newContext({ viewport: { width: 1280, height: 900 }, ignoreHTTPSErrors: true });
  const p = await ctx.newPage(); const errs = [];
  p.on('pageerror', (e) => errs.push(e.message));
  p.on('console', (m) => { if (m.type() === 'error' && !/service ?worker|SSL|502|503|Bad Gateway|status of 422|status of 404|not connected to Asterisk/i.test(m.text())) errs.push(m.text()); });
  await p.goto(URL + '/');
  await p.getByLabel('Setup token').fill(TOKEN);
  await p.getByLabel('Admin username').fill('garrett');
  await p.getByLabel('Password').fill('correct horse battery');
  await p.getByRole('button', { name: 'Create admin' }).click();
  await p.waitForSelector('.content');
  const api = (m, path, body) => p.evaluate(async ([m, path, body]) => {
    const s = await (await fetch('/api/session')).json();
    const r = await fetch('/api' + path, { method: m, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf }, body: body ? JSON.stringify(body) : undefined });
    return { status: r.status, body: r.status === 204 ? null : await r.json() };
  }, [m, path, body]);
  const shot = async (n) => { if (SHOTS) await p.screenshot({ path: `${SHOTS}/${n}.png` }); };
  await api('PUT', '/settings', { ...(await api('GET', '/settings')).body, pbx_host: '127.0.0.1' });
  const kitchen = (await api('POST', '/extensions', { number: '101', name: 'Kitchen', codecs: ['ulaw'], max_contacts: 1, voicemail: false, outbound: false })).body;

  await p.goto(URL + '/#/doors');
  await p.getByRole('heading', { name: 'Doorbells' }).waitFor();
  check(await p.getByText('No doorbells yet').isVisible(), 'empty state explains what you need');
  await p.getByRole('button', { name: 'Add doorbell' }).click();
  const dlg = p.getByRole('dialog', { name: 'Add a doorbell' });
  check(await dlg.getByLabel('Name (shown on the phones)').inputValue() === 'Front Door' && await dlg.getByLabel('Dial to talk at the door').inputValue() === '199', 'sensible defaults (Front Door, 199)');
  await dlg.getByLabel('Doorbell IP address').fill('127.0.0.1');
  await dlg.getByLabel('RTSP port').fill('1');
  await dlg.getByLabel('Password', { exact: true }).fill('door-pass!123');
  await dlg.getByLabel('Home Assistant doorbell sensor').fill('binary_sensor.front_door_visitor');
  await dlg.getByLabel('Open the door with').fill('lock.front_door');
  await shot('door-add');
  await dlg.getByRole('button', { name: 'Save' }).click();
  await p.getByRole('row', { name: /Front Door/ }).waitFor();
  const list = (await api('GET', '/doorbells')).body;
  const d = list[0];
  check(list.length === 1 && d.password === '••••••••' && d.hook_key.length === 32 && d.ring.type === 'extension' && d.ring.target === kitchen.id && d.talk && d.unlock_key === '#',
    'doorbell saved; password masked; webhook key made; rings the phone');
  check((await api('GET', '/status')).body.dirty === true, 'doorbell asks to apply changes');
  check(await p.getByRole('row', { name: /Front Door/ }).getByText('Phone: Kitchen (101)').isVisible(), 'list shows who it rings');

  // Editing without retyping the password keeps it.
  await p.getByRole('row', { name: /Front Door/ }).getByRole('button', { name: 'Edit' }).click();
  const ed = p.getByRole('dialog', { name: 'Edit Front Door' });
  await ed.getByLabel('Ring for (seconds)').fill('20');
  await ed.getByRole('button', { name: 'Save' }).click();
  await p.getByRole('dialog').waitFor({ state: 'detached' });
  const d2 = (await api('GET', '/doorbells')).body[0];
  check(d2.ring_seconds === 20 && d2.hook_key === d.hook_key, 'edit keeps the webhook key');

  // Bad values are refused with a clear message.
  const bad = await api('POST', '/doorbells', { ...d2, id: undefined, name: 'Back', number: '198', host: 'x;rm -rf', password: '••••••••' });
  check(bad.status === 422 && /address/.test(bad.body.error), 'bad doorbell address refused: ' + (bad.body && bad.body.error));
  const clash = await api('POST', '/doorbells', { name: 'Back', number: '101', host: '127.0.0.1', username: 'admin', password: 'x', ring: d2.ring, talk: true });
  check(clash.status === 422 && /already used/.test(clash.body.error), 'number clash with an extension refused');

  // Test: nothing listens on port 1, so it says it couldn't connect.
  await p.getByRole('row', { name: /Front Door/ }).getByRole('button', { name: 'Test' }).click();
  const t = p.getByRole('dialog', { name: 'Test Front Door' });
  await t.getByText(/can't reach the doorbell|Couldn’t connect/).first().waitFor();
  check(true, 'test reports an unreachable doorbell');
  await t.getByText('Webhook address (for other automations)').click();
  const url = await t.locator('code.mono').first().textContent();
  check(url === `http://127.0.0.1:${new globalThis.URL(PROV || 'http://x:8088').port}/hooks/door/${d.hook_key}` || (!PROV && url.includes('/hooks/door/' + d.hook_key)), 'webhook address shown: ' + url);
  check(await t.getByText('rest_command:').isVisible(), 'ready-made Home Assistant rest_command');
  await shot('door-test');
  await t.getByRole('button', { name: 'Close' }).click();

  if (PROV) {
    const post = (u) => fetch(u, { method: 'POST' }).then((r) => r.status).catch((e) => 'err ' + e.message);
    check(await post(`${PROV}/hooks/door/${d.hook_key}`) === 204, 'webhook with the right key accepted');
    check(await post(`${PROV}/hooks/door/${'x'.repeat(32)}`) === 404, 'webhook with a wrong key refused');
    const st = await fetch(`${PROV}/hooks/door/${d.hook_key}`).then((r) => r.status);
    check(st !== 204, 'webhook needs POST (GET does not ring) -> ' + st);
    await p.reload();
    await p.getByRole('row', { name: /Front Door/ }).getByText(/Asterisk|AMI|not connected/i).first().waitFor({ timeout: 5000 }).catch(() => {});
    check(await p.getByRole('row', { name: /Front Door/ }).locator('.note.warn').count() === 1, 'a press that could not ring shows the error on the row');
  }

  // Visit log
  await p.getByRole('heading', { name: 'Visits' }).waitFor();
  const cards = p.locator('.visit');
  await cards.first().waitFor();
  check(await cards.count() === 2, 'visit log lists the seeded visits');
  const first = cards.first();
  check(await first.getByText('Answered by Kitchen (101)').isVisible() && await first.getByText('Door opened').isVisible() && await first.getByText('0:42').isVisible(), 'answered visit shows who, how long, door opened');
  check(await first.locator('.chat li.visitor').getByText('Hi, I have a parcel for Sam.').isVisible() && await first.locator('.chat li.you .who').innerText() === 'You · 0:07', 'transcript shows both sides with times');
  check(await first.getByText('<img src=x onerror=alert(1)>', { exact: false }).isVisible() && await p.locator('.chat img').count() === 0, 'transcript text is shown as text, not HTML');
  await p.waitForFunction(() => document.querySelector('img.visitpic')?.complete);
  check(await p.evaluate(() => document.querySelector('img.visitpic').naturalWidth) > 0, 'visit snapshot loads');
  check(await cards.nth(1).getByText('Missed').isVisible(), 'unanswered visit shows Missed');
  const st2 = (path) => p.evaluate((path) => fetch('/api' + path).then((r) => r.status), path);
  check(await st2('/visits/aaaaaaaaaaaaaaa1/snapshot') === 200 && await st2('/visits/..%2Fsetup-token/snapshot') === 404, 'snapshot by id only');
  await cards.nth(1).getByRole('button', { name: 'Delete this visit' }).click();
  await p.waitForFunction(() => document.querySelectorAll('.visit').length === 1);
  check(!fs.existsSync(`${VISITS}/aaaaaaaaaaaaaaa2.json`), 'deleting a visit removes its file');
  await p.getByRole('button', { name: 'Delete all' }).click();
  await p.getByRole('dialog').getByRole('button', { name: 'Delete all' }).click();
  await p.getByText('No visits yet').waitFor();
  check(!fs.existsSync(`${VISITS}/aaaaaaaaaaaaaaa1.jpg`), 'Delete all removes pictures too');

  // Live view of an unreachable doorbell: a clear message, and closing stops it.
  await p.getByRole('row', { name: /Front Door/ }).getByRole('button', { name: 'Watch' }).click();
  const live = p.getByRole('dialog', { name: /live/ });
  await live.getByText('Couldn’t get video from the doorbell').waitFor({ timeout: 20000 });
  check(true, 'live view explains when there is no video');
  await live.getByRole('button', { name: 'Done' }).click();
  check(await p.getByRole('dialog').count() === 0, 'live view closes');

  // Ring now without Asterisk: a clear error, no crash.
  await p.getByRole('row', { name: /Front Door/ }).getByRole('button', { name: 'Ring now' }).click();
  await p.locator('.toast').first().waitFor();
  check(true, 'Ring now answers (toast)');

  // Delete
  await p.getByRole('button', { name: 'Delete Front Door' }).click();
  await p.getByRole('dialog').getByRole('button', { name: 'Delete' }).click();
  await p.getByText('No doorbells yet').waitFor();
  check(true, 'doorbell deleted');

  // iPhone layout
  const m = await b.newContext({ ...devices['iPhone 14'], ignoreHTTPSErrors: true, storageState: await ctx.storageState() });
  const mp = await m.newPage();
  await mp.goto(URL + '/#/doors');
  await mp.getByRole('heading', { name: 'Doorbells' }).waitFor();
  const over = await mp.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  check(over <= 1, 'doorbells fits an iPhone screen');
  await m.close();

  check(!errs.length, 'no page errors' + (errs.length ? ': ' + errs.join(' | ') : ''));
  await b.close();
  console.log(fails ? `${fails} FAILED` : 'ALL PASSED');
  process.exit(fails ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
