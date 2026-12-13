// Browser test for the Overview's house panel, a person's page and the
// voicemail inbox. Asterisk isn't needed: what it would report is faked in the
// browser. Run against a FRESH test install:
//   SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck SIPDECK_VM_DIR=/var/spool/asterisk/voicemail/sipdeck node test/e2e/house.js
const { chromium, devices } = require('playwright');
const fs = require('fs');
const path = require('path');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const DATA = process.env.SIPDECK_DATA;
const VM = process.env.SIPDECK_VM_DIR;
const SHOTS = process.env.SIPDECK_SHOTS;
if (!DATA || !VM) { console.error('set SIPDECK_DATA and SIPDECK_VM_DIR'); process.exit(2); }
let fails = 0;
const check = (ok, msg) => { console.log((ok ? 'PASS ' : 'FAIL ') + msg); if (!ok) fails++; };

const now = Date.now();
const call = (id, mins, o) => ({ id, start: new Date(now - mins * 60e3).toISOString(), answered: false, duration: 20, talk: 0, direction: 'in', disposition: 'missed', to: '100', ...o });
const leave = (box, folder, n, caller, minsAgo, dur) => {
  const dir = path.join(VM, box, folder); fs.mkdirSync(dir, { recursive: true });
  const base = path.join(dir, `msg000${n}`);
  fs.writeFileSync(base + '.txt', `[message]\ncallerid=${caller}\norigtime=${Math.floor(now / 1000 - minsAgo * 60)}\nduration=${dur}\n`);
  const pcm = Buffer.alloc(16000); const head = Buffer.alloc(44);
  head.write('RIFF', 0); head.writeUInt32LE(36 + pcm.length, 4); head.write('WAVEfmt ', 8); head.writeUInt32LE(16, 16); head.writeUInt16LE(1, 20); head.writeUInt16LE(1, 22);
  head.writeUInt32LE(8000, 24); head.writeUInt32LE(16000, 28); head.writeUInt16LE(2, 32); head.writeUInt16LE(16, 34); head.write('data', 36); head.writeUInt32LE(pcm.length, 40);
  fs.writeFileSync(base + '.wav', Buffer.concat([head, pcm]));
};

