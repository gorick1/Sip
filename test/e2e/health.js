// Browser test for the Health page and alerts. Run it against a FRESH test
// install WITHOUT Asterisk running (the test waits for the "Asterisk isn't
// answering" alert, about 2 minutes) and the fake SMTP server:
//   go run ./test/fakesmtp -addr 127.0.0.1:2526 -dir /tmp/mails &
//   SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_SETUP_TOKEN_FILE=/var/lib/sipdeck/setup-token \
//   SIPDECK_SMTP_PORT=2526 SIPDECK_SMTP_DIR=/tmp/mails node test/e2e/health.js
// A fake Home Assistant (webhook, services, notify) runs inside the test.
const { chromium, devices } = require('playwright');
const fs = require('fs');
const http = require('http');
const path = require('path');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const TOKEN = fs.readFileSync(process.env.SIPDECK_SETUP_TOKEN_FILE, 'utf8').trim();
const DATA = path.dirname(process.env.SIPDECK_SETUP_TOKEN_FILE);
const SMTP_PORT = Number(process.env.SIPDECK_SMTP_PORT || 2526);
const SMTP_DIR = process.env.SIPDECK_SMTP_DIR;
const HA_PORT = 18123;
let fails = 0;
const check = (ok, m) => { console.log((ok ? 'PASS ' : 'FAIL ') + m); if (!ok) fails++; };
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const until = async (fn, ms) => { const end = Date.now() + ms; while (Date.now() < end) { const v = fn(); if (v) return v; await sleep(500); } return null; };
const mails = () => fs.readdirSync(SMTP_DIR).filter((f) => f.endsWith('.eml'));

// Fake Home Assistant.
const hooks = [], pushes = [];
const ha = http.createServer((req, res) => {
  let body = '';
  req.on('data', (d) => { body += d; });
  req.on('end', () => {
    const json = (o) => { res.writeHead(200, { 'Content-Type': 'application/json' }); res.end(JSON.stringify(o)); };
    if (req.method === 'POST' && req.url === '/api/webhook/sipdeck_events') { hooks.push(JSON.parse(body)); return json({}); }
    if (req.headers.authorization !== 'Bearer ha-token-0123456789abcdef') { res.writeHead(401); return res.end(); }
    if (req.url === '/api/') return json({ message: 'API running.' });
    if (req.url === '/api/services') return json([{ domain: 'light', services: { turn_on: {} } }, { domain: 'notify', services: { mobile_app_alex_iphone: {}, persistent_notification: {}, family: {} } }]);
    if (req.method === 'POST' && req.url === '/api/services/notify/mobile_app_alex_iphone') { pushes.push(JSON.parse(body)); return json([]); }
    res.writeHead(404); res.end();
  });
});

