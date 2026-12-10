// Browser test for Phone settings (bulk editor + pictures), Intercom & paging
// and Home Assistant buttons. Run it against a FRESH test install:
//   SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_SETUP_TOKEN_FILE=/var/lib/sipdeck/setup-token node test/e2e/phones.js
// Set SIPDECK_SHOTS=/some/dir to save screenshots.
const { chromium } = require('playwright');
const fs = require('fs');
const zlib = require('zlib');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const TOKEN = fs.readFileSync(process.env.SIPDECK_SETUP_TOKEN_FILE, 'utf8').trim();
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
  await p.getByLabel('Setup token').fill(TOKEN);
  await p.getByLabel('Admin username').fill('garrett');
  await p.getByLabel('Password').fill('correct horse battery');
  await p.getByRole('button', { name: 'Create admin' }).click();
  await p.waitForSelector('.content');
  await p.evaluate(seed);
  const api = (m, path, body) => p.evaluate(async ([m, path, body]) => {
    const s = await (await fetch('/api/session')).json();
    const r = await fetch('/api' + path, { method: m, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf }, body: body ? JSON.stringify(body) : undefined });
    return r.json();
  }, [m, path, body]);
  const sheet = (name) => p.getByRole('dialog', { name });
  const shot = async (n) => { if (SHOTS) await p.screenshot({ path: `${SHOTS}/${n}.png` }); };

  // ---- Phone settings grid ----
  await p.goto(URL + '/#/phonesettings'); await p.getByRole('button', { name: 'Select Kitchen T54W' }).or(p.getByLabel('Select Kitchen T54W')).first().waitFor();
  check(await p.locator('tbody tr').count() === 4, 'grid lists every phone');
  check(await p.locator('.cellbtn.inh', { hasText: 'Ring 2' }).count() >= 1, 'inherited profile value shown');
  await p.getByLabel('Select all').check();
  check(await p.locator('.selbar').isVisible(), 'selection bar appears');
  await p.getByRole('button', { name: 'Change a setting' }).click();
  const cs = sheet('Change a setting');
  await cs.getByLabel('Setting', { exact: true }).selectOption('ringtone');
  await cs.getByLabel('Ring tone').selectOption('5');
  check(await cs.getByText('Grandstream, Poly phones ignore this setting.').isVisible(), 'warns which brands ignore a setting');
  await shot('ps-change');
  await cs.getByRole('button', { name: 'Apply' }).click();
  await p.locator('.cellbtn.own', { hasText: 'Ring 5' }).first().waitFor();
  let phones = await api('GET', '/phones');
  check(phones.every((x) => x.settings?.ringtone === '5'), 'bulk change saved on all 4 phones');
  // tap one cell -> edit just that phone
  await p.locator('tbody tr', { hasText: 'Office T48U' }).locator('.cellbtn', { hasText: 'Ring 5' }).click();
  await sheet('Change a setting').getByLabel('Ring tone').selectOption('7');
  await sheet('Change a setting').getByRole('button', { name: 'Apply' }).click();
  await p.locator('.cellbtn.own', { hasText: 'Ring 7' }).waitFor();
  phones = await api('GET', '/phones');
  check(phones.filter((x) => x.settings?.ringtone === '7').length === 1, 'tapping a cell edits only that phone');
  // reset
  await p.getByLabel('Select all').check();
  await p.getByRole('button', { name: 'Reset' }).click();
  await sheet('Reset to profile').getByRole('button', { name: 'Reset' }).click();
  await p.locator('.cellbtn.inh', { hasText: 'Ring 2' }).first().waitFor();
  phones = await api('GET', '/phones');
  check(phones.every((x) => !x.settings), 'reset returns phones to the profile');
  await shot('ps-grid');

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
  await p.getByRole('button', { name: 'Profiles', exact: true }).click();
  await p.getByRole('button', { name: 'Edit' }).first().click();
  const pe = sheet('Edit profile');
  await pe.getByLabel('Answer intercom & pages').selectOption('0');
  await pe.getByRole('button', { name: 'Save' }).click();
  await p.getByText('Answer intercom & pages: Off').waitFor();
  check(true, 'profile editor uses friendly controls');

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
  const kl = sheet('New key layout');
  await kl.getByRole('button', { name: 'Intercom for every extension' }).click();
  check(await kl.locator('.keygrid select').first().inputValue() === 'intercom', 'layout editor adds intercom keys');
  await kl.getByRole('button', { name: 'Cancel' }).click();

  // ---- call flow can route to a page group ----
  const pgid = (await api('GET', '/pagegroups'))[0].id;
  await api('POST', '/inbound', { name: 'Doorbell', did: '5550000', dest: { type: 'page', target: pgid, number: '' } });
  await p.goto(URL + '/#/flow'); await p.locator('.flowmap').waitFor();
  check(await p.locator('.fn-title', { hasText: 'Whole house' }).count() > 0, 'call flow shows a page group destination');
  await shot('flow-page');

  // ---- phone layout on an iPhone ----
  // Provisioning URL: password hidden until Show (fresh sign-in, so no prompt).
  await p.goto(URL + '/#/phones'); await p.locator('#prov-url').waitFor();
  check((await p.locator('#prov-url').innerText()).includes('••••••••'), 'provisioning URL hides its password');
  await p.click('#prov-show');
  await p.waitForFunction(() => !document.querySelector('#prov-url').textContent.includes('••••'));
  check(/^http:\/\/prov[a-z0-9]+:[^@•]{20,}@/.test(await p.locator('#prov-url').innerText()) && (await p.locator('#prov-show').innerText()) === 'Hide', 'Show reveals the full URL');

  const m = await b.newContext({ ...require('playwright').devices['iPhone 14'], ignoreHTTPSErrors: true, storageState: await ctx.storageState() });
  const mp = await m.newPage(); mp.on('pageerror', (e) => errs.push('mobile: ' + e.message));
  await mp.goto(URL + '/#/phonesettings'); await mp.locator('tbody tr').first().waitFor();
  check(await mp.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), 'phone settings fits an iPhone screen');
  check(!(await mp.locator('body').innerText()).includes('[object'), 'no stray object labels on iPhone');
  if (SHOTS) await mp.screenshot({ path: `${SHOTS}/ps-iphone.png` });

  check(errs.length === 0, 'no page errors' + (errs.length ? ': ' + errs.join(' | ') : ''));
  await b.close();
  console.log(fails ? `${fails} FAILED` : 'ALL PASSED');
  process.exit(fails ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
