// Browser test for the Call flow map. Run it against a FRESH test install
// (it performs first-run setup and adds sample phones, menus and schedules):
//   SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck node test/e2e/callflow.js
// Set SIPDECK_SHOTS=/some/dir to save screenshots.
const { chromium, devices } = require('playwright');
const fs = require('fs');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const SHOTS = process.env.SIPDECK_SHOTS || ''; let fails = 0;
// Sample household: four phones, a ring group, an AI trunk, a main menu with
// a submenu (whose * key goes back), and an open-hours schedule.
async function seed() {
  const s = await (await fetch('/api/session')).json();
  const call = async (m, p, b) => {
    const r = await fetch('/api' + p, { method: m, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf }, body: b ? JSON.stringify(b) : undefined });
    if (!r.ok) throw new Error(`${m} ${p}: ${await r.text()}`);
    return r.json();
  };
  const d = (type, target, number = '') => ({ type, target, number });
  const E = {};
  for (const [n, name] of [['101', 'Kitchen'], ['102', 'Office'], ['103', 'Garage'], ['104', 'Bedroom']]) {
    E[name] = (await call('POST', '/extensions', { number: n, name, codecs: ['g722', 'ulaw'], max_contacts: 1, voicemail: true, outbound: true })).id;
  }
  const rg = (await call('POST', '/ringgroups', { number: '600', name: 'Whole house', members: Object.values(E), ring_seconds: 20, failover: d('voicemail', E.Kitchen) })).id;
  const tr = (await call('POST', '/trunks', { kind: 'ai', name: 'AI concierge', host: 'agent.example.com', port: 5060, transport: 'udp', codecs: ['ulaw'], enabled: true, match: [], headers: [] })).id;
  const sub = await call('POST', '/ivrs', { name: 'Family', options: [] });
  const main = await call('POST', '/ivrs', { name: 'Main menu', number: '700', direct_dial: true, fallback: d('ringgroup', rg), options: [
    { digit: '1', label: 'Kitchen', dest: d('extension', E.Kitchen) }, { digit: '2', label: 'Family', dest: d('ivr', sub.id) },
    { digit: '3', label: 'AI concierge', dest: d('trunk', tr, '100') }, { digit: '0', label: 'Everyone', dest: d('ringgroup', rg) }] });
  const { id: subId, ...subBody } = sub;
  subBody.options = [{ digit: '1', label: 'Office', dest: d('extension', E.Office) }, { digit: '2', label: 'Bedroom', dest: d('extension', E.Bedroom) }, { digit: '*', label: 'Back', dest: d('ivr', main.id) }];
  await call('PUT', '/ivrs/' + subId, subBody);
  const hours = await call('POST', '/timerules', { name: 'Open hours', override: '', open: d('ivr', main.id), closed: d('voicemail', E.Kitchen),
    ranges: [{ days: ['mon', 'tue', 'wed', 'thu', 'fri'], start: '08:00', end: '21:00' }, { days: ['sat', 'sun'], start: '09:00', end: '20:00' }] });
  await call('POST', '/inbound', { name: 'Main line', did: '+15551234567', dest: d('timerule', hours.id) });
  await call('POST', '/inbound', { name: 'Kids line', did: '+15559876543', dest: d('ringgroup', rg) });
  await call('POST', '/timerules', { name: 'Holiday mode', ranges: [], override: '', open: d('hangup', ''), closed: d('voicemail', E.Office) });
}