(async () => {
  for (const f of fs.readdirSync(SMTP_DIR)) fs.unlinkSync(path.join(SMTP_DIR, f));
  await new Promise((r) => ha.listen(HA_PORT, '127.0.0.1', r));
  const host = new globalThis.URL(URL).hostname;
  const b = await chromium.launch({ ...(process.env.HTTPS_PROXY ? { proxy: { server: process.env.HTTPS_PROXY, bypass: host + ',127.0.0.1' } } : {}) });
  const ctx = await b.newContext({ viewport: { width: 1280, height: 900 }, ignoreHTTPSErrors: true });
  const p = await ctx.newPage(); const errs = [];
  p.on('pageerror', (e) => errs.push(e.message));
  p.on('dialog', (d) => { errs.push('unexpected dialog: ' + d.message()); d.dismiss(); });
  p.on('console', (m) => { if (m.type() === 'error' && !/service ?worker|SSL|502|503|status of 4\d\d|not connected to Asterisk/i.test(m.text())) errs.push(m.text()); });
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

  // Defaults and validation.
  const h0 = (await api('GET', '/health')).body;
  check(h0.alerts.enabled && h0.alerts.webhook && h0.alerts.phones_offline && !h0.alerts.warnings, 'alert defaults: on, webhook, phones offline, no warnings');
  check(!h0.ha_ready && !h0.mail_ready, 'nothing set up yet');
  check(h0.system.cpus > 0 && h0.system.mem_total > 0 && h0.system.hostname, 'system facts');
  const ids = h0.health.checks.map((c) => c.id);
  check(ids.includes('asterisk') && ids.includes('trunks') && ids.some((i) => i.startsWith('disk-')) && ids.includes('backup') && ids.includes('cert'), 'checks: asterisk, trunks, disk, backup, certificate (' + ids.join(' ') + ')');
  check(h0.health.checks.find((c) => c.id === 'asterisk').level === 'bad', 'Asterisk not running shows as a problem');
  check((await api('PUT', '/health/alerts', { ...h0.alerts, notify: 'light.turn_on' })).status === 422, 'a non-notify service is refused');
  check((await api('PUT', '/health/alerts', { ...h0.alerts, notify: 'notify.x\nnotify.y' })).status === 422, 'service with a line break refused');
  check((await api('PUT', '/health/alerts', { ...h0.alerts, email: 'me@example.com' })).status === 422, 'e-mail alerts need a mail server');
  check((await api('PUT', '/health/alerts', { ...h0.alerts, email: 'a@b.co\r\nBcc: x@y.co' })).status === 422, 'address with a line break refused');
  check((await api('PUT', '/health/alerts', { ...h0.alerts, sneaky: 1 })).status === 400, 'unknown fields refused');
  check((await api('GET', '/health/notify-services')).status === 502, 'notify services need Home Assistant');

  // Connect the fake Home Assistant and a mail server.
  const set = (await api('GET', '/settings')).body;
  const r1 = await api('PUT', '/settings', { ...set, ha_url: `http://127.0.0.1:${HA_PORT}`, ha_token: 'ha-token-0123456789abcdef', ha_webhook_url: `http://127.0.0.1:${HA_PORT}/api/webhook/sipdeck_events` });
  check(r1.status === 200, 'Home Assistant address, token and webhook saved');
  const m = (await api('GET', '/mail')).body.settings;
  check((await api('PUT', '/mail', { ...m, host: '127.0.0.1', port: SMTP_PORT, security: 'none', from: 'pbx@example.com' })).status === 200, 'mail server set');

  // The page.
  await p.goto(URL + '/#/health');
  await p.locator('.health-hero').waitFor();
  check(await p.title() === 'Health · SipDeck', 'tab title');
  check(/problem/.test(await p.locator('.health-hero h2').textContent()), 'summary counts the problem');
  check(await p.locator('.check-row.lvl-bad', { hasText: 'Asterisk isn’t answering' }).count() === 1 || await p.locator('.check-row.lvl-bad', { hasText: "Asterisk isn't answering" }).count() === 1, 'Asterisk problem listed');
  check(await p.locator('.check-row', { hasText: 'Outside line' }).getAttribute('href') === '#/trunks', 'problems link to the page that fixes them');
  await p.getByRole('button', { name: 'Check now' }).click();
  await p.locator('.check-row', { hasText: 'Home Assistant' }).locator('.c-green').waitFor({ timeout: 15000 });
  check(true, 'Check now: Home Assistant reachable');
  const card = p.locator('#alerts-card');
  const sel = card.getByLabel('Home Assistant notification');
  await p.waitForFunction(() => document.querySelectorAll('#alerts-card select option').length > 2);
  const opts = await sel.locator('option').allTextContents();
  check(opts.includes('Phone: alex_iphone') && opts.includes('Card in Home Assistant') && opts.includes('family') && !opts.some((o) => /turn_on|send_message/.test(o)), 'notify services from Home Assistant: ' + opts.join(', '));
  await sel.selectOption('notify.mobile_app_alex_iphone');
  await card.getByLabel('E-mail address', { exact: true }).fill('alerts@example.com');
  await card.getByRole('button', { name: 'Save' }).click();
  await p.getByText('Alert settings saved').waitFor();
  const saved = (await api('GET', '/health')).body.alerts;
  check(saved.notify === 'notify.mobile_app_alex_iphone' && saved.email === 'alerts@example.com', 'alert destinations saved');

  // Test alert: all three destinations.
  await p.locator('#alerts-card').getByRole('button', { name: 'Send a test alert' }).click();
  await p.locator('#alert-test-result .ok-text').waitFor({ timeout: 20000 });
  const res = await p.locator('#alert-test-result').textContent();
  check(!/null/.test(res) && /Home Assistant webhook/.test(res) && /Home Assistant notification/.test(res) && /e-mail/.test(res), 'test alert sent to all three: ' + res);
  check(hooks.some((x) => x.event === 'health' && x.test === true), 'webhook got the test event');
  const push = pushes.find((x) => x.title === 'SipDeck test alert');
  check(push && push.data?.tag === 'sipdeck-test' && /SipDeck on/.test(push.message), 'phone push with a tag and the box name');
  const got = await until(() => mails().length > 0, 10000);
  const eml = got ? fs.readFileSync(path.join(SMTP_DIR, mails()[0]), 'utf8') : '';
  check(/To: <?alerts@example.com>?/.test(eml) && /Subject: SipDeck test alert/.test(eml), 'test alert e-mailed');
  check((await api('POST', '/health/test')).status === 429, 'test alerts rate-limited');

  // A real problem: Asterisk has been down for over a minute → alert.
  const alert = await until(() => hooks.find((x) => x.event === 'health' && x.check === 'asterisk' && x.level === 'bad' && !x.recovered), 130000);
  check(alert, 'Asterisk down raises a "health" webhook event');
  check(pushes.some((x) => x.title === '⚠️ Asterisk isn\'t answering' && x.data?.tag === 'sipdeck-asterisk'), 'and a phone push');
  await until(() => mails().length > 1, 10000);
  check(mails().length === 2, 'and an e-mail');
  const n = hooks.filter((x) => x.check === 'asterisk').length;
  await sleep(35000);
  check(hooks.filter((x) => x.check === 'asterisk').length === n, 'not repeated while it stays down');

  // History, file, Overview banner.
  await p.goto(URL + '/#/health');
  await p.reload();
  await p.locator('.health-hero').waitFor();
  const hist = await p.locator('#alert-history').textContent();
  check(/Asterisk isn.t answering/.test(hist) && /Test alert/.test(hist) && /Sent to Home Assistant webhook, Home Assistant notification, e-mail/.test(hist), 'recent alerts list both, with where they went');
  const st = fs.statSync(path.join(DATA, 'alerts.jsonl'));
  check((st.mode & 0o777) === 0o600, 'alert history file is 0600');
  check(!fs.readFileSync(path.join(DATA, 'alerts.jsonl'), 'utf8').includes('ha-token-0123456789abcdef'), 'history has no token');
  await p.goto(URL + '/#/dashboard');
  const note = p.locator('a.health-note');
  await note.waitFor();
  check(/1 problem: Asterisk isn.t answering/.test(await note.textContent()) && await note.getAttribute('href') === '#/health', 'Overview shows the problem and links to Health');

  // Turning alerts off stops them (a test still works, but it says so if nothing's set up).
  const cur = (await api('GET', '/health')).body.alerts;
  check((await api('PUT', '/health/alerts', { ...cur, enabled: false, notify: '', email: '', webhook: false })).status === 200, 'alerts turned off');
  await sleep(10500);
  const t2 = (await api('POST', '/health/test')).body;
  check(t2.errors?.length === 1 && /no destination/.test(t2.errors[0]), 'test with nowhere to send says so');

  // Activity log.
  const act = (await api('GET', '/audit?limit=50')).body;
  const acts = JSON.stringify(act);
  check(/Changed alert settings/.test(acts) && /Sent a test alert/.test(acts) && !/health\/check/.test(acts), 'activity log has alert changes, not checks');

  // iPhone.
  const state = await ctx.storageState();
  const ph = await b.newContext({ ...devices['iPhone 14'], ignoreHTTPSErrors: true, storageState: state });
  const pp = await ph.newPage();
  await pp.goto(URL + '/#/health');
  await pp.locator('.health-hero').waitFor();
  check(await pp.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), 'iPhone: no sideways scrolling');
  check(errs.length === 0, 'no page errors: ' + errs.join(' | '));
  await b.close(); ha.close();
  console.log(fails ? `${fails} FAILED` : 'ALL PASSED');
  process.exit(fails ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
