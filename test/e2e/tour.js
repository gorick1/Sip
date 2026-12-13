// Screenshot tour: seeds a realistic home install and captures every page on
// desktop and iPhone, light and dark. Run against a FRESH test install:
//   SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck SIPDECK_SHOTS=/tmp/tour node test/e2e/tour.js
// Also reports page errors, console errors, horizontal overflow and slow pages.
const { chromium, devices } = require('playwright');
const fs = require('fs');
const path = require('path');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const DATA = process.env.SIPDECK_DATA;
const SHOTS = process.env.SIPDECK_SHOTS || '/tmp/tour';
let stopMA = () => {};
const ONLY = (process.env.TOUR_ONLY || '').split(',').filter(Boolean);
fs.mkdirSync(SHOTS, { recursive: true });
const ROUTES = ['dashboard', 'person', 'health', 'extensions', 'phones', 'keyprofiles', 'phonesettings', 'contacts', 'calls', 'flow', 'ringgroups', 'intercom', 'doors',
  'followme', 'screening', 'trunks', 'flow-out', 'featurecodes', 'voice', 'media', 'voicemail', 'wakeup', 'homeassistant', 'accounts', 'security',
  'activity', 'backups', 'settings', 'music', 'more'];

function seedCalls(trunk) {
  const dir = path.join(DATA, 'calls'); fs.mkdirSync(dir, { recursive: true });
  const now = Date.now(); const recs = [];
  const mk = (minsAgo, o) => recs.push({ id: 'seed-' + recs.length, start: new Date(now - minsAgo * 60000).toISOString(), answered: true, duration: 95, talk: 80, direction: 'internal', disposition: 'answered', ...o });
  mk(4, { from: '+15551112222', from_name: 'Mom', to: '100', direction: 'in', trunk, answered_by: '100' });
  mk(35, { from: '101', to: '100', answered_by: '100', talk: 42, duration: 50 });
  mk(80, { from: '+18005550199', from_name: 'Unknown', to: '100', direction: 'in', trunk, answered: false, disposition: 'missed', talk: 0, duration: 25 });
  mk(130, { from: '100', to: '+15553334444', direction: 'out', trunk, talk: 312, duration: 320 });
  mk(200, { from: 'door', from_name: 'Front door', to: '100', direction: 'door', answered_by: '101', talk: 18, duration: 24 });
  mk(1500, { from: '+15556667777', from_name: 'Dentist', to: '100', direction: 'in', trunk, answered: true, disposition: 'voicemail', app: 'VoiceMail', talk: 31 });
  const m = new Date(); const name = `calls-${m.getUTCFullYear()}-${String(m.getUTCMonth() + 1).padStart(2, '0')}.jsonl`;
  fs.writeFileSync(path.join(dir, name), recs.map((r) => JSON.stringify(r)).join('\n') + '\n', { mode: 0o600 });
}

function seedVoicemail() {
  const vm = process.env.SIPDECK_VM_DIR; if (!vm) return;
  const put = (box, folder, n, caller, minsAgo, dur) => {
    const dir = path.join(vm, box, folder); fs.mkdirSync(dir, { recursive: true });
    fs.writeFileSync(path.join(dir, `msg000${n}.txt`), `[message]\ncallerid=${caller}\norigtime=${Math.floor(Date.now() / 1000 - minsAgo * 60)}\nduration=${dur}\n`);
  };
  put('100', 'INBOX', 0, '"Dentist" <+15556667777>', 1500, 31);
  put('101', 'INBOX', 0, '"MOBILE CALLER" <+15551112222>', 50, 12);
  put('100', 'Old', 0, '"" <+15558887777>', 4000, 48);
}

