// Browser test for texting: a person's cell and agreement, the Texting card on
// Connections, and the Messages page. Run it against a FRESH test install
// (Asterisk not needed) that was started with:
//   SIPDECK_TELNYX_URL=http://127.0.0.1:19097   (this suite starts a fake Telnyx there)
//   SIPDECK_PUBLIC_LISTEN=127.0.0.1:19099       (the public door, set PUBLIC below to match)
//   SIPDECK_CLOUDFLARED=/nonexistent/cloudflared and SIPDECK_TUNNEL_CHECK_URL=http://127.0.0.1:1
// and with SIPDECK_TUNNEL_SAFE=1 in this suite's environment to say so. Nothing
// real is contacted: the fake Telnyx and the door are on this computer.
// SIPDECK_SHOTS=/some/dir saves screenshots.
const { chromium } = require('playwright');
const crypto = require('crypto');
const http = require('http');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const PUBLIC = process.env.SIPDECK_PUBLIC || 'http://127.0.0.1:19099';
const FAKE_PORT = Number(process.env.SIPDECK_FAKE_TELNYX_PORT || 19097);
const SHOTS = process.env.SIPDECK_SHOTS || ''; let fails = 0;
const check = (ok, m) => { console.log((ok ? 'PASS ' : 'FAIL ') + m); if (!ok) fails++; };

if (process.env.SIPDECK_TUNNEL_SAFE !== '1') { console.log('SKIP texting: set SIPDECK_TUNNEL_SAFE=1 (see the header)'); process.exit(0); }

const HOUSE = '+15555550100', STRANGER = '+15555550177', CELL = '+15555550123';
const KEY = 'KEY0123456789abcdef';
const { publicKey, privateKey } = crypto.generateKeyPairSync('ed25519');
const PUB = publicKey.export({ type: 'spki', format: 'der' }).subarray(-32).toString('base64');

// A fake Telnyx: records what is sent and says every number can text.
const sent = [];
const fake = http.createServer((req, res) => {
  let body = '';
  req.on('data', (d) => { body += d; });
  req.on('end', () => {
    res.setHeader('Content-Type', 'application/json');
    if (req.method === 'POST' && req.url === '/v2/messages') {
      if (req.headers.authorization !== 'Bearer ' + KEY) { res.statusCode = 401; return res.end('{}'); }
      const j = JSON.parse(body); sent.push(j);
      return res.end(JSON.stringify({ data: { id: 'fake-' + sent.length } }));
    }
    if (req.method === 'GET' && /^\/v2\/phone_numbers\/[^/]+\/messaging$/.test(req.url)) {
      return res.end(JSON.stringify({ data: { messaging_profile_id: 'prof1', type: 'longcode', features: { sms: { domestic_two_way: true } } } }));
    }
    res.statusCode = 404; res.end('{}');
  });
});

// Post an event to the public door the way Telnyx does, signed.
async function webhook(id, from, text, { stale = false } = {}) {
  const body = JSON.stringify({ data: { id, event_type: 'message.received', payload: { id: 'm-' + id, direction: 'inbound', from: { phone_number: from }, to: [{ phone_number: HOUSE, status: 'delivered' }], text } } });
  const ts = String(Math.floor(Date.now() / 1000) - (stale ? 600 : 0));
  const sig = crypto.sign(null, Buffer.from(ts + '|' + body), privateKey).toString('base64');
  const r = await fetch(PUBLIC + '/hooks/texts/telnyx', { method: 'POST', headers: { 'telnyx-timestamp': ts, 'telnyx-signature-ed25519': sig, 'Content-Type': 'application/json' }, body });
  return r.status;
}
const until = async (f, ms = 8000) => { const t = Date.now(); while (Date.now() - t < ms) { if (await f()) return true; await new Promise((r) => setTimeout(r, 100)); } return false; };