const check = (ok, m) => { console.log((ok ? 'PASS ' : 'FAIL ') + m); if (!ok) fails++; };
(async () => {
  const host = new globalThis.URL(URL).hostname;
  const b = await chromium.launch({ ...(process.env.HTTPS_PROXY ? { proxy: { server: process.env.HTTPS_PROXY, bypass: host } } : {}) });
  const ctx = await b.newContext({ viewport: { width: 1280, height: 900 }, ignoreHTTPSErrors: true });
  const p = await ctx.newPage(); globalThis.P = p; const errs = [];
  p.on('pageerror', (e) => errs.push(e.message));
  p.on('console', (m) => { if (m.type() === 'error' && !/service ?worker|SSL|status of 422/i.test(m.text())) errs.push(m.text()); });
  p.on('response', async (r) => { if (r.status() === 422) console.log('422', r.url(), await r.text()); });
  await p.goto(URL + '/');
  await p.getByLabel('Username').fill('garrett');
  await p.getByLabel('Password').fill('correct horse battery');
  await p.getByRole('button', { name: 'Create account' }).click();
  await p.waitForSelector('.content');
  await p.evaluate(seed);
  await p.goto(URL + '/#/flow'); await p.locator('.flowmap').waitFor();
  const flow = () => p.evaluate(() => fetch('/api/flow').then((r) => r.json()));
  const node = (title) => p.locator('.fnode', { has: p.locator('.fn-title', { hasText: new RegExp('^' + title + '$') }) }).first();
  const sheet = (name) => p.getByRole('dialog', { name });
  const settle = () => p.waitForTimeout(700);

  // fit and find
  await p.getByRole('button', { name: 'Fit everything on screen' }).click();
  await p.getByRole('button', { name: 'Find a menu, phone or number' }).click();
  await sheet('Find').getByLabel('Search the map').fill('family');
  await sheet('Find').locator('.group-row').first().click();
  await settle();
  check(await node('Family').isVisible(), 'search jumps to the Family menu');

  // 1. Tap the Family menu -> Add a key -> new submenu
  await node('Family').click();
  await sheet('Family').getByRole('button', { name: 'Add a key' }).click();
  await p.locator('.modal').getByRole('button', { name: 'Call menu' }).click();
  await p.locator('.modal').getByLabel('Which one').selectOption('__new');
  await p.locator('.modal').getByRole('button', { name: 'Save' }).click();
  await sheet('New call menu').getByLabel('Name').fill('Grandparents');
  await sheet('New call menu').getByRole('button', { name: 'Save' }).click();
  await sheet('New key in Family').getByLabel('Label (shown here only)').fill('Grandparents');
  await sheet('New key in Family').getByRole('button', { name: 'Save' }).click();
  await settle();
  let F = await flow();
  const gp = F.ivrs.find((m) => m.name === 'Grandparents');
  check(gp && F.ivrs.find((m) => m.name === 'Family').options.some((o) => o.digit === '3' && o.dest.target === gp.id), 'added key 3 → new "Grandparents" submenu');
  check(await sheet('Family').isVisible(), 'detail sheet reopens on the refreshed map');
  await sheet('Family').getByRole('button', { name: 'Done' }).click();
  check(await node('Grandparents').count() > 0, 'new submenu drawn on the map');

  // 2. Schedule: change the Closed branch and force open
  await p.getByRole('button', { name: 'Fit everything on screen' }).click();
  await node('Open hours').click();
  await sheet('Open hours').locator('.group-row', { hasText: 'While closed' }).getByRole('button', { name: 'Change' }).click();
  await p.locator('.modal').getByRole('button', { name: 'Ring a group' }).click();
  await p.locator('.modal').getByRole('button', { name: 'Save' }).click();
  await settle();
  F = await flow();
  check(F.timerules.find((t) => t.name === 'Open hours').closed.type === 'ringgroup', 'after-hours branch now rings a group');
  await sheet('Open hours').getByRole('button', { name: 'Force open' }).click();
  await settle();
  F = await flow();
  const oh = F.timerules.find((t) => t.name === 'Open hours');
  check(oh.override === 'open' && F.open_now[oh.id], 'force open saved');
  await sheet('Open hours').getByRole('button', { name: 'Done' }).click();
  check(await p.locator('.wire.live').count() > 0 && await p.locator('.wire.idle').count() > 0, 'active branch solid, inactive dashed');

  // 3. Tap a leaf (Kitchen) -> change the branch that leads to it
  await p.getByRole('button', { name: 'Fit everything on screen' }).click(); await settle();
  await node('Kitchen').click();
  await sheet('Kitchen').getByRole('button', { name: 'Change' }).first().click();
  await p.getByRole('dialog', { name: /^Key 1 in Main menu/ }).getByLabel('Label (shown here only)').fill('Cook');
  await p.getByRole('dialog', { name: /^Key 1 in Main menu/ }).getByRole('button', { name: 'Save' }).click();
  await settle();
  F = await flow();
  check(F.ivrs.find((m) => m.name === 'Main menu').options.find((o) => o.digit === '1').label === 'Cook', 'renamed key 1 from the leaf’s sheet');

  // 4. Remove a key
  await p.getByRole('button', { name: 'Fit everything on screen' }).click(); await settle();
  await node('AI concierge').click();
  await sheet('AI concierge').getByRole('button', { name: 'Change' }).first().click();
  await p.locator('.modal').getByRole('button', { name: 'Remove this key' }).click();
  await sheet('Are you sure?').getByRole('button', { name: 'Remove' }).click();
  await settle();
  F = await flow();
  check(!F.ivrs.find((m) => m.name === 'Main menu').options.some((o) => o.digit === '3'), 'removed key 3');

  // 5. Collapse/expand with the junction dot
  await p.getByRole('button', { name: 'Fit everything on screen' }).click(); await settle();
  const before = await p.locator('.fnode').count();
  await p.getByRole('button', { name: /Hide branches under Family/ }).first().click();
  const after = await p.locator('.fnode').count();
  await p.getByRole('button', { name: /Show \d+ branches under Family/ }).first().click();
  check(after < before && await p.locator('.fnode').count() === before, `junction dot collapses and expands (${before} → ${after} → ${before})`);

  // 6. Drag to pan, ctrl+wheel to zoom
  const cam0 = JSON.parse(await p.evaluate(() => sessionStorage.getItem('flowCam')));
  const box = await p.locator('.flowmap').boundingBox();
  await p.mouse.move(box.x + box.width - 60, box.y + box.height - 40); await p.mouse.down();
  await p.mouse.move(box.x + box.width - 160, box.y + box.height - 100, { steps: 5 }); await p.mouse.up();
  const cam1 = JSON.parse(await p.evaluate(() => sessionStorage.getItem('flowCam')));
  check(Math.round(cam0.x - cam1.x) === 100 && Math.round(cam0.y - cam1.y) === 60, 'drag pans the map');
  await p.keyboard.down('Control'); await p.mouse.wheel(0, -200); await p.keyboard.up('Control');
  const cam2 = JSON.parse(await p.evaluate(() => sessionStorage.getItem('flowCam')));
  check(cam2.s > cam1.s, 'ctrl+wheel zooms in');

  // 7. Add a catch-all number from the + button
  await p.getByRole('button', { name: 'Add a number, menu or schedule' }).click();
  await sheet('Add').getByRole('button', { name: /Phone number/ }).click();
  await p.locator('.modal').getByLabel('Name', { exact: true }).fill('Catch all');
  check(await p.locator('.modal').getByText('No need to type it.').isVisible() && await p.locator('.modal input[value=any]').isChecked(), 'catch-all needs no number typed');
  await p.locator('.modal').getByRole('button', { name: 'Next' }).click();
  await p.locator('.modal').getByRole('button', { name: 'Schedule' }).click();
  await p.locator('.modal').getByLabel('Which one').selectOption({ label: 'Holiday mode' });
  await p.locator('.modal').getByRole('button', { name: 'Save' }).click();
  await settle();
  F = await flow();
  check(F.inbound.some((r) => r.did === 'any' && r.dest.type === 'timerule'), 'added catch-all number → schedule');

  // 8. List view toggle and back
  await p.getByRole('button', { name: 'Show as a list' }).click();
  await p.getByRole('button', { name: 'Show as a map' }).waitFor();
  check(await p.locator('.flow-root').count() >= 3, 'list view shows every number');
  check(!(await p.locator('.flow').innerText()).includes('Dial 700'), 'numbers dialled inside the house are on their own tab');
  await p.getByRole('button', { name: 'Show as a map' }).click(); await p.locator('.flowmap').waitFor();

  // 9. Changing where a number goes keeps its spam setting.
  const kids = F.inbound.find((r) => r.name === 'Kids line');
  const find = async (t) => {
    await p.getByRole('button', { name: 'Find a menu, phone or number' }).click();
    await sheet('Find').getByLabel('Search the map').fill(t);
    await sheet('Find').locator('.group-row').first().click();
    await settle();
  };
  await find('Kids line');
  await node('\\(555\\) 987-6543').click();
  await p.getByRole('dialog').getByRole('button', { name: 'Edit' }).click();
  await p.locator('#num-screen').uncheck();
  await p.getByRole('dialog').getByRole('button', { name: 'Save' }).click();
  await settle();
  await find('Kids line');
  await node('\\(555\\) 987-6543').click();
  await p.getByRole('dialog').getByRole('button', { name: 'Change' }).first().click();
  await p.locator('.modal').last().getByRole('button', { name: 'Hold music' }).waitFor();
  await p.locator('.modal').last().getByRole('button', { name: 'Ring a phone' }).click();
  await p.locator('.modal').last().getByRole('button', { name: 'Save' }).click();
  await settle();
  F = await flow();
  const k2 = F.inbound.find((r) => r.id === kids.id);
  check(k2.skip_screening === true && k2.dest.type === 'extension' && k2.did === kids.did, 'number edited; spam setting survives a new destination');

  // 10. Calls going out.
  const post = (pth, body, m = 'POST') => p.evaluate(async ([pth, body, m]) => { const s = await (await fetch('/api/session')).json();
    return (await fetch('/api' + pth, { method: m, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf }, body: JSON.stringify(body) })).json(); }, [pth, body, m]);
  await p.getByRole('button', { name: 'Going out' }).click();
  await p.getByText('No phone line yet').waitFor();
  check(await p.getByText('You don’t enter numbers here.').isVisible(), 'explains outgoing calls');
  await post('/trunks', { kind: 'telnyx', name: 'Main line', host: 'sip.telnyx.com', port: 5060, transport: 'udp', codecs: ['ulaw'], enabled: true, register: true, e164: true, username: 'u', secret: 'secret-1234567', caller_id_num: '+15551234567', match: [], headers: [] });
  await p.reload();
  await p.locator('#out-allow').click();
  await p.locator('.out-rule').nth(1).waitFor();
  F = await flow();
  check(F.outbound.length === 2 && F.emergency && !JSON.stringify(F).includes('secret-1234567'), 'one press allows 911, US and Canada');
  check(/US and Canada[\s\S]*Main line[\s\S]*\(555\) 123-4567/.test(await p.locator('.out-rule').nth(1).innerText()), 'rule reads: dialled, line, number shown');
  const tryIt = async (n) => { const d = p.waitForResponse(/flow\/try/); await p.locator('#try-num').fill(n); await p.getByRole('button', { name: 'Check' }).click(); await d; await p.waitForTimeout(150); return p.locator('#try-out').innerText(); };
  check(/Goes out on Main line/.test(await tryIt('555 234 5678')), 'try an outside number');
  check(/Rings Office/.test(await tryIt('102')), 'try an inside number');
  check(/Nothing happens/.test(await tryIt('01144207946')), 'try a number no rule covers');
  check(/digits/.test(await tryIt('abc')), 'letters are explained');
  if (SHOTS) await p.screenshot({ path: `${SHOTS}/callflow-out.png`, fullPage: true });
  await p.locator('.out-rule').nth(1).getByRole('button', { name: 'Change' }).click();
  await p.getByRole('dialog').locator('label.choice', { hasText: 'Other countries' }).locator('input').check();
  await p.getByRole('dialog').getByRole('button', { name: 'Save' }).click();
  await p.locator('.out-main', { hasText: 'Other countries' }).waitFor();
  check((await flow()).outbound[1].patterns.includes('011.'), 'rule changed without typing patterns');
  await p.getByRole('button', { name: 'More for Emergency 911' }).click();
  await p.getByRole('menuitem', { name: 'Remove' }).click();
  await p.getByRole('dialog').getByRole('button', { name: 'Remove' }).click();
  await p.locator('#out-911').click();
  await p.locator('#out-911').waitFor({ state: 'detached' });
  check((await flow()).emergency, 'warns when 911 is missing, and fixes it');
  await p.getByRole('button', { name: 'Coming in' }).click(); await p.locator('.flowmap').waitFor();

  // 11. Shared mailboxes
  const mb = await post('/mailboxes', { number: '300', name: 'Downstairs', pin: '', email: '' });
  const kit = (await p.evaluate(() => fetch('/api/extensions').then((r) => r.json()))).find((e) => e.number === '101');
  const { id: kitId, ...kitBody } = kit;
  await post('/extensions/' + kitId, { ...kitBody, mailbox_id: mb.id }, 'PUT');
  await p.reload(); await p.locator('.flowmap').waitFor();
  F = await flow();
  check(F.mailboxes.length === 1 && F.mailboxes[0].id === mb.id && F.mailboxes[0].number === '300', 'the map data lists the shared mailbox');
  check(F.extensions.find((e) => e.number === '101').box === mb.id && !F.extensions.find((e) => e.number === '102').box, 'and says whose voicemail goes there');
  await p.getByRole('button', { name: 'Fit everything on screen' }).click(); await settle();
  await find('Whole house');
  await node('Whole house').click();
  await sheet('Whole house').locator('.group-row', { hasText: 'If nobody answers' }).getByRole('button', { name: 'Change' }).click();
  await p.locator('.modal').last().getByRole('button', { name: 'Voicemail' }).click();
  const offered = await p.locator('.modal').last().getByLabel('Which one').locator('option').allInnerTexts();
  check(offered.includes('Downstairs · 300') && offered.some((t) => /Kitchen/.test(t)), 'the voicemail choice offers shared boxes and people');
  await p.locator('.modal').last().getByLabel('Which one').selectOption({ label: 'Downstairs · 300' });
  await p.locator('.modal').last().getByRole('button', { name: 'Save' }).click();
  await settle();
  F = await flow();
  check(F.ringgroups.find((g) => g.name === 'Whole house').failover.target === mb.id, 'a ring group can end in a shared mailbox');
  check(await sheet('Whole house').getByText('Voicemail for Downstairs · 300').isVisible(), 'and its text names the box');
  await sheet('Whole house').getByRole('button', { name: 'Done' }).click();
  await find('Kids line'); // the Kids line rings the group
  check(await node('Downstairs voicemail').count() > 0, 'the map draws the shared box as a voicemail box');
  await p.getByRole('button', { name: 'Going out' }).click();
  check(/Downstairs/.test(await tryIt('300')), '“What happens if I dial” names the shared mailbox');
  await p.getByRole('button', { name: 'Coming in' }).click(); await p.locator('.flowmap').waitFor();

  const ap = await p.evaluate(() => fetch('/api/session').then((r) => r.json()).then((s) => fetch('/api/apply', { method: 'POST', headers: { 'X-CSRF-Token': s.csrf } })).then((r) => r.status));
  check(ap === 200, 'apply renders the new config');
  await p.getByRole('button', { name: 'Fit everything on screen' }).click(); await settle();
  if (SHOTS) await p.screenshot({ path: `${SHOTS}/callflow-desktop.png` });

  // phone: pinch zoom + sheet look
  const ph = await b.newContext({ ...devices['iPhone 15 Pro'], ignoreHTTPSErrors: true });
  await ph.addCookies(await ctx.cookies());
  const pp = await ph.newPage(); pp.on('pageerror', (e) => errs.push('phone ' + e.message));
  await pp.goto(URL + '/#/flow'); await pp.locator('.flowmap').waitFor();
  check(!(await pp.evaluate(() => document.documentElement.scrollWidth > window.innerWidth + 1)), 'phone: no sideways page scrolling');
  await pp.evaluate(() => localStorage.setItem('sipdeck-install-hint', 'no'));
  await pp.reload(); await pp.locator('.flowmap').waitFor();
  if (SHOTS) await pp.screenshot({ path: `${SHOTS}/callflow-phone.png` });
  await pp.locator('.fnode', { has: pp.locator('.fn-title', { hasText: /^Open hours$/ }) }).first().tap();
  await pp.getByRole('dialog').waitFor(); await pp.waitForTimeout(300);
  if (SHOTS) await pp.screenshot({ path: `${SHOTS}/callflow-phone-sheet.png` });
  check(errs.length === 0, 'no console errors ' + JSON.stringify(errs));
  await b.close(); console.log(fails ? 'FAILS ' + fails : 'ALL PASS'); process.exit(fails ? 1 : 0);
})().catch(async (e) => { console.error(e.message.split('\n')[0]); if (SHOTS) try { await globalThis.P.screenshot({ path: SHOTS + '/callflow-fail.png' }); } catch {} process.exit(2); });
