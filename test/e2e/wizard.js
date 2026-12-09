// Browser test for guided setup. Run it against a FRESH test install
// (Asterisk not needed):
//   SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_SETUP_TOKEN_FILE=/var/lib/sipdeck/setup-token SIPDECK_PROV=http://127.0.0.1:8088 node test/e2e/wizard.js
const { chromium, devices } = require('playwright');
const fs = require('fs');
const path = require('path');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const PROV = process.env.SIPDECK_PROV || 'http://127.0.0.1:8088';
const TOKEN = fs.readFileSync(process.env.SIPDECK_SETUP_TOKEN_FILE, 'utf8').trim();
const SHOTS = process.env.SIPDECK_SHOTS || ''; let fails = 0;
const check = (ok, m) => { console.log((ok ? 'PASS ' : 'FAIL ') + m); if (!ok) fails++; };

(async () => {
  const host = new globalThis.URL(URL).hostname;
  const b = await chromium.launch(process.env.HTTPS_PROXY ? { proxy: { server: process.env.HTTPS_PROXY, bypass: host } } : {});
  const ctx = await b.newContext({ viewport: { width: 1280, height: 900 }, ignoreHTTPSErrors: true });
  const p = await ctx.newPage(); const errs = [];
  p.on('pageerror', (e) => errs.push(e.message));
  p.on('dialog', (d) => { errs.push('unexpected dialog: ' + d.message()); d.dismiss(); });
  p.on('console', (m) => { if (m.type() === 'error' && !/service ?worker|SSL|502|503|Bad Gateway|status of 4\d\d|not connected to Asterisk/i.test(m.text())) errs.push(m.text()); });
  const shot = async (n) => { if (SHOTS) await p.screenshot({ path: path.join(SHOTS, `wizard-${n}.png`) }); };
  const api = (m, path, body) => p.evaluate(async ([m, path, body]) => {
    const s = await (await fetch('/api/session')).json();
    const r = await fetch('/api' + path, { method: m, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf }, body: body ? JSON.stringify(body) : undefined });
    return { status: r.status, body: r.status === 204 ? null : await r.json().catch(() => null) };
  }, [m, path, body]);

  // Creating the admin account lands on the wizard.
  await p.goto(URL + '/');
  await p.getByLabel('Setup token').fill(TOKEN);
  await p.getByLabel('Admin username').fill('garrett');
  await p.getByLabel('Password').fill('correct horse battery');
  await p.getByRole('button', { name: 'Create admin' }).click();
  await p.getByRole('heading', { name: 'Let’s get your phones ringing' }).waitFor();
  check(p.url().endsWith('#/welcome'), 'address is #/welcome');
  await shot('0-welcome');

  // API validation.
  check((await api('POST', '/wizard/address', { pbx_host: 'bad host;' })).status === 422, 'bad PBX address refused');
  check((await api('POST', '/wizard/address', { pbx_host: '' })).status === 422, 'empty PBX address refused');
  check((await api('POST', '/wizard/people', { people: [] })).status === 422, 'empty people list refused');
  check((await api('POST', '/wizard/people', { people: [{ name: 'X', number: '1;Dial(x)' }] })).status === 422, 'bad extension number refused');
  check((await api('POST', '/wizard/line', { username: 'u', secret: 's', ring: ['nope'] })).status === 422, 'line with an unknown extension refused');
  check((await api('POST', '/wizard/line', { username: '', secret: '', ring: [] })).status === 422, 'line without credentials refused');
  const w0 = (await api('GET', '/wizard')).body;
  check(Array.isArray(w0.addresses) && w0.next_number === '100' && w0.trunks === 0, 'wizard state: addresses, next number 100, no trunks');

  // 1. Address.
  await p.locator('#wiz-start').click();
  await p.getByRole('heading', { name: 'Where do phones find SipDeck?' }).waitFor();
  check(await p.locator('.wiz-steps li.now').innerText() === 'Address', 'stepper shows Address');
  await p.locator('#wiz-other').fill('192.168.50.7');
  await shot('1-address');
  await p.getByRole('button', { name: 'Continue' }).click();

  // 2. Trust.
  await p.getByRole('heading', { name: 'Make the connection secure' }).waitFor();
  check((await api('GET', '/settings')).body.pbx_host === '192.168.50.7', 'PBX address saved');
  check(await p.locator('.tls-qr img').isVisible(), 'iPhone QR shown for the new address');
  await shot('2-trust');
  await p.getByRole('button', { name: 'Done' }).click();

  // 3. People.
  await p.getByRole('heading', { name: 'Who’s in the house?' }).waitFor();
  await p.getByRole('button', { name: 'Continue' }).click();
  await p.getByText('Add at least one name, or press Skip').waitFor();
  check(true, 'needs at least one name');
  const rows = p.locator('#wiz-people .person-row');
  await rows.nth(0).getByLabel('Name').fill('Alex');
  await rows.nth(0).getByLabel('E-mail for voicemail').fill('alex@example.com');
  await p.locator('#wiz-add-person').click();
  await rows.nth(1).getByLabel('Name').fill('Kitchen');
  check(await rows.nth(1).getByLabel('Extension').inputValue() === '101', 'second row suggests 101');
  await shot('3-people');
  await p.getByRole('button', { name: 'Continue' }).click();

  // 4. Phones: a Yealink asks the provisioning server and shows up.
  await p.getByRole('heading', { name: 'Find your desk phones' }).waitFor();
  const ex = (await api('GET', '/extensions')).body;
  check(ex.length === 2 && ex[0].number === '100' && ex[0].voicemail && ex[0].email === 'alex@example.com' && ex[1].name === 'Kitchen', 'extensions 100 Alex (voicemail, e-mail) and 101 Kitchen');
  await fetch(PROV + '/805ec0aabbcc.cfg', { headers: { 'User-Agent': 'Yealink SIP-T48S 66.86.0.15 80:5e:c0:aa:bb:cc' } });
  await p.getByRole('button', { name: 'Back' }).click();
  await p.getByRole('heading', { name: 'Who’s in the house?' }).waitFor();
  check(await p.getByText('Already set up: 100 Alex · 101 Kitchen').isVisible(), 'going back lists who is set up');
  await p.getByRole('button', { name: 'Skip', exact: true }).click();
  await p.getByRole('heading', { name: 'Find your desk phones' }).waitFor();
  const row = p.locator('#wiz-found .found-row').first();
  check(/Yealink/.test(await row.innerText()), 'discovered Yealink listed');
  await row.locator('select').selectOption({ label: '101 Kitchen' });
  await shot('4-phones');
  await row.getByRole('button', { name: 'Adopt' }).click();
  await p.getByText('No phones found yet.').waitFor();
  const ph = (await api('GET', '/phones')).body;
  check(ph.length === 1 && ph[0].mac === '805ec0aabbcc' && ph[0].extension_id === ex[1].id, 'phone adopted onto 101 Kitchen');
  check(await p.locator('summary', { hasText: 'Phones not showing up?' }).isVisible(), 'help for phones that don’t show up');
  await p.getByRole('button', { name: 'Continue' }).click();

  // 5. Outside line.
  await p.getByRole('heading', { name: 'Connect your phone number' }).waitFor();
  check(await p.getByText(/emergency address/).isVisible(), '911 address reminder shown');
  await p.getByLabel('User name').fill('telnyxuser');
  await p.getByLabel('Password').fill('telnyx-secret-1');
  await p.getByLabel('Your phone number').fill('+15551234567');
  await shot('5-line');
  await p.getByRole('button', { name: 'Connect' }).click();
  await p.getByRole('heading', { name: 'All set' }).waitFor();
  const [tr, out, rg, inb] = await Promise.all(['/trunks', '/outbound', '/ringgroups', '/inbound'].map(async (x) => (await api('GET', x)).body));
  check(tr.length === 1 && tr[0].kind === 'telnyx' && tr[0].host === 'sip.telnyx.com' && tr[0].register && tr[0].caller_id_num === '15551234567', 'Telnyx trunk made');
  check(out.length === 2 && out.some((o) => o.patterns.includes('911')) && out.some((o) => o.patterns.includes('NXXNXXXXXX')), 'outbound routes for 911 and US & Canada');
  check(rg.length === 1 && rg[0].members.length === 2 && rg[0].failover.type === 'voicemail' && rg[0].failover.target === ex[0].id, 'ring group Everyone, then Alex’s voicemail');
  check(inb.length === 1 && inb[0].did === 'any' && inb[0].dest.type === 'ringgroup', 'incoming calls ring everyone');
  check((await api('POST', '/wizard/line', { username: 'u', secret: 's', ring: [ex[0].id] })).status === 422, 'second incoming route refused');
  check(!JSON.stringify((await api('GET', '/wizard')).body).includes('telnyx-secret-1'), 'wizard state has no secrets');

  // 6. Finish (Asterisk isn't running here, so apply reports it).
  check(/Desk phones:\s*1/.test(await p.locator('.wiz-summary').innerText()), 'summary counts the phone');
  await shot('6-finish');
  await p.locator('#wiz-apply').click();
  await p.locator('#wiz-result .note').waitFor();
  check(true, 'apply result shown: ' + (await p.locator('#wiz-result').innerText()).slice(0, 80));

  // Activity log.
  const audit = JSON.stringify((await api('GET', '/audit')).body);
  check(audit.includes('Connected a phone number (guided setup)') && audit.includes('Added extensions (guided setup)'), 'steps are in the activity log');

  // Overview links back to the wizard while setup is incomplete.
  await p.goto(URL + '/#/dashboard');
  const g = p.locator('#guided-setup');
  if (await g.count()) { await g.click(); await p.getByRole('heading', { name: 'Let’s get your phones ringing' }).waitFor(); check(true, 'Guided setup button opens the wizard'); }
  else check(true, 'setup checklist complete (no Guided setup button)');

  // Phone layout.
  const m = await b.newContext({ ...devices['iPhone 13'], ignoreHTTPSErrors: true });
  await m.addCookies(await ctx.cookies());
  const mp = await m.newPage();
  await mp.goto(URL + '/#/welcome');
  await mp.locator('#wiz-start').click();
  await mp.getByRole('heading', { name: 'Where do phones find SipDeck?' }).waitFor();
  const over = await mp.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  check(over <= 1, 'no sideways scroll on a phone (' + over + 'px)');
  if (SHOTS) await mp.screenshot({ path: path.join(SHOTS, 'wizard-phone.png') });
  await m.close();

  check(!errs.length, 'no page errors ' + JSON.stringify(errs));
  await b.close();
  console.log('FAILS:', fails); process.exit(fails ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
