// Browser test for Phone settings (bulk editor + pictures), Intercom & paging
// and Home Assistant buttons. Run it against a FRESH test install:
//   SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck node test/e2e/phones.js
// Set SIPDECK_SHOTS=/some/dir to save screenshots.
const { chromium } = require('playwright');
const fs = require('fs');
const zlib = require('zlib');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const SHOTS = process.env.SIPDECK_SHOTS || ''; let fails = 0;
const check = (ok, m) => { console.log((ok ? 'PASS ' : 'FAIL ') + m); if (!ok) fails++; };

// A 640x400 gradient PNG, made without any image library.
function png() {
  const w = 640, hh = 400, rows = [];
  for (let y = 0; y < hh; y++) { const r = Buffer.alloc(1 + w * 3); for (let x = 0; x < w; x++) r.set([x * 255 / w, y * 255 / hh, 170], 1 + x * 3); rows.push(r); }
  const crc = (b) => { let c, t = []; for (let n = 0; n < 256; n++) { c = n; for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1; t[n] = c >>> 0; } c = 0xffffffff; for (const x of b) c = t[(c ^ x) & 255] ^ (c >>> 8); return (c ^ 0xffffffff) >>> 0; };
  const chunk = (type, data) => { const l = Buffer.alloc(4); l.writeUInt32BE(data.length); const td = Buffer.concat([Buffer.from(type), data]); const c = Buffer.alloc(4); c.writeUInt32BE(crc(td)); return Buffer.concat([l, td, c]); };
  const ihdr = Buffer.alloc(13); ihdr.writeUInt32BE(w, 0); ihdr.writeUInt32BE(hh, 4); ihdr.set([8, 2, 0, 0, 0], 8);
  return Buffer.concat([Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]), chunk('IHDR', ihdr), chunk('IDAT', zlib.deflateSync(Buffer.concat(rows))), chunk('IEND', Buffer.alloc(0))]);
}

async function seed() {
  const s = await (await fetch('/api/session')).json();
  const call = async (m, p, b) => {
    const r = await fetch('/api' + p, { method: m, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf }, body: b ? JSON.stringify(b) : undefined });
    if (!r.ok) throw new Error(`${m} ${p}: ${await r.text()}`);
    return r.json();
  };
  const E = {};
  for (const [n, name] of [['101', 'Kitchen'], ['102', 'Office'], ['103', 'Garage'], ['104', 'Bedroom']]) {
    E[name] = (await call('POST', '/extensions', { number: n, name, codecs: ['g722', 'ulaw'], max_contacts: 1, voicemail: true })).id;
  }
  const prof = await call('POST', '/settingprofiles', { name: 'House', settings: { time_format: '12', web_ui: '0', ringtone: '2' } });
  const phones = [['Kitchen T54W', 'yealink', 'T54W', 'Kitchen', '805ec0000001'], ['Office T48U', 'yealink', 'T48U', 'Office', '805ec0000002'],
    ['Garage GRP2615', 'grandstream', 'GRP2615', 'Garage', '000b82000003'], ['Bedroom VVX 450', 'poly', 'VVX 450', 'Bedroom', '0004f2000004']];
  for (const [name, vendor, model, ext, mac] of phones) {
    await call('POST', '/phones', { name, vendor, model, mac, extension_id: E[ext], setting_profile_id: prof.id, key_overrides: [] });
  }
}

