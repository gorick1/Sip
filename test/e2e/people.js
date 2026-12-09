// Browser test for Contacts, Spam screening, Follow-me and iPhone app setup.
// Run it against a FRESH test install (Asterisk not needed):
//   SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_SETUP_TOKEN_FILE=/var/lib/sipdeck/setup-token node test/e2e/people.js
// Set SIPDECK_SHOTS=/some/dir to save screenshots, SIPDECK_PROV=http://127.0.0.1:8088
// to also fetch the QR setup link the way an app would.
const { chromium } = require('playwright');
const fs = require('fs');
const os = require('os');
const path = require('path');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const TOKEN = fs.readFileSync(process.env.SIPDECK_SETUP_TOKEN_FILE, 'utf8').trim();
const SHOTS = process.env.SIPDECK_SHOTS || ''; let fails = 0;
const check = (ok, m) => { console.log((ok ? 'PASS ' : 'FAIL ') + m); if (!ok) fails++; };

const VCF = [
  'BEGIN:VCARD', 'VERSION:3.0', 'N:Smith;Jane;;;', 'FN:Jane Smith', 'ORG:Acme;', 'item1.TEL;type=CELL;type=pref:+1 (555) 123-4567', 'TEL;TYPE=HOME:555-765-4321', 'END:VCARD',
  'BEGIN:VCARD', 'VERSION:3.0', 'FN:Grandma', 'TEL;TYPE=CELL:+15550001111', 'END:VCARD',
  'BEGIN:VCARD', 'VERSION:3.0', 'FN:<img src=x onerror=alert(1)>', 'TEL:5559990000', 'END:VCARD', ''].join('\r\n');

