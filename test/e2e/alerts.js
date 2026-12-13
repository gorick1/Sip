// Browser test for the Alerts section of a person's page.
// Run it against a FRESH test install (Asterisk not needed):
//   SIPDECK_URL=https://127.0.0.1:8443 node test/e2e/alerts.js
// The test install has no real mail, texting or Home Assistant, so the test
// button must answer each channel with a plain reason, never reach out.
const { chromium } = require('playwright');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const SHOTS = process.env.SIPDECK_SHOTS || ''; let fails = 0;
const check = (ok, m) => { console.log((ok ? 'PASS ' : 'FAIL ') + m); if (!ok) fails++; };

(async () => {
  const host = new globalThis.URL(URL).hostname;
  const b = await chromium.launch({ ...(process.env.HTTPS_PROXY ? { proxy: { server: process.env.HTTPS_PROXY, bypass: host } } : {}) });
  const ctx = await b.newContext({ viewport: { width: 1280, height: 1000 }, ignoreHTTPSErrors: true });
  const p = await ctx.newPage(); const errs = [];
  p.on('pageerror', (e) => errs.push(e.message));
  p.on('dialog', (d) => { errs.push('unexpected dialog: ' + d.message()); d.dismiss(); });
  p.on('console', (m) => { if (m.type() === 'error' && !/service ?worker|SSL|502|503|Bad Gateway|status of 422/i.test(m.text())) errs.push(m.text()); });
  await p.goto(URL + '/');
  await p.getByLabel('Username').fill('garrett');
  await p.getByLabel('Password').fill('correct horse battery');
  await p.getByRole('button', { name: 'Create account' }).click();
  await p.waitForSelector('.content');
  const api = (m, path, body) => p.evaluate(async ([m, path, body]) => {
    const s = await (await fetch('/api/session')).json();
    const r = await fetch('/api' + path, { method: m, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf }, body: body ? JSON.stringify(body) : undefined });
    return r.status === 204 ? null : r.json();
  }, [m, path, body]);

  const kitchen = await api('POST', '/extensions', { number: '101', name: 'Kitchen', codecs: ['ulaw'], max_contacts: 1, voicemail: true, outbound: true,
    email: 'kitchen@example.test', cell: '(555) 555-0123', texts_agreed: true });
  const office = await api('POST', '/extensions', { number: '102', name: 'Office', codecs: ['ulaw'], max_contacts: 1, voicemail: false });

  // ---- a person with nothing set up: channels greyed, with the reason ----
  await p.goto(URL + '/#/person/' + office.id); await p.locator('#p-alerts').waitFor();
  const dis = (id) => p.locator(id).isDisabled();
  check(await dis('#p-alert-missed_call-text') && await dis('#p-alert-missed_call-email') && await dis('#p-alert-missed_call-ha'), 'text, e-mail and Home Assistant are greyed with nothing set up');
  check(!(await dis('#p-alert-missed_call-webhook')), 'the webhook needs nothing from the person');
  const why = await p.locator('#p-alerts-why').innerText();
  check(why.includes('Needs a cell number and agreement') && why.includes('Needs an e-mail address') && why.includes('Needs a Home Assistant notification name'), 'each greyed channel says why');
  check((await p.locator('#p-alerts-grid').innerText()).includes('A line or phone goes offline') && (await p.locator('#p-alerts-grid').innerText()).includes('AI couldn’t answer'), 'every alert has its row');
  check((await p.locator('#p-alerts-911').innerText()) === '911 alerts always come through, even in quiet hours.', 'the 911 row says it always comes through');
  // Typing a notification name unlocks Home Assistant.
  await p.locator('#p-alerts-ha').fill('notify.mobile_app_test');
  check(!(await dis('#p-alert-missed_call-ha')), 'a notification name unlocks Home Assistant');
  await p.locator('#p-alerts-ha').fill('');

  // ---- the ticks save and come back ----
  await p.goto(URL + '/#/person/' + kitchen.id); await p.locator('#p-alerts').waitFor();
  check(!(await dis('#p-alert-missed_call-text')) && !(await dis('#p-alert-missed_call-email')), 'a person with a cell, agreement and e-mail can pick text and e-mail');
  await p.locator('#p-alerts-ha').fill('notify.mobile_app_test');
  await p.locator('#p-alert-missed_call-email').check();
  await p.locator('#p-alert-emergency-text').check();
  await p.locator('#p-alert-emergency-ha').check();
  await p.locator('#p-alert-doorbell-webhook').check();
  await p.locator('#p-quiet-on').check();
  await p.locator('#p-quiet-from').fill('21:30');
  await p.locator('#p-quiet-to').fill('06:15');
  await p.locator('#p-alerts-save').click();
  await p.getByText('Saved').first().waitFor();
  const saved = (await api('GET', '/extensions')).find((x) => x.id === kitchen.id).alerts;
  check(saved.ha_notify === 'notify.mobile_app_test' && saved.quiet_on && saved.quiet_from === '21:30' && saved.quiet_to === '06:15', 'quiet hours and the notification name save');
  const rule = (k) => (saved.rules || []).find((r) => r.kind === k)?.via.join(',');
  check(rule('missed_call') === 'email' && rule('emergency') === 'text,ha' && rule('doorbell') === 'webhook' && !rule('voicemail'), 'only the ticked rows are saved');
  await p.reload(); await p.locator('#p-alerts').waitFor();
  check(await p.locator('#p-alert-missed_call-email').isChecked() && await p.locator('#p-alert-emergency-text').isChecked() && await p.locator('#p-alert-emergency-ha').isChecked() && await p.locator('#p-alert-doorbell-webhook').isChecked(), 'the ticks come back after a reload');
  check(!(await p.locator('#p-alert-voicemail-email').isChecked()), 'unticked rows stay off');
  check(await p.locator('#p-quiet-on').isChecked() && (await p.locator('#p-quiet-from').inputValue()) === '21:30' && (await p.locator('#p-quiet-to').inputValue()) === '06:15', 'quiet hours come back');
  // Editing the person elsewhere keeps their alerts.
  const x = (await api('GET', '/extensions')).find((e) => e.id === kitchen.id); const { id: _id, ...rest } = x;
  await api('PUT', '/extensions/' + kitchen.id, { ...rest, alerts: {}, name: 'Kitchen' });
  check((await api('GET', '/extensions')).find((e) => e.id === kitchen.id).alerts.ha_notify === 'notify.mobile_app_test', 'editing the person keeps their alerts');

  // ---- the test button answers every channel ----
  await p.locator('#p-alerts-test').click();
  await p.locator('#p-alerts-results li').first().waitFor();
  const lines = await p.locator('#p-alerts-results li').allInnerTexts();
  check(lines.length === 3 && lines.some((l) => l.startsWith('Text: ')) && lines.some((l) => l.startsWith('E-mail: ')) && lines.some((l) => l.startsWith('Home Assistant notification: ')), 'the test shows a result for each channel set up: ' + lines.join(' | '));
  check(lines.every((l) => !/: sent$/.test(l)), 'with no real channels, each result is a plain reason');
  if (SHOTS) await p.screenshot({ path: `${SHOTS}/alerts.png`, fullPage: true });

  // ---- the page still fits a phone ----
  const m = await b.newContext({ ...require('playwright').devices['iPhone 14'], ignoreHTTPSErrors: true, storageState: await ctx.storageState() });
  const mp = await m.newPage(); mp.on('pageerror', (e) => errs.push('mobile: ' + e.message));
  await mp.goto(URL + '/#/person/' + kitchen.id); await mp.locator('#p-alerts').waitFor(); await mp.waitForTimeout(300);
  check(await mp.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), 'alerts fit an iPhone screen');

  check(errs.length === 0, 'no page errors' + (errs.length ? ': ' + errs.join(' | ') : ''));
  await b.close();
  console.log(fails ? `${fails} FAILED` : 'ALL PASSED');
  process.exit(fails ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