(async () => {
  const host = new globalThis.URL(URL).hostname;
  const b = await chromium.launch({ ...(process.env.HTTPS_PROXY ? { proxy: { server: process.env.HTTPS_PROXY, bypass: host } } : {}) });
  const ctx = await b.newContext({ viewport: { width: 1280, height: 900 }, ignoreHTTPSErrors: true });
  const p = await ctx.newPage(); const errs = [];
  p.on('pageerror', (e) => errs.push(e.message));
  p.on('console', (m) => { if (m.type() === 'error' && !/service ?worker|SSL|502|Bad Gateway/i.test(m.text())) errs.push(m.text()); });
  await p.goto(URL + '/');
  await p.getByLabel('Username').fill('garrett');
  await p.getByLabel('Password').fill('correct horse battery');
  await p.getByRole('button', { name: 'Create account' }).click();
  await p.waitForSelector('.content');
  await p.evaluate(seed);
  const api = (m, path, body) => p.evaluate(async ([m, path, body]) => {
    const s = await (await fetch('/api/session')).json();
    const r = await fetch('/api' + path, { method: m, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf }, body: body ? JSON.stringify(body) : undefined });
    return r.json();
  }, [m, path, body]);
  const sheet = (name) => p.getByRole('dialog', { name });
  const shot = async (n) => { if (SHOTS) await p.screenshot({ path: `${SHOTS}/${n}.png` }); };

  // ---- Phone settings ----
  await p.goto(URL + '/#/phonesettings');
  const item = (n) => p.locator('.ps-item', { hasText: n });
  await item('All phones').waitFor();
  check(await p.locator('.ps-item').count() === 5, 'lists every phone, and All phones');
  check((await p.locator('#ps-ringtone option:checked').innerText()).includes('Ring 2 (from a saved set)') || (await p.locator('#ps-ringtone option:checked').innerText()).includes('saved set'), 'shows what a saved set already chose');
  check(await p.getByText(/Yealink phones only/).first().isVisible(), 'says which brands a setting works on');
  const saved = () => p.waitForResponse((r) => r.url().endsWith('/phones/bulk') && r.ok());
  const save = async () => { const d = saved(); await p.locator('.ps-actions button[type=submit]').click(); await d; await p.waitForTimeout(500); };
  check(await p.locator('.ps-actions button[type=submit]').isDisabled(), 'nothing to save until something changes');
  await p.locator('#ps-ringtone').selectOption('5');
  await shot('ps-all');
  await save();
  let phones = await api('GET', '/phones');
  check(phones.every((x) => x.settings?.ringtone === '5' && Object.keys(x.settings).length === 1), 'All phones: only the changed setting is sent');
  await item('Office T48U').click();
  await p.locator('#ps-ringtone').selectOption('7');
  await p.locator('#ps-ring_volume').fill('12');
  await save();
  phones = await api('GET', '/phones');
  check(phones.filter((x) => x.settings?.ringtone === '7' && x.settings?.ring_volume === '12').length === 1 && phones.filter((x) => x.settings?.ringtone === '5').length === 3, 'one phone: only that phone changes');
  await item('All phones').click();
  check(await p.locator('#ps-ringtone option:checked').innerText() === 'Different on each phone', 'All phones says when they differ');
  await p.locator('#ps-time_format').selectOption('24');
  await save();
  phones = await api('GET', '/phones');
  check(phones.some((x) => x.settings?.ringtone === '7') && phones.every((x) => x.settings?.time_format === '24'), 'saving leaves differing settings alone');
  // unsaved changes are not lost silently
  await p.locator('#ps-time_format').selectOption('12');
  await item('Kitchen T54W').click();
  await p.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click();
  check(await p.locator('.ps-panel h2').innerText() === 'All phones', 'asks before dropping unsaved changes');
  await p.locator('#ps-time_format').selectOption('24');
  // several
  await p.locator('#ps-several').click();
  await item('Office T48U').click();
  await p.locator('.ps-panel h2', { hasText: '2 phones' }).waitFor();
  check(true, 'can choose several phones');
  await p.locator('#ps-several').click();
  await item('All phones').click();
  await p.locator('#ps-reset').click();
  const cleared = saved();
  await p.getByRole('dialog').getByRole('button', { name: 'Start over' }).click();
  await cleared; await p.waitForTimeout(400);
  phones = await api('GET', '/phones');
  check(phones.every((x) => !x.settings), 'Start over clears what was set on the phones');

  // ---- Pictures ----
  await p.getByRole('button', { name: 'Pictures', exact: true }).click();
  await p.getByRole('button', { name: 'Add pictures' }).waitFor();
  await p.locator('input[type=file]').setInputFiles({ name: 'family.png', mimeType: 'image/png', buffer: png() });
  await p.locator('.piccard').first().waitFor();
  check(await p.locator('.piccard img').evaluate((i) => i.complete && i.naturalWidth === 480), 'picture preview renders at phone size');
  await p.getByRole('button', { name: 'Use on phones…' }).click();
  const us = sheet('Use “family”');
  await us.locator('label', { hasText: 'Kitchen T54W' }).locator('input').check();
  await us.locator('label', { hasText: 'Office T48U' }).locator('input').check();
  await us.getByRole('button', { name: 'Apply' }).click();
  await p.getByText('2 phones', { exact: true }).waitFor();
  phones = await api('GET', '/phones');
  check(phones.filter((x) => x.wallpaper).length === 2, 'picture assigned to two phones');
  await shot('ps-pictures');
  const cfg = await api('GET', '/phones/' + phones.find((x) => x.name === 'Kitchen T54W').id + '/config');
  check(/wallpaper_upload\.url = http:\/\/\*{8}@.*\/wp-805ec0000001-[0-9a-f]{16}\.jpg/.test(cfg.config), 'Yealink config downloads the wallpaper');

  // ---- Profiles ----
  await p.getByRole('button', { name: 'Saved sets', exact: true }).click();
  await p.getByRole('button', { name: 'Edit' }).first().click();
  const pe = sheet('Edit saved set');
  await pe.getByLabel('Answer intercom & pages').selectOption('0');
  await pe.getByRole('button', { name: 'Save' }).click();
  await p.getByText('Answer intercom & pages: Off').waitFor();
  check(true, 'saved set editor uses friendly controls');

  // ---- Intercom & paging ----
  await p.goto(URL + '/#/intercom'); await p.getByRole('button', { name: 'New page group' }).waitFor();
  check(await p.getByText('*80101').isVisible(), 'intercom code shown with an example');
  await p.getByRole('button', { name: 'New page group' }).click();
  const pg = sheet('New page group');
  await pg.getByLabel('Name').fill('Whole house');
  await pg.getByLabel('Number to dial').fill('800');
  await pg.getByText('Two-way').click();
  await pg.getByRole('button', { name: 'Save' }).click();
  await p.locator('td', { hasText: 'Whole house' }).waitFor();
  check((await api('GET', '/pagegroups'))[0]?.members.length === 4, 'page group created with every phone');
  await shot('intercom');
  // intercom key for Office onto Kitchen phone, key 3
  await p.getByRole('button', { name: '102 · Office' }).click();
  const ik = sheet('Intercom key for Office');
  await ik.getByLabel('Which key').fill('3');
  await ik.locator('label', { hasText: 'Kitchen T54W' }).locator('input').check();
  await ik.getByRole('button', { name: 'Program key' }).click();
  await p.waitForTimeout(500);
  phones = await api('GET', '/phones');
  const kit = phones.find((x) => x.name === 'Kitchen T54W');
  check(kit.key_overrides[2]?.type === 'intercom' && kit.key_overrides[2]?.value === '102', 'intercom key programmed');

  // ---- Home Assistant ----
  await p.goto(URL + '/#/homeassistant'); await p.getByRole('button', { name: 'New button' }).waitFor();
  await p.getByLabel('Home Assistant address').fill('http://homeassistant.local:8123');
  await p.getByRole('button', { name: 'Save', exact: true }).click();
  await p.waitForTimeout(400);
  await p.getByRole('button', { name: 'New button' }).click();
  const hb = sheet('New button');
  await hb.getByLabel('Name').fill('Goodnight');
  await hb.getByLabel('Webhook ID').fill('http://homeassistant.local:8123/api/webhook/-my_existing_hook');
  await hb.getByRole('button', { name: 'Save' }).click();
  const setup = sheet('Set up “Goodnight”');
  await setup.waitFor();
  check(await setup.getByText('http://homeassistant.local:8123/api/webhook/-my_existing_hook').isVisible(), 'existing webhook URL accepted and shown');
  check((await setup.locator('pre').textContent()).includes('- GET'), 'suggested automation allows GET');
  await shot('ha-setup');
  await setup.getByRole('button', { name: 'Done' }).click();
  await p.getByRole('button', { name: 'Add to phones…' }).click();
  const ap = sheet('Phone key: Goodnight');
  await ap.getByLabel('Which key').fill('4');
  await ap.locator('label', { hasText: 'Kitchen T54W' }).locator('input').check();
  await ap.locator('label', { hasText: 'Garage GRP2615' }).locator('input').check();
  await ap.getByRole('button', { name: 'Program key' }).click();
  await p.waitForTimeout(500);
  phones = await api('GET', '/phones');
  const k2 = phones.find((x) => x.name === 'Kitchen T54W');
  const c2 = await api('GET', '/phones/' + k2.id + '/config');
  check(/linekey\.4\.type = 17/.test(c2.config) && c2.config.includes('linekey.4.value = http://homeassistant.local:8123/api/webhook/-my_existing_hook?extension=101&phone=805ec0000001'), 'Yealink key opens the webhook URL directly');
  const g2 = await api('GET', '/phones/' + phones.find((x) => x.name === 'Garage GRP2615').id + '/config');
  check(/<P312>\*901<\/P312>/.test(g2.config), 'Grandstream key dials the fallback code');
  await shot('ha');

  // ---- key layout editor knows the new key types ----
  await p.goto(URL + '/#/keyprofiles'); await p.getByRole('button', { name: 'Add' }).click();
  const kl = sheet('New button layout');
  await kl.getByRole('button', { name: 'Intercom for everyone' }).click();
  check(await kl.locator('.keygrid select').first().inputValue() === 'intercom', 'layout editor adds intercom keys');
  await kl.getByRole('button', { name: 'Cancel' }).click();

  // ---- call park: one button adds the park key and three busy lights ----
  await p.getByRole('button', { name: 'Add' }).click();
  const pk = sheet('New button layout');
  await pk.getByLabel('Name').fill('Parking');
  await pk.getByRole('button', { name: 'Call park and 3 spots' }).click();
  await pk.getByRole('button', { name: 'Save' }).click();
  await pk.waitFor({ state: 'hidden' });
  const parkLayout = (await api('GET', '/keyprofiles')).find((x) => x.name === 'Parking');
  check(JSON.stringify((parkLayout?.keys || []).map((k) => [k.type, k.value, k.label])) === JSON.stringify([['park', '', 'Park'], ['blf', '71', 'Parked 1'], ['blf', '72', 'Parked 2'], ['blf', '73', 'Parked 3']]), 'Call park and 3 spots stores the park key and three busy lights');

  // ---- call flow can route to a page group ----
  const pgid = (await api('GET', '/pagegroups'))[0].id;
  await api('POST', '/inbound', { name: 'Doorbell', did: '5550000', dest: { type: 'page', target: pgid, number: '' } });
  await p.goto(URL + '/#/flow'); await p.locator('.flowmap').waitFor();
  check(await p.locator('.fn-title', { hasText: 'Whole house' }).count() > 0, 'call flow shows a page group destination');
  await shot('flow-page');

  // ---- a phone added as "Someone new" gets a full extension ----
  if (process.env.SIPDECK_PROV) {
    await fetch(process.env.SIPDECK_PROV + '/805ec0aabb99.cfg', { headers: { 'User-Agent': 'Yealink SIP-T48S 66.86.0.15 80:5e:c0:aa:bb:99' } });
    const dev = (await api('GET', '/discovery')).find((d) => d.mac === '805ec0aabb99');
    await api('POST', '/discovery/' + dev.id + '/adopt', { name: 'Guest room', extension_id: 'new' });
    const made = (await api('GET', '/extensions')).find((e) => e.name === 'Guest room');
    check(made && made.outbound === true && made.pickup_group === 1, 'a phone added as Someone new gets outside calls and pickup group 1');
  } else console.log('SKIP adding a phone as Someone new (set SIPDECK_PROV)');

  // ---- phone layout on an iPhone ----
  // Provisioning URL: password hidden until Show (fresh sign-in, so no prompt).
  await p.goto(URL + '/#/phones'); await p.locator('#phone-help summary').click(); await p.locator('#prov-url').waitFor();
  check((await p.locator('#prov-url').innerText()).includes('••••••••'), 'provisioning URL hides its password');
  await p.click('#prov-show');
  await p.waitForFunction(() => !document.querySelector('#prov-url').textContent.includes('••••'));
  check(/^http:\/\/prov[a-z0-9]+:[^@•]{20,}@/.test(await p.locator('#prov-url').innerText()) && (await p.locator('#prov-show').innerText()) === 'Hide', 'Show reveals the full URL');

  const m = await b.newContext({ ...require('playwright').devices['iPhone 14'], ignoreHTTPSErrors: true, storageState: await ctx.storageState() });
  const mp = await m.newPage(); mp.on('pageerror', (e) => errs.push('mobile: ' + e.message));
  await mp.goto(URL + '/#/phonesettings'); await mp.locator('.ps-item').first().waitFor();
  check(await mp.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), 'phone settings fits an iPhone screen');
  check(!(await mp.locator('body').innerText()).includes('[object'), 'no stray object labels on iPhone');
  if (SHOTS) await mp.screenshot({ path: `${SHOTS}/ps-iphone.png` });

  check(errs.length === 0, 'no page errors' + (errs.length ? ': ' + errs.join(' | ') : ''));
  await b.close();
  console.log(fails ? `${fails} FAILED` : 'ALL PASSED');
  process.exit(fails ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
