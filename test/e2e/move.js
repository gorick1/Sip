// Browser test for moving from FreePBX. Run it against a FRESH test install
// (Asterisk not needed). SIPDECK_FREEPBX is a backup made by test/fakefreepbx:
//   go run ./test/fakefreepbx /tmp/backup.tar.gz
//   SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_FREEPBX=/tmp/backup.tar.gz node test/e2e/move.js
const { chromium } = require('playwright');
const path = require('path');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const FIXTURE = process.env.SIPDECK_FREEPBX || '/tmp/backup.tar.gz';
const SHOTS = process.env.SIPDECK_SHOTS || ''; let fails = 0;
const check = (ok, m) => { console.log((ok ? 'PASS ' : 'FAIL ') + m); if (!ok) fails++; };

(async () => {
  const host = new globalThis.URL(URL).hostname;
  const b = await chromium.launch(process.env.HTTPS_PROXY ? { proxy: { server: process.env.HTTPS_PROXY, bypass: host } } : {});
  const ctx = await b.newContext({ viewport: { width: 1280, height: 900 }, ignoreHTTPSErrors: true });
  const p = await ctx.newPage(); const errs = [];
  p.on('pageerror', (e) => errs.push(e.message));
  p.on('dialog', (d) => { errs.push('unexpected dialog: ' + d.message()); d.dismiss(); });
  p.on('console', (m) => { if (m.type() === 'error' && !/service ?worker|SSL|502|503|Bad Gateway|status of 4\d\d|not connected to Asterisk|Failed to load resource/i.test(m.text())) errs.push(m.text()); });
  const shot = async (n) => { if (SHOTS) await p.screenshot({ path: path.join(SHOTS, `move-${n}.png`), fullPage: true }); };
  const api = (m, pth, body) => p.evaluate(async ([m, pth, body]) => {
    const s = await (await fetch('/api/session')).json();
    const r = await fetch('/api' + pth, { method: m, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf }, body: body ? JSON.stringify(body) : undefined });
    return { status: r.status, body: r.status === 204 ? null : await r.json().catch(() => null) };
  }, [m, pth, body]);

  await p.goto(URL + '/');
  await p.getByLabel('Username').fill('garrett');
  await p.getByLabel('Password').fill('correct horse battery');
  await p.getByRole('button', { name: 'Create account' }).click();
  await p.getByRole('heading', { name: 'Let’s get your phones ringing' }).waitFor();

  // The welcome screen offers both ways in.
  check((await p.locator('#wiz-start').innerText()).startsWith('Start fresh'), 'welcome offers Start fresh');
  check((await p.locator('#wiz-move').innerText()).startsWith('Move from FreePBX'), 'welcome offers Move from FreePBX');
  check(await p.locator('#wiz-leave').count() === 1, 'welcome still offers looking around first');
  // Someone already has extension 201, so the backup's 201 clashes.
  await api('POST', '/extensions', { number: '201', name: 'Someone Else', codecs: ['ulaw'], max_contacts: 1, voicemail: false, outbound: true, pickup_group: 1 });
  await p.locator('#wiz-move').click();
  await p.locator('#move-file').waitFor({ state: 'attached' });
  check(p.url().endsWith('#/move'), 'address is #/move');
  check(await p.getByText('Admin → Backup & Restore → Add Backup, tick all modules').count() === 1, 'step 1 says how to make a backup');
  await shot('1-backup');

  // Something that isn't a backup is refused in words.
  await p.locator('#move-file').setInputFiles({ name: 'notes.tar.gz', mimeType: 'application/gzip', buffer: Buffer.from('this is not a backup at all') });
  await p.locator('#move-error').waitFor();
  check(/FreePBX backup/.test(await p.locator('#move-error').innerText()), 'a junk file shows a sentence: ' + (await p.locator('#move-error').innerText()));

  // The real thing.
  await p.locator('#move-file').setInputFiles(FIXTURE);
  await p.getByRole('heading', { name: 'Check what comes over' }).waitFor();
  await shot('2-check');
  const sec = async (id) => (await p.locator('#' + id).count()) ? p.locator('#' + id).innerText() : '';
  check(/hasn’t been checked against a real FreePBX 16\.0\.40\.7 backup/.test(await sec('move-untested')), 'untested version warning names the version');
  const people = await sec('move-g-people');
  check(/People and rooms \(\d+\)/i.test(people) || /\(\d+\)/.test(people), 'people list has a count: ' + people.split('\n')[0]);
  check(/Garage Phone/.test(people) && /Master Bedroom/.test(people), 'people list shows the backup’s people');
  check(/Someone Else|already used|clash|Skip/i.test(await p.locator('li[data-id="user:201"]').innerText()), 'the clashing 201 is flagged');
  check(await p.locator('#ck-user_3a202').isChecked(), 'new people are ticked');
  const cant = p.locator('#move-cant');
  await cant.locator('summary').click();
  const cantText = await cant.innerText();
  check(/See what and why/.test(cantText) && /Emergency/.test(cantText), 'Can’t come over lists the 911 route');
  check(/911/.test(cantText), 'and says why (SipDeck makes its own 911 rule)');
  check(/IVR/.test(cantText) && /Add it under Where calls go/.test(cantText), 'Can’t come over lists the call menus with where to add them');
  const needs = await sec('move-needs');
  check(/by caller/.test(needs), 'a route limited to some callers is under Needs you');
  check(/password/i.test(needs), 'a phone line without a password asks for it');
  check(!(await p.content()).includes('FixtureTrunkSecret123'), 'the line’s password is not on the page');

  // Clash: use another number. The suggestion is already filled in.
  await p.locator('#renum-user_3a201').click();
  const use = await p.locator('#use-user_3a201').inputValue();
  check(/^\d{2,6}$/.test(use) && use !== '201', 'a free number is suggested: ' + use);
  await p.waitForTimeout(500);
  check(await p.locator('li[data-id="user:201"] input[type=checkbox]').isChecked(), 'the renumbered person is ticked');
  await shot('2-check-clash');

  await p.locator('#move-apply').click();
  await p.getByRole('heading', { name: 'Connect your phone line' }).waitFor();
  const exts = (await api('GET', '/extensions')).body;
  const office = exts.find((e) => e.name === 'Office');
  const mine = exts.find((e) => e.name === 'Someone Else');
  check(office && office.number === use, 'Office came over as ' + use + ' (' + office?.number + ')');
  check(mine && mine.number === '201', 'the person who already had 201 is untouched');

  // The imported line is there and switched off.
  const trunks = (await api('GET', '/trunks')).body;
  check(trunks.length === 1 && trunks[0].enabled === false, 'the imported phone line is switched off');
  await p.goto(URL + '/#/people'); await p.reload();
  await p.getByText('Master Bedroom').first().waitFor();
  check(await p.getByText('Office').count() > 0, 'People lists the renumbered person');
  await p.goto(URL + '/#/trunks'); await p.reload();
  await p.getByText(trunks[0].name).first().waitFor();
  check(true, 'Connections lists ' + trunks[0].name);

  // Overview says what is next.
  await p.goto(URL + '/#/dashboard'); await p.reload();
  await p.locator('#move-card').waitFor();
  check(/next: Connect your phone line/.test(await p.locator('#move-card').innerText()), 'Overview card says: next, Connect your phone line');
  await shot('3-overview');

  // Steps: the line stays off in step 3 (no Turn on there); phones; then the number step turns it on.
  await p.locator('#move-continue').click();
  await p.getByRole('heading', { name: 'Connect your phone line' }).waitFor();
  check(await p.locator('#turn-on-' + trunks[0].id).count() === 0, 'step 3 has no Turn on button');
  check(/switched off/.test(await p.locator('#move-line-off').innerText()), 'step 3 says the imported line is switched off');
  await p.locator('#move-next-phones').click();
  await p.getByRole('heading', { name: 'Move your phones' }).waitFor();
  check(await p.getByText('Move one phone first and check it.').count() === 1, 'phones step says to move one first');
  await p.locator('#move-phones-done').click();
  await p.getByRole('heading', { name: 'Move your number' }).waitFor();
  check(await p.getByText('Point your number at SipDeck in your phone company’s portal.').count() === 1, 'number step explains the portal');
  check(await p.getByText('This makes your phone company send calls to SipDeck.').count() === 1, 'turning on warns what it does');
  await p.locator('#turn-on-' + trunks[0].id).click();
  await p.waitForFunction(async () => (await (await fetch('/api/move')).json()).steps.find((s) => s.key === 'line').status === 'done');
  check((await api('GET', '/trunks')).body[0].enabled === true, 'Turn on (step 5) switches the line on');
  await shot('5-number');

  // Re-importing the same backup offers only what's new.
  await p.locator('[data-step="backup"]').click();
  await p.locator('#move-file').setInputFiles(FIXTURE);
  await p.getByRole('heading', { name: 'Check what comes over' }).waitFor();
  check(await p.locator('#move-already').count() === 1, 'a second upload lists what is Already here');
  await p.locator('#move-drop-backup').click();
  await p.locator('#move-file').waitFor({ state: 'attached' });
  check((await api('GET', '/move/freepbx/plan')).body.held === false, 'Drop this backup forgets it');

  // Stopping hides the card and keeps what was added.
  await p.locator('#move-stop').click();
  await p.getByRole('button', { name: 'Stop moving' }).last().click();
  await p.waitForURL(/#\/dashboard/);
  await p.reload();
  await p.getByRole('heading').first().waitFor();
  check(await p.locator('#move-card').count() === 0, 'Stop moving removes the Overview card');
  check((await api('GET', '/extensions')).body.some((e) => e.name === 'Office'), 'what was brought over stays');

  // Settings: Backups has the entry.
  await p.goto(URL + '/#/backups'); await p.reload();
  check(await p.locator('#import-freepbx').count() === 1, 'Backups & history has Import from FreePBX');

  // Phone width.
  await p.setViewportSize({ width: 390, height: 800 });
  await p.goto(URL + '/#/move'); await p.reload();
  await p.locator('.wiz-steps').waitFor();
  const over = await p.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  check(over <= 1, 'no sideways scroll on a phone (' + over + 'px)');

  check(!errs.length, 'no page errors ' + JSON.stringify(errs));
  await b.close();
  console.log('FAILS:', fails); process.exit(fails ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