(async () => {
  seedVoicemail();
  seedCalls(''); // before sign-in: call history is read once, on first use
  const host = new globalThis.URL(URL).hostname;
  const b = await chromium.launch({ ...(process.env.HTTPS_PROXY ? { proxy: { server: process.env.HTTPS_PROXY, bypass: host } } : {}) });
  const ctx = await b.newContext({ viewport: { width: 1280, height: 860 }, ignoreHTTPSErrors: true });
  const p = await ctx.newPage();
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
  const must = async (m, pth, body) => { const r = await api(m, pth, body); if (r.status >= 300) console.log('SEED', m, pth, r.status, JSON.stringify(r.body).slice(0, 200)); return r.body; };

  // --- seed ---
  await must('POST', '/wizard/done'); // so the overview shows, not guided setup
  await must('PUT', '/settings', { ...(await api('GET', '/settings')).body, pbx_host: '192.168.1.10' });
  const ext = async (number, name, o = {}) => must('POST', '/extensions', { number, name, codecs: ['g722', 'ulaw'], max_contacts: 1, voicemail: true, outbound: true, pickup_group: 1, ...o });
  const kitchen = await ext('100', 'Kitchen', { email: 'family@example.com' });
  const office = await ext('101', 'Office');
  const garage = await ext('102', 'Garage', { voicemail: false, outbound: false });
  await ext('103', 'Bedroom', { max_contacts: 2 });
  await ext('110', 'Alex iPhone', { max_contacts: 3 });
  await must('POST', '/trunks', { name: 'Main line', kind: 'telnyx', host: 'sip.telnyx.com', port: 5060, transport: 'udp', username: 'homeline', secret: 'Sup3rSecretTrunkPass', register: true, from_domain: 'sip.telnyx.com', caller_id_num: '+15550100100', e164: true, match: ['sip.telnyx.com'], headers: [], codecs: ['ulaw'], enabled: true });
  const tr = (await api('GET', '/trunks')).body;
  if (tr[0]) await must('POST', '/outbound', { name: 'US calls', patterns: ['NXXNXXXXXX', '1NXXNXXXXXX', '911'], trunks: [tr[0].id], strip: 0, prepend: '' });
  const rg = await must('POST', '/ringgroups', { number: '600', name: 'Whole house', ring_seconds: 25, members: [kitchen?.id, office?.id].filter(Boolean) });
  if (rg) await must('POST', '/inbound', { name: 'Home number', did: '+15550100100', dest: { type: 'ringgroup', target: rg.id } });
  for (const [n, num] of [['Mom', '+15551112222'], ['Dentist', '+15556667777'], ['Pizza place', '+15554443333'], ['School office', '+15559998888']]) await must('POST', '/contacts', { name: n, numbers: [{ label: 'mobile', number: num }] });
  await must('POST', '/phones', { name: 'Kitchen T48', mac: '805ec0112233', vendor: 'yealink', model: 'T48U', extension_id: kitchen?.id || '' });
  await must('POST', '/phones', { name: 'Office T46', mac: '805ec0445566', vendor: 'yealink', model: 'T46U', extension_id: office?.id || '' });
  const pgAll = await must('POST', '/pagegroups', { number: '800', name: 'All phones', members: [kitchen?.id, office?.id, garage?.id].filter(Boolean) });
  if (process.env.SIPDECK_FAKEMA && pgAll) {
    // A fake Music Assistant (test/fakema), so the Music page shows live speakers.
    const ma = require('child_process').spawn(process.env.SIPDECK_FAKEMA, ['-token', 'ma-token-abcdefghijklmnopqrstuvwxyz'], { stdio: 'ignore' });
    ma.unref(); stopMA = () => ma.kill();
    await new Promise((r) => setTimeout(r, 500));
    await must('PUT', '/music', { enabled: true, url: 'http://127.0.0.1:18095', token: 'ma-token-abcdefghijklmnopqrstuvwxyz', server: '127.0.0.1:13483',
      speakers: [{ name: 'Whole house', page_group: pgAll.id }] });
  }
  await must('POST', '/apply');

  // --- tour ---
  const problems = [];
  const variants = [
    { name: 'desktop', opts: { viewport: { width: 1280, height: 860 } } },
    { name: 'desktop-dark', opts: { viewport: { width: 1280, height: 860 }, colorScheme: 'dark' } },
    { name: 'iphone', opts: { ...devices['iPhone 14'], deviceScaleFactor: 1 } },
    { name: 'iphone-dark', opts: { ...devices['iPhone 14'], deviceScaleFactor: 1, colorScheme: 'dark' } },
  ];
  const state = await ctx.storageState();
  for (const v of variants) {
    const c = await b.newContext({ ...v.opts, ignoreHTTPSErrors: true, storageState: state });
    const pg = await c.newPage();
    const errs = [];
    pg.on('pageerror', (e) => errs.push('pageerror: ' + e.message));
    pg.on('console', (m) => { if (m.type() === 'error' && !/service ?worker|SSL|502|503|status of 4\d\d|not connected to Asterisk|Failed to load resource/i.test(m.text())) errs.push('console: ' + m.text()); });
    for (const r of ROUTES) {
      if (ONLY.length && !ONLY.includes(r)) continue;
      if (r === 'more' && !v.name.startsWith('iphone')) continue;
      errs.length = 0;
      const t0 = Date.now();
      await pg.evaluate((side) => sessionStorage.setItem('flowSide', side), r === 'flow-out' ? 'out' : 'in').catch(() => {});
      await pg.goto(URL + '/#/' + (r === 'flow-out' ? 'flow' : r === 'person' ? 'person/' + kitchen.id : r));
      await pg.waitForSelector('.content h1, .content .page-head', { timeout: 8000 }).catch(() => errs.push('no heading'));
      await pg.waitForLoadState('networkidle').catch(() => {});
      await pg.waitForTimeout(250);
      const ms = Date.now() - t0;
      const over = await pg.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
      if (over > 1) problems.push(`${v.name} ${r}: horizontal overflow ${over}px`);
      if (ms > 2500) problems.push(`${v.name} ${r}: slow (${ms} ms)`);
      for (const e of errs) problems.push(`${v.name} ${r}: ${e}`);
      const tall = await pg.evaluate(() => document.documentElement.scrollHeight);
      const vw = pg.viewportSize().width;
      await pg.screenshot({ path: path.join(SHOTS, `${r}-${v.name}.png`), fullPage: true, clip: { x: 0, y: 0, width: vw, height: Math.min(tall, vw < 600 ? 1700 : 2400) } });
    }
    await c.close();
  }
  console.log(problems.length ? problems.join('\n') : 'no problems found');
  await b.close();
  stopMA();
})().catch((e) => { console.error(e); process.exit(1); });