(async () => {
  const dir = path.join(DATA, 'calls'); fs.mkdirSync(dir, { recursive: true });
  const m = new Date(); // history is kept in one file per UTC month
  fs.writeFileSync(path.join(dir, `calls-${m.getUTCFullYear()}-${String(m.getUTCMonth() + 1).padStart(2, '0')}.jsonl`), [
    call('h1', 30, { from: '+18005550199' }), call('h2', 20, { from: '+18005550199' }), call('h3', 10, { from: '+15551112222' }),
    call('h4', 5, { from: '101', to: '100', direction: 'internal', disposition: 'answered', answered: true, talk: 9, answered_by: '100' })].map((r) => JSON.stringify(r)).join('\n') + '\n', { mode: 0o600 });
  leave('100', 'INBOX', 0, '"MOBILE CALLER" <+15551112222>', 60, 12);
  leave('101', 'INBOX', 0, '"<img src=x onerror=alert(1)>" <+15556667777>', 30, 31);
  leave('100', 'Old', 0, '"" <+15558887777>', 4000, 48);

  const b = await chromium.launch();
  const ctx = await b.newContext({ viewport: { width: 1280, height: 900 }, ignoreHTTPSErrors: true });
  const p = await ctx.newPage();
  const errors = [];
  p.on('pageerror', (e) => errors.push(e.message));
  const shot = async (n, pg = p) => { if (SHOTS) await pg.screenshot({ path: `${SHOTS}/${n}.png`, fullPage: true }); };

  // What Asterisk would say. null = leave the real answer alone.
  let fake = null;
  const wire = async (c) => {
    await c.route('**/api/status', async (r) => {
      const res = await r.fetch(); const s = await res.json().catch(() => ({}));
      if (fake && res.ok()) Object.assign(s, { asterisk: true, health: { problems: 0, warnings: 0, items: [] }, contacts: fake.on.map((x) => ({ endpoint: x, status: 'Reachable' })), registrations: fake.regs });
      await r.fulfill({ response: res, json: s });
    });
    await c.route('**/api/live', async (r) => (fake ? r.fulfill({ json: { connected: true, calls: fake.calls } }) : r.continue()));
  };
  await wire(ctx);

  await p.goto(URL + '/');
  await p.getByLabel('Username').fill('garrett');
  await p.getByLabel('Password').fill('correct horse battery');
  await p.getByRole('button', { name: 'Create account' }).click();
  await p.waitForSelector('.content');
  const api = (mth, pth, body) => p.evaluate(async ([mth, pth, body]) => {
    const s = await (await fetch('/api/session')).json();
    const r = await fetch('/api' + pth, { method: mth, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf }, body: body ? JSON.stringify(body) : undefined });
    return { status: r.status, body: r.status === 204 ? null : await r.json().catch(() => null) };
  }, [mth, pth, body]);
  await api('POST', '/wizard/done');
  const ext = async (number, name) => (await api('POST', '/extensions', { number, name, codecs: ['ulaw'], max_contacts: 1, voicemail: true, outbound: true })).body;
  const kitchen = await ext('100', 'Kitchen'); const office = await ext('101', 'Office'); await ext('102', 'Garage');
  await api('POST', '/contacts', { name: 'Mom', numbers: [{ label: 'mobile', number: '+15551112222' }] });
  const phone = (await api('POST', '/phones', { name: 'Office T46', mac: '805ec0445566', vendor: 'yealink', model: 'T46U', extension_id: office.id })).body;
  const trunk = (await api('POST', '/trunks', { name: 'Main line', kind: 'telnyx', host: 'sip.telnyx.com', port: 5060, transport: 'udp', username: 'homeline', secret: 'Sup3rSecretTrunkPass', register: true, caller_id_num: '+12125550100', codecs: ['ulaw'], enabled: true })).body;

  await api('POST', '/outbound', { name: 'US calls', patterns: ['NXXNXXXXXX', '1NXXNXXXXXX'], trunks: [trunk.id], strip: 0, prepend: '' });

  // ---- phone system off ----
  await p.goto(URL + '/#/dashboard'); await p.reload();
  await p.getByRole('heading', { name: 'The phone system is off' }).waitFor();
  check(await p.locator('.linekey[data-lamp=off]').count() === 3, 'with the phone system off every lamp is out');
  check(await p.locator('.attn-health').count() >= 1, 'and the list says what to fix');

  // ---- calls ----
  const chan = (endpoint, o) => ({ channel: `PJSIP/${endpoint}-00000001`, endpoint, number: endpoint, state: 'Up', app: 'Dial', bridged: true, seconds: 80, ...o });
  const talk = { id: '1.1', direction: 'in', seconds: 80, channels: [chan('trunk-' + trunk.id, { number: '+15551112222', label: 'Mom' }), chan('100', { connected: '+15551112222', connected_label: 'Mom', app: 'AppDial' })] };
  fake = { on: ['100', '102'], regs: { ['trunk-' + trunk.id]: 'Registered' }, calls: [talk] };
  await p.reload();
  await p.getByRole('heading', { name: 'Kitchen is on a call' }).waitFor();
  const key = (n) => p.locator(`.linekey[data-ext="${n}"]`);
  check(await key('100').getAttribute('data-lamp') === 'busy' && /Talking to Mom, 1:2\d/.test(await key('100').innerText()), 'a key shows who they are talking to, and for how long');
  check(await key('102').getAttribute('data-lamp') === 'ready' && /Ready/.test(await key('102').innerText()), 'a connected phone is ready');
  check(await key('101').getAttribute('data-lamp') === 'off' && /Not connected/.test(await key('101').innerText()), 'a missing one is not connected');
  check(/Your number, \(212\) 555-0100, is working\./.test(await p.locator('.house-head').innerText()), 'the number and its state are in a sentence');
  check(await p.getByRole('button', { name: 'Hang up' }).isVisible() && await p.getByRole('button', { name: 'Transfer' }).isVisible(), 'the call can be moved or ended');
  await p.getByRole('button', { name: 'Transfer' }).focus();
  await p.waitForTimeout(4500);
  check(await p.evaluate(() => document.activeElement.textContent) === 'Transfer', 'refreshing keeps the keyboard where it was');

  const rows = p.locator('.attn');
  check(await rows.filter({ hasText: 'Office’s phone isn’t connected' }).getByRole('link', { name: 'Fix' }).getAttribute('href') === '#/person/' + office.id, 'a disconnected desk phone has a Fix link');
  check(await p.locator('.attn', { hasText: 'Garage' }).count() === 0, 'someone with no desk phone is not a problem');
  check(await rows.filter({ hasText: 'Mom left Kitchen a message' }).count() === 1, 'a voicemail uses the contact’s name');
  check(await p.locator('.content img').count() === 0, 'a hostile caller name stays text');
  check(await rows.filter({ hasText: 'Missed call from (800) 555-0199' }).filter({ hasText: '2 times' }).count() === 1, 'repeat missed calls are one line');
  check(await rows.filter({ hasText: 'Missed call from Mom' }).getByRole('button', { name: /Block/ }).count() === 0, 'contacts have no Block button');
  await shot('house-call');

  fake = { ...fake, calls: [{ id: '2.1', direction: 'internal', seconds: 3, channels: [chan('102', { state: 'Ring', bridged: false, seconds: 3, exten: '100' }), chan('100', { state: 'Ringing', bridged: false, seconds: 3, app: 'AppDial', connected: '102', connected_label: 'Garage' })] }] };
  await p.getByRole('heading', { name: 'Garage is on a call' }).waitFor();
  check(await key('100').getAttribute('data-lamp') === 'ringing' && /Ringing, Garage/.test(await key('100').innerText()), 'a ringing phone has its own lamp, without a reload');
  fake = { ...fake, calls: [] };
  await p.getByRole('heading', { name: 'Nobody is on the phone' }).waitFor();
  check(await p.locator('.livecall').count() === 0, 'the call goes away when it ends');

  // ---- acting on the list ----
  const listen = p.waitForResponse((r) => /\/api\/voicemail\/100\/INBOX\/msg0000$/.test(r.url()));
  await rows.filter({ hasText: 'Mom left Kitchen' }).getByRole('button', { name: 'Play the message from Mom' }).click();
  check([200, 206].includes((await listen).status()), 'Play plays the message');
  check((await api('GET', '/screening')).body.enabled === false, 'screening starts off');
  await rows.filter({ hasText: '(800) 555-0199' }).getByRole('button', { name: /Block/ }).click();
  check(/turns on spam screening/.test(await p.getByRole('dialog').innerText()), 'blocking says it turns screening on');
  await p.getByRole('dialog').getByRole('button', { name: 'Block' }).click();
  await rows.filter({ hasText: '(800) 555-0199' }).waitFor({ state: 'detached' });
  const sc = (await api('GET', '/screening')).body;
  check(sc.enabled && sc.unknown === 'allow' && sc.anonymous === 'allow' && (await api('GET', '/screenlist')).body.some((x) => x.kind === 'block' && /8005550199/.test(x.number)), 'the number is blocked and everyone else still rings');
  check(await rows.filter({ hasText: 'Mom left Kitchen' }).count() === 0, 'a message you played is off the list');
  await rows.filter({ hasText: 'Missed call from Mom' }).getByRole('button', { name: /Dismiss/ }).click();
  await p.reload(); await p.locator('.attention h2').waitFor();
  check(await rows.filter({ hasText: 'Missed call from Mom' }).count() === 0, 'dismissed stays dismissed');

  // ---- one page per person ----
  await key('101').click();
  await p.getByRole('heading', { name: 'Office', level: 1 }).waitFor();
  check(await p.locator('.side a.active').innerText() === 'People & rooms', 'the menu shows where you are');
  for (const s of ['Phone', 'Voicemail', 'Ring my cell too', 'Calls']) check(await p.getByRole('heading', { name: s, exact: true }).isVisible(), `the page has ${s}`);
  await shot('house-person');
  await p.getByText('Ring, screen and picture').click();
  const vol = p.getByRole('slider', { name: 'Ring volume' });
  check(await vol.getAttribute('aria-valuetext') === 'Not set', 'volume starts as not set');
  await vol.focus(); await vol.press('End');
  check(await vol.getAttribute('aria-valuetext') === 'Loudest', 'the slider says how loud in words');
  check(await p.getByLabel('Answer intercom & pages').evaluate((x) => x.selectedOptions[0].textContent) === 'On', 'a setting SipDeck always sends shows its real value');
  await shot('house-person-settings');
  await p.locator('.phone-look').getByRole('button', { name: 'Save' }).click();
  await p.getByText(/^Saved\./).first().waitFor();
  const ph = async () => (await api('GET', '/phones')).body.find((x) => x.id === phone.id);
  check(JSON.stringify((await ph()).settings) === '{"ring_volume":"15"}', 'only what changed is saved');
  await p.getByRole('button', { name: 'Change the buttons on Office T46' }).click();
  await p.getByRole('dialog').getByRole('button', { name: 'Everyone, with busy lights' }).click();
  await p.getByRole('dialog').getByRole('button', { name: 'Save' }).click();
  await p.locator('.minikeys li', { hasText: 'Kitchen' }).waitFor();
  check((await ph()).key_overrides.length === 3 && (await ph()).settings.ring_volume === '15', 'buttons are saved and the settings kept');
  await p.getByRole('switch', { name: /Take messages/ }).click();
  await p.getByText('Callers hear ringing, then the call ends').waitFor();
  const o2 = (await api('GET', '/extensions')).body.find((x) => x.id === office.id);
  check(o2.voicemail === false && o2.name === 'Office' && o2.number === '101' && o2.outbound, 'voicemail is off and nothing else changed');
  await p.getByRole('switch', { name: /Take messages/ }).click();
  await p.locator('.msg').waitFor();
  await p.getByRole('switch', { name: /Can call outside numbers/ }).click();
  check(/911/.test(await p.getByRole('dialog').innerText()), 'turning off outside calls warns about 911');
  await p.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click();
  await p.waitForTimeout(400);
  check(await p.getByRole('switch', { name: /Can call outside numbers/ }).isChecked(), 'cancelling leaves it on');
  await p.locator('#p-cell').getByRole('button', { name: 'Set up' }).click();
  await p.getByLabel('Cell number 1').fill('+12125550177');
  await p.getByRole('dialog').getByRole('button', { name: 'Save' }).click();
  await p.locator('#p-cell', { hasText: '(212) 555-0177' }).waitFor();
  check(true, 'a cell number can be added here');
  await p.goto(URL + '/#/person/nope'); await p.getByRole('heading', { name: 'Not found' }).waitFor();
  check(true, 'a deleted person explains itself');

  // ---- one inbox ----
  await p.goto(URL + '/#/voicemail'); await p.locator('.msg').first().waitFor();
  check(await p.locator('.msg').count() === 3 && /for Office/.test(await p.locator('.msg').first().innerText()), 'everyone’s messages, newest first');
  check(await p.locator('.msg.new').count() === 1, 'only the unheard one is new');
  await shot('house-voicemail');
  await p.getByRole('button', { name: /^Kitchen/ }).click();
  check(await p.locator('.msg').count() === 2 && /box=100/.test(p.url()), 'filter by person');
  await p.reload(); await p.locator('.msg').first().waitFor();
  check(await p.locator('.msg').count() === 2, 'the filter survives a reload');
  await p.locator('.msg').first().getByRole('button', { name: /^More for/ }).click();
  await p.getByRole('menuitem', { name: 'Delete' }).click();
  await p.getByRole('dialog').getByRole('button', { name: 'Delete' }).click();
  await p.getByText('Deleted').first().waitFor();
  check(!fs.existsSync(path.join(VM, '100/INBOX/msg0000.wav')) && fs.existsSync(path.join(VM, '101/INBOX/msg0000.wav')), 'delete removes that message only');

  // ---- a simple call setup reads as a sentence ----
  const rg = (await api('POST', '/ringgroups', { number: '600', name: 'the whole house', ring_seconds: 25, members: [kitchen.id, office.id] })).body;
  await api('POST', '/inbound', { name: 'Home', did: 'any', dest: { type: 'ringgroup', target: rg.id, number: '' } });
  await p.goto(URL + '/#/flow');
  await p.getByText('Calls ring the whole house, then hang up.').waitFor();
  await shot('house-flow');
  await p.getByRole('button', { name: 'Add voicemail' }).click();
  await p.getByLabel(/Whose voicemail/).selectOption({ label: 'Kitchen' });
  await p.getByRole('dialog').getByRole('button', { name: 'Add' }).click();
  await p.getByText('Calls ring the whole house, then go to Kitchen’s voicemail.').waitFor();
  check(await p.getByRole('button', { name: 'Add voicemail' }).count() === 0, 'voicemail added from the sentence');
  await p.getByRole('button', { name: 'Show this as a map' }).click(); await p.locator('.flowmap').waitFor();
  await p.getByRole('button', { name: 'Back to the short version' }).click(); await p.locator('.story').waitFor();
  check(true, 'the map is one press away, and back');

  // ---- iPhone ----
  fake = { ...fake, calls: [talk] };
  const mc = await b.newContext({ ...devices['iPhone 14'], ignoreHTTPSErrors: true, storageState: await ctx.storageState() });
  await wire(mc);
  const mp = await mc.newPage();
  mp.on('pageerror', (e) => errors.push(e.message));
  for (const [n, r] of [['dashboard', 'dashboard'], ['person', 'person/' + office.id], ['voicemail', 'voicemail']]) {
    await mp.goto(URL + '/#/' + r); await mp.locator('h1').first().waitFor(); await mp.waitForTimeout(500);
    check(await mp.evaluate(() => document.documentElement.scrollWidth <= innerWidth), `${n} fits an iPhone`);
    await shot('house-iphone-' + n, mp);
  }
  check(errors.length === 0, 'no page errors ' + errors.join(' | '));
  await b.close();
  console.log('FAILS: ' + fails);
  process.exit(fails ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