(async () => {
  await new Promise((r) => fake.listen(FAKE_PORT, '127.0.0.1', r));
  const host = new globalThis.URL(URL).hostname;
  const b = await chromium.launch({ ...(process.env.HTTPS_PROXY ? { proxy: { server: process.env.HTTPS_PROXY, bypass: host + ',127.0.0.1' } } : {}) });
  const ctx = await b.newContext({ viewport: { width: 1280, height: 900 }, ignoreHTTPSErrors: true });
  const p = await ctx.newPage(); const errs = [];
  p.on('pageerror', (e) => errs.push(e.message));
  p.on('dialog', (d) => { errs.push('unexpected dialog: ' + d.message()); d.dismiss(); });
  p.on('console', (m) => { if (m.type() === 'error' && !/service ?worker|SSL|502|503|Bad Gateway|status of 4\d\d/i.test(m.text())) errs.push(m.text()); });
  await p.goto(URL + '/');
  await p.getByLabel('Username').fill('garrett');
  await p.getByLabel('Password').fill('correct horse battery');
  await p.getByRole('button', { name: 'Create account' }).click();
  await p.waitForSelector('.content');
  const api = (m, path, body) => p.evaluate(async ([m, path, body]) => {
    const s = await (await fetch('/api/session')).json();
    const r = await fetch('/api' + path, { method: m, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf }, body: body ? JSON.stringify(body) : undefined });
    return { status: r.status, body: r.status === 204 ? null : await r.json() };
  }, [m, path, body]);
  const shot = async (n) => { if (SHOTS) await p.screenshot({ path: `${SHOTS}/${n}.png` }); };
  const dlg = p.getByRole('dialog');

  await api('POST', '/extensions', { number: '101', name: 'Kitchen', codecs: ['g722', 'ulaw'], max_contacts: 1, voicemail: true, outbound: true });
  await api('POST', '/extensions', { number: '102', name: 'Office', codecs: ['ulaw'], max_contacts: 1, voicemail: false });

  // ---- a person's cell and agreement ----
  await p.goto(URL + '/#/extensions');
  await p.getByRole('row', { name: /Kitchen/ }).getByRole('button', { name: /^More for/ }).click();
  await p.getByRole('menuitem', { name: 'Edit' }).click();
  await dlg.waitFor();
  check(await dlg.getByText('Tick only if they said yes to getting texts from this house. Their first text says how to stop.').count() === 1, 'the editor says who may be ticked');
  await dlg.getByLabel('Cell phone').fill('(555) 555-0123');
  await dlg.getByLabel('Agreed to texts').check();
  await dlg.getByRole('button', { name: 'Save' }).click();
  await dlg.waitFor({ state: 'detached', timeout: 8000 });
  const kitchen = (await api('GET', '/extensions')).body.find((e) => e.name === 'Kitchen');
  check(kitchen.cell === CELL, 'the cell is saved as ' + kitchen.cell);
  check(kitchen.texts_agreed === true && !!kitchen.texts_agreed_at, 'agreement is saved with its time');
  const forge = await api('PUT', '/extensions/' + kitchen.id, { ...kitchen, secret: '••••••••', texts_stopped: true, texts_introduced: true });
  check(forge.status === 200 && forge.body.texts_stopped !== true, 'STOP can\'t be set from the editor');
  const nocell = await api('PUT', '/extensions/' + kitchen.id, { ...kitchen, secret: '••••••••', cell: '', texts_agreed: true });
  check(nocell.status === 422, 'agreement without a cell number is refused');

  // ---- Messages, off ----
  await p.goto(URL + '/#/messages');
  await p.getByRole('heading', { name: 'Messages', level: 1 }).waitFor();
  await p.getByText('Texting is off. Set it up under').waitFor();
  check(await p.getByText('Texting is off. Set it up under').count() === 1 && await p.locator('.content a[href="#/connections"]').count() === 1, 'Messages says texting is off, with a link');
  check((await p.locator('a[data-route="messages"]').first().textContent()).trim() === 'Messages', 'the menu has Messages');

  // ---- the Texting card, no tunnel yet ----
  await p.goto(URL + '/#/connections');
  await p.locator('#texting-card').waitFor();
  const card = p.locator('#texting-card');
  check(await card.getByText('Send and get texts on your house number. Needs the internet connection below.').count() === 1, 'the off card says what it does');
  check(await card.getByText('Set up Reach from the internet first.').count() === 1, 'without a tunnel it says to set that up first');
  check(await card.getByRole('button', { name: 'Set up' }).isDisabled(), 'Set up is disabled without a tunnel');

  // Turn the tunnel on (it contacts nothing real in the safe test setup).
  const TOKEN = 'eyJhIjoiMDEyMzQ1Njc4OWFiY2RlZiIsInQiOiJ0ZXN0LXRva2VuLW5vdC1yZWFsIiwicyI6InNlY3JldCJ9';
  check((await api('PUT', '/tunnel', { enabled: true, token: TOKEN, hostname: 'sipdeck.example.invalid' })).status === 200, 'the tunnel is on (safe test setup)');
  await p.goto(URL + '/#/trunks'); await p.goto(URL + '/#/connections');
  await card.getByRole('button', { name: 'Set up' }).waitFor();
  check(await card.getByRole('button', { name: 'Set up' }).isEnabled(), 'with a tunnel, Set up is enabled');

  await card.getByRole('button', { name: 'Set up' }).click();
  await dlg.waitFor();
  check(await dlg.getByText('In Telnyx, under Keys & credentials, Public key.').count() === 1, 'the setup says where the public key is');
  const kBox = dlg.getByRole('checkbox', { name: /Kitchen/ }), oBox = dlg.getByRole('checkbox', { name: /Office/ });
  check(await kBox.isEnabled() && await oBox.isDisabled(), 'only the person who agreed can be ticked');
  check(await dlg.getByText('Needs a cell number and agreement').count() === 1, 'the other person says what they need');
  check((await dlg.locator('#tx-webhook').inputValue()) === 'https://sipdeck.example.invalid/hooks/texts/telnyx', 'the webhook address is shown');
  check(await dlg.getByRole('button', { name: 'Copy' }).count() === 1, 'with a Copy button');
  await dlg.getByLabel('Telnyx API key').fill(KEY);
  await dlg.getByLabel('Telnyx public key').fill(PUB);
  await dlg.getByLabel('Number', { exact: true }).first().fill('(555) 555-0100');
  await dlg.getByLabel('Name', { exact: true }).first().fill('Home');
  await kBox.check();
  await shot('texting-setup');
  await dlg.getByRole('button', { name: 'Save' }).click();
  await dlg.waitFor({ state: 'detached', timeout: 8000 });
  await card.getByText('Can text').waitFor({ timeout: 8000 });
  check(true, 'the card shows the number can text');
  const tv = await api('GET', '/texting');
  check(tv.body.enabled && tv.body.api_key === '••••••••' && !JSON.stringify(tv.body).includes(KEY) && !JSON.stringify(tv.body).includes(PUB), 'the keys never come back from the API');
  check(tv.body.numbers[0].number === HOUSE && tv.body.numbers[0].forward.length === 1, 'the number and who it forwards to are saved');
  check((await api('PUT', '/texting', { enabled: true, api_key: '••••••••', public_key: '••••••••', numbers: [{ number: HOUSE, name: 'Home', forward: [(await api('GET', '/extensions')).body.find((e) => e.name === 'Office').id] }] })).status === 422, 'forwarding to someone who hasn\'t agreed is refused');
  const door = await api('POST', '/messages/new', { person: kitchen.id, from: HOUSE, to: '+15555550999', text: 'x' });
  check(door.status === 400 && sent.length === 0, 'there is no way to name a number to text');
  await shot('texting-card');

  // ---- an incoming text on the public door ----
  check(await webhook('evt-bad', STRANGER, 'nope', { stale: true }) === 401, 'a stale signed text is refused');
  check(await until(async () => (await api('GET', '/messages')).body.length === 0), 'and stores nothing');
  check(await webhook('evt-1', STRANGER, 'is the shop open') === 200, 'a signed text is accepted at the door');
  check(await webhook('evt-1', STRANGER, 'is the shop open') === 200, 'the same event again is accepted and ignored');
  check(await until(() => sent.length >= 1), 'it is forwarded to the person who agreed');
  await new Promise((r) => setTimeout(r, 400));
  check(sent.length === 1 && sent[0].to === CELL && sent[0].from === HOUSE, 'once, to their cell, from the house number (' + sent.length + ')');
  check(sent[0].text.startsWith('Text from (555) 555-0177: is the shop open') && sent[0].text.endsWith('Reply STOP to stop.'), 'the forward names the sender and the first text says how to stop');

  await p.goto(URL + '/#/messages');
  await p.locator('#conv-list').waitFor();
  check((await p.locator('#conv-list .conv').count()) === 2, 'the sender and the forwarded person are conversations');
  const strangerRow = () => p.locator('#conv-list a.conv').filter({ has: p.locator('.conv-who', { hasText: '(555) 555-0177' }) });
  const row = strangerRow();
  check(await row.locator('.conv-last').textContent() === 'is the shop open' && await row.evaluate((e) => e.classList.contains('unread')), 'the conversation shows the text, unread');
  await shot('messages');
  await row.click();
  await p.locator('#thread').getByText('is the shop open').waitFor();
  check(await p.locator('#thread .bubble.in').count() === 1, 'opening it shows the thread');
  await p.getByLabel('Your reply').fill('yes until five');
  await p.getByRole('button', { name: 'Send' }).click();
  await p.locator('#thread .bubble.out').getByText('yes until five').waitFor();
  await p.locator('#thread .bubble.out').getByText(/Sent/).waitFor();
  check(true, 'the reply appears in the thread as sent');
  const reply = sent[sent.length - 1];
  check(reply.to === STRANGER && reply.from === HOUSE && reply.text === 'yes until five', 'and went to the sender from the house number, without a STOP line');
  await shot('thread');
  await p.goto(URL + '/#/messages');
  await p.locator('#conv-list').waitFor();
  check(await p.locator('#conv-list .conv.unread').count() === 0, 'reading it cleared the unread dot');

  // STOP from the stranger turns replies off with a plain message.
  check(await webhook('evt-2', STRANGER, 'STOP') === 200, 'a STOP text is accepted');
  await strangerRow().click();
  await p.locator('#reply-note').waitFor();
  check((await p.locator('#reply-note').textContent()).includes('They replied STOP. Texts to them are off until they reply START.'), 'after STOP the thread says replies are off');
  check(await p.getByLabel('Your reply').count() === 0, 'and has no reply box');

  // ---- a new text to a person who agreed ----
  await p.goto(URL + '/#/messages');
  await p.getByRole('button', { name: 'New text' }).click();
  await dlg.waitFor();
  check(await dlg.getByLabel('To').locator('option').allTextContents().then((o) => o.join() === 'Kitchen'), 'the picker lists only people who agreed');
  await dlg.getByLabel('Text').fill('dinner at six');
  await dlg.getByRole('button', { name: 'Send' }).click();
  await dlg.waitFor({ state: 'detached', timeout: 8000 });
  const last = sent[sent.length - 1];
  check(last.to === CELL && last.text === 'dinner at six', 'a new text goes to their cell');

  // ---- remove the key ----
  await p.goto(URL + '/#/connections');
  await card.getByRole('button', { name: 'Remove key' }).click();
  await dlg.getByRole('button', { name: 'Remove key' }).click();
  await card.getByRole('button', { name: 'Set up' }).waitFor();
  const off = await api('GET', '/texting');
  check(off.body.enabled === false && off.body.api_key === '', 'Remove key clears it and turns texting off');
  const before = (await api('GET', '/messages')).body.length;
  check(await webhook('evt-3', STRANGER, 'hello') === 200 && (await api('GET', '/messages')).body.length === before, 'with texting off the door keeps nothing');
  check(await webhook('evt-4', '+15555550166', 'STOP') === 200, 'but still takes a STOP');

  check(errs.length === 0, 'no page errors' + (errs.length ? ': ' + errs.join(' | ') : ''));
  await b.close(); fake.close();
  console.log(fails ? `${fails} FAILED` : 'ALL PASSED');
  process.exit(fails ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