(async () => {
  const host = new globalThis.URL(URL).hostname;
  const b = await chromium.launch({ ...(process.env.HTTPS_PROXY ? { proxy: { server: process.env.HTTPS_PROXY, bypass: host } } : {}) });
  const ctx = await b.newContext({ viewport: { width: 1280, height: 900 }, ignoreHTTPSErrors: true });
  const p = await ctx.newPage(); const errs = [];
  p.on('pageerror', (e) => errs.push(e.message));
  p.on('dialog', (d) => { errs.push('unexpected dialog: ' + d.message()); d.dismiss(); });
  p.on('console', (m) => { if (m.type() === 'error' && !/service ?worker|SSL|502|503|Bad Gateway|status of 422/i.test(m.text())) errs.push(m.text()); });
  await p.goto(URL + '/');
  await p.getByLabel('Setup token').fill(TOKEN);
  await p.getByLabel('Admin username').fill('garrett');
  await p.getByLabel('Password').fill('correct horse battery');
  await p.getByRole('button', { name: 'Create admin' }).click();
  await p.waitForSelector('.content');
  const api = (m, path, body) => p.evaluate(async ([m, path, body]) => {
    const s = await (await fetch('/api/session')).json();
    const r = await fetch('/api' + path, { method: m, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf }, body: body ? JSON.stringify(body) : undefined });
    return r.status === 204 ? null : r.json();
  }, [m, path, body]);
  const sheet = (name) => p.getByRole('dialog', { name });
  const shot = async (n) => { if (SHOTS) await p.screenshot({ path: `${SHOTS}/${n}.png` }); };

  const kitchen = await api('POST', '/extensions', { number: '101', name: 'Kitchen', codecs: ['g722', 'ulaw'], max_contacts: 1, voicemail: true, outbound: true });
  await api('POST', '/extensions', { number: '102', name: 'Office', codecs: ['ulaw'], max_contacts: 2, voicemail: false });
  const st = await api('GET', '/settings');
  await api('PUT', '/settings', { ...st, pbx_host: '192.168.1.10' });

  // ---- contacts: import a vCard, edit, search ----
  await p.goto(URL + '/#/contacts'); await p.getByText('Bring your iPhone contacts').waitFor();
  const vcf = path.join(os.tmpdir(), 'sipdeck-test.vcf'); fs.writeFileSync(vcf, VCF);
  await p.locator('input[type=file]').setInputFiles(vcf);
  await p.getByText('Jane Smith').waitFor();
  const contacts = await api('GET', '/contacts');
  check(contacts.length === 3, `vCard import added 3 contacts (got ${contacts.length})`);
  check(contacts.some((x) => x.name === 'Jane Smith' && x.company === 'Acme' && x.numbers.length === 2 && x.numbers[0].number === '+15551234567'), 'names, company and labelled numbers imported');
  check(!contacts.some((x) => /[<>]/.test(x.name)), 'markup stripped from imported names');
  check(await p.locator('img[src=x]').count() === 0, 'imported names are never rendered as HTML');
  check(await p.getByText('(555) 123-4567').isVisible(), 'numbers are formatted');
  await p.locator('input[type=file]').setInputFiles(vcf);
  await p.getByText(/Imported 0 contacts · 3 skipped/).waitFor();
  check(true, 'importing again skips duplicates');
  await p.getByRole('row', { name: /Grandma/ }).getByRole('button', { name: 'Edit' }).click();
  const ce = sheet('Edit contact');
  await ce.getByLabel('Favorite').check();
  await ce.getByRole('button', { name: 'Add number' }).click();
  await ce.getByLabel('Number').nth(1).fill('555 222 3333');
  await ce.getByLabel('Type').nth(1).selectOption('home');
  await ce.getByRole('button', { name: 'Save' }).click();
  await p.locator('.star').first().waitFor();
  const gm = (await api('GET', '/contacts')).find((x) => x.name === 'Grandma');
  check(gm.favorite && gm.numbers.length === 2 && gm.numbers[1].number === '5552223333' && gm.numbers[1].label === 'home', 'contact edit saves favorite and a second number');
  check((await p.locator('tbody tr').first().innerText()).includes('Grandma'), 'favorites listed first');
  await p.getByLabel('Search contacts').fill('765');
  check(await p.locator('tbody tr').count() === 1, 'search by number');
  await p.getByLabel('Search contacts').fill('');
  await shot('contacts');
  const exp = await p.evaluate(async () => (await fetch('/api/contacts/export?format=vcf')).text());
  check(exp.includes('FN:Jane Smith') && exp.includes('TEL;TYPE=CELL:+15551234567'), 'export as vCard');

  // ---- spam screening ----
  await p.goto(URL + '/#/screening'); await p.getByLabel('Screen calls from outside').waitFor();
  await p.getByLabel('Screen calls from outside').check();
  await p.getByLabel('Callers who aren’t contacts').selectOption('challenge');
  await p.getByLabel('No caller ID (withheld / “Unknown”)').selectOption('block');
  await p.getByRole('button', { name: 'Save' }).click();
  await p.getByText('Saved').first().waitFor();
  const sc = await api('GET', '/screening');
  check(sc.enabled && sc.unknown === 'challenge' && sc.anonymous === 'block' && sc.challenge_key === 'random', 'screening settings saved');
  await p.getByLabel('Number to list').fill('1900*');
  await p.getByLabel('Note').fill('Premium numbers');
  await p.getByRole('button', { name: 'Add', exact: true }).click();
  await p.getByText('Premium numbers').waitFor();
  await p.getByLabel('Number to list').fill('+1 (555) 444-0000');
  await p.getByLabel('List', { exact: true }).selectOption('allow');
  await p.getByRole('button', { name: 'Add', exact: true }).click();
  await p.getByText('(555) 444-0000').waitFor();
  const sl = await api('GET', '/screenlist');
  check(sl.some((e) => e.number === '1900*' && e.kind === 'block') && sl.some((e) => e.number === '+15554440000' && e.kind === 'allow'), 'block prefix and allow number listed');
  check(await p.getByText('*32').isVisible(), 'explains *32 to block the last caller');
  await shot('screening');

  // ---- follow-me ----
  await p.goto(URL + '/#/followme'); await p.getByRole('row', { name: /Kitchen/ }).waitFor();
  await p.getByRole('row', { name: /Kitchen/ }).getByRole('button', { name: 'Set up' }).click();
  const fm = sheet('Follow-me for Kitchen');
  await fm.getByLabel('Cell number 1').fill('+1 555 867 5309');
  await fm.getByLabel('Cell rings for (seconds)').fill('20');
  await fm.getByRole('button', { name: 'Save' }).click();
  await p.getByText(/No outbound route can dial/).first().waitFor();
  check(await fm.isVisible(), 'follow-me number no route can dial is refused with a clear message');
  const trunk = await api('POST', '/trunks', { name: 'Carrier', kind: 'generic', host: '192.0.2.10', port: 5060, transport: 'udp', match: ['192.0.2.10'], codecs: ['ulaw'], enabled: true, caller_id_num: '5550000', headers: [] });
  await api('POST', '/outbound', { name: 'US', patterns: ['NXXNXXXXXX', '1NXXNXXXXXX'], strip: 0, prepend: '', trunks: [trunk.id] });
  await fm.getByRole('button', { name: 'Save' }).click();
  await p.getByText('(555) 867-5309').waitFor();
  const fmx = (await api('GET', '/extensions')).find((e) => e.number === '101').follow_me;
  check(fmx.numbers[0] === '15558675309' && fmx.cell_seconds === 20 && fmx.confirm && fmx.mode === 'after', 'follow-me saved in a form the route dials (number, ring time, press 1)');
  check((await api('GET', '/status')).dirty === true && await p.getByRole('button', { name: 'Apply changes' }).isVisible(), 'follow-me change asks to apply');
  // Editing the extension elsewhere keeps follow-me.
  const ext = (await api('GET', '/extensions')).find((e) => e.number === '101');
  const { id, ...rest } = ext; delete rest.follow_me;
  await api('PUT', '/extensions/' + id, { ...rest, name: 'Kitchen' });
  check((await api('GET', '/extensions')).find((e) => e.number === '101').follow_me.numbers.length === 1, 'editing the extension keeps follow-me');
  await shot('followme');

  // ---- iPhone app QR ----
  await p.goto(URL + '/#/extensions'); await p.getByRole('row', { name: /Kitchen/ }).waitFor();
  await p.getByRole('row', { name: /Kitchen/ }).getByRole('button', { name: 'iPhone app' }).click();
  const pa = sheet('Phone app for Kitchen');
  check(await pa.getByLabel('Server address').inputValue() === '192.168.1.10', 'QR sheet defaults to the PBX address');
  await pa.getByRole('button', { name: 'Make QR code' }).click();
  const img = pa.locator('img.qrimg'); await img.waitFor();
  check(await img.evaluate((i) => i.complete && i.naturalWidth > 200 && i.src.startsWith('data:image/png')), 'QR code image shown');
  check(await pa.getByText(/Works once, for 1[45]:\d\d more/).isVisible(), 'shows the link expires');
  check(await pa.getByText('allows only one device').isVisible(), 'warns when the extension allows one device');
  await pa.getByText('Other apps (Zoiper').click();
  await pa.getByRole('button', { name: 'Show & copy' }).click();
  await pa.locator('dd .mono').filter({ hasText: /^[A-Za-z0-9!@%^*_+=.~-]{24}$/ }).first().waitFor({ timeout: 3000 }).then(() => check(true, 'manual details reveal the password'), () => check(false, 'manual details reveal the password'));
  await shot('qr');
  await pa.getByRole('button', { name: 'Allow 2 devices' }).click();
  await p.getByText('Now 2 devices').waitFor();
  check((await api('GET', '/extensions')).find((e) => e.number === '101').max_contacts === 2, 'one tap allows 2 devices');

  if (process.env.SIPDECK_PROV) {
    const r = await api('POST', `/extensions/${kitchen.id}/mobile`, { host: '192.168.1.10', transport: 'udp' });
    const link = r.link.replace(/^http:\/\/[^/]+/, process.env.SIPDECK_PROV);
    const one = await fetch(link); const xml = await one.text();
    check(one.status === 200 && xml.includes('<entry name="username" overwrite="true">101</entry>'), 'app link returns the Linphone account');
    check((await fetch(link)).status === 404, 'app link works only once');
  }

  // ---- inbound route can skip screening; feature codes listed ----
  await p.goto(URL + '/#/routes'); await p.getByRole('button', { name: 'Inbound' }).click();
  await p.getByRole('button', { name: 'Add' }).click();
  check(await sheet('New inbound route').getByLabel('Skip spam screening').isVisible(), 'inbound route can skip screening');
  await sheet('New inbound route').getByRole('button', { name: 'Cancel' }).click();
  await p.goto(URL + '/#/featurecodes'); await p.getByText('*21').waitFor();
  check(await p.getByText('block the last outside caller').isVisible(), 'feature codes list *21 and *32');

  // ---- iPhone layout ----
  const m = await b.newContext({ ...require('playwright').devices['iPhone 14'], ignoreHTTPSErrors: true, storageState: await ctx.storageState() });
  const mp = await m.newPage(); mp.on('pageerror', (e) => errs.push('mobile: ' + e.message));
  for (const r of ['contacts', 'screening', 'followme']) {
    await mp.goto(URL + '/#/' + r); await mp.locator('h1').first().waitFor(); await mp.waitForTimeout(300);
    check(await mp.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), `${r} fits an iPhone screen`);
    check(!(await mp.locator('body').innerText()).includes('[object'), `no stray object labels on ${r}`);
    if (SHOTS) await mp.screenshot({ path: `${SHOTS}/${r}-iphone.png` });
  }

  check(errs.length === 0, 'no page errors' + (errs.length ? ': ' + errs.join(' | ') : ''));
  await b.close();
  console.log(fails ? `${fails} FAILED` : 'ALL PASSED');
  process.exit(fails ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
