// Browser test for connecting a phone line: the wizard's "Who is your phone
// company?" step, Sign in with Telnyx, Connections → Phone lines, moving a
// number and moving it back. Run it against a FRESH test install (Asterisk not
// needed) started with SIPDECK_TELNYX_URL=http://127.0.0.1:19097. This suite
// starts a fake Telnyx there, plays Telnyx's sign-in page itself, and never
// contacts anything real. SIPDECK_SHOTS=/some/dir saves screenshots.
const { chromium } = require('playwright');
const crypto = require('crypto');
const http = require('http');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const FAKE_PORT = Number(process.env.SIPDECK_FAKE_TELNYX_PORT || 19097);
const SHOTS = process.env.SIPDECK_SHOTS || ''; let fails = 0;
const check = (ok, m) => { console.log((ok ? 'PASS ' : 'FAIL ') + m); if (!ok) fails++; };

// ---- a fake Telnyx: one account, records every request ----
const reqs = [];
const clients = {}, codes = {}, access = new Set();
let seq = 0, failPatch = 0;
const conns = { 'old-1': { id: 'old-1', name: 'Old system', profile: 'prof-1', credential: true } };
const numbers = [
  { id: 'n-used', e164: '+15555550101', conn: 'old-1', e911: true },
  { id: 'n-free', e164: '+15555550102', conn: '', e911: false },
  { id: 'n-free2', e164: '+15555550103', conn: '', e911: true },
];
const send = (res, code, v) => { res.statusCode = code; res.setHeader('Content-Type', 'application/json'); res.end(JSON.stringify(v)); };
const fake = http.createServer((req, res) => {
  let body = '';
  req.on('data', (d) => { body += d; });
  req.on('end', () => {
    const u = new globalThis.URL(req.url, 'http://x'); const path = u.pathname;
    reqs.push({ method: req.method, path });
    if (path === '/v2/oauth/register' && req.method === 'POST') {
      const j = JSON.parse(body); const id = 'client-' + (++seq); clients[id] = j.redirect_uris[0];
      return send(res, 201, { client_id: id });
    }
    if (path === '/v2/oauth/authorize') {
      const q = u.searchParams; const red = clients[q.get('client_id')];
      if (!red) return send(res, 404, { error: 'client not found' });
      const code = 'code-' + (++seq); codes[code] = { challenge: q.get('code_challenge'), red };
      const to = new globalThis.URL(red); to.searchParams.set('code', code); to.searchParams.set('state', q.get('state'));
      res.statusCode = 302; res.setHeader('Location', to.toString()); return res.end();
    }
    if (path === '/v2/oauth/token' && req.method === 'POST') {
      const f = new URLSearchParams(body); const c = codes[f.get('code')];
      const ok = c && crypto.createHash('sha256').update(f.get('code_verifier') || '').digest('base64url') === c.challenge && c.red === f.get('redirect_uri');
      if (f.get('grant_type') === 'authorization_code' && !ok) return send(res, 400, { error: 'invalid_grant' });
      delete codes[f.get('code')];
      const tok = 'access-' + (++seq); access.add(tok);
      return send(res, 200, { access_token: tok, refresh_token: 'refresh-' + (++seq), token_type: 'Bearer', expires_in: 3600 });
    }
    if (path === '/v2/oauth/revoke') { access.delete(new URLSearchParams(body).get('token')); return send(res, 200, {}); }
    if (!access.has((req.headers.authorization || '').replace('Bearer ', ''))) return send(res, 401, { errors: [{ title: 'Unauthorized' }] });
    if (path === '/v2/phone_numbers' && req.method === 'GET') {
      return send(res, 200, { data: numbers.map((n) => ({ id: n.id, phone_number: n.e164, connection_id: n.conn || null, connection_name: conns[n.conn]?.name || '', emergency_enabled: n.e911, emergency_address_id: n.e911 ? 'addr' : null })), meta: { total_pages: 1 } });
    }
    let m;
    if ((m = path.match(/^\/v2\/phone_numbers\/([^/]+)$/)) && req.method === 'PATCH') {
      if (failPatch > 0) { failPatch--; return send(res, 500, { errors: [{ title: 'boom' }] }); }
      const n = numbers.find((x) => x.id === m[1]); if (!n) return send(res, 404, {});
      n.conn = JSON.parse(body).connection_id; return send(res, 200, { data: { id: n.id } });
    }
    if (path === '/v2/outbound_voice_profiles') return send(res, 200, { data: [{ id: 'prof-1', name: 'Main' }], meta: { total_pages: 1 } });
    if ((m = path.match(/^\/v2\/(credential_)?connections\/([^/]+)$/)) && req.method === 'GET') {
      const c = conns[m[2]]; if (!c || (m[1] && !c.credential)) return send(res, 404, {});
      return send(res, 200, { data: { id: c.id, connection_name: c.name, outbound: { outbound_voice_profile_id: c.profile } } });
    }
    if (path === '/v2/credential_connections' && req.method === 'GET') {
      const want = (u.searchParams.get('filter[connection_name][contains]') || '').toLowerCase();
      return send(res, 200, { data: Object.values(conns).filter((c) => c.name.toLowerCase().includes(want)).map((c) => ({ id: c.id, connection_name: c.name })), meta: { total_pages: 1 } });
    }
    if (path === '/v2/credential_connections' && req.method === 'POST') {
      const j = JSON.parse(body); const id = 'conn-' + (++seq);
      conns[id] = { id, name: j.connection_name, profile: j.outbound?.outbound_voice_profile_id, credential: true };
      return send(res, 201, { data: { id } });
    }
    send(res, 404, {});
  });
});
const writes = () => reqs.filter((r) => r.method !== 'GET');
const made = () => reqs.filter((r) => r.method === 'POST' && r.path === '/v2/credential_connections').length;

let page;
(async () => {
  await new Promise((r) => fake.listen(FAKE_PORT, '127.0.0.1', r));
  const host = new globalThis.URL(URL).hostname;
  const b = await chromium.launch({ ...(process.env.HTTPS_PROXY ? { proxy: { server: process.env.HTTPS_PROXY, bypass: host + ',127.0.0.1' } } : {}) });
  const ctx = await b.newContext({ viewport: { width: 1280, height: 900 }, ignoreHTTPSErrors: true });
  const p = await ctx.newPage(); page = p; const errs = [];
  p.on('pageerror', (e) => errs.push(e.message));
  p.on('dialog', (d) => { errs.push('unexpected dialog: ' + d.message()); d.dismiss(); });
  p.on('console', (m) => { if (m.type() === 'error' && !/service ?worker|SSL|502|503|Bad Gateway|status of 4\d\d|status of 5\d\d|not connected to Asterisk/i.test(m.text())) errs.push(m.text()); });
  const api = (m, path, body) => p.evaluate(async ([m, path, body]) => {
    const s = await (await fetch('/api/session')).json();
    const r = await fetch('/api' + path, { method: m, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf }, body: body ? JSON.stringify(body) : undefined });
    return { status: r.status, body: r.status === 204 ? null : await r.json().catch(() => null) };
  }, [m, path, body]);
  const shot = async (n) => { if (SHOTS) await p.screenshot({ path: `${SHOTS}/lines-${n}.png` }); };
  const dlg = p.getByRole('dialog');
  const wizardLine = async () => { // open guided setup at the phone number step
    await p.evaluate(() => localStorage.setItem('wizardStep', '2'));
    await p.goto(URL + '/#/welcome'); await p.reload();
    await p.getByRole('heading', { name: 'Connect your phone number' }).waitFor();
  };

  await p.goto(URL + '/');
  await p.getByLabel('Username').fill('admin');
  await p.getByLabel('Password').fill('correct horse battery');
  await p.getByRole('button', { name: 'Create account' }).click();
  await p.getByRole('heading', { name: 'Let’s get your phones ringing' }).waitFor();
  check((await api('POST', '/wizard/people', { people: [{ name: 'Alex' }, { name: 'Kitchen' }] })).status === 200, 'two people added');

  // ---- I don't have one yet ----
  await wizardLine();
  await p.locator('#wiz-co-none').check();
  await p.locator('#wiz-no-line').waitFor();
  check((await p.locator('#wiz-no-line').textContent()).includes('911 won’t work until a phone line is connected'), 'no line: says 911 won’t work');
  check(!(await p.locator('.wiz-card').innerText()).includes('911 work from every phone') && await p.locator('#wiz-ring').count() === 0 && await p.locator('#wiz-callout').innerText() === '', 'no line: nothing claims 911 works');
  await shot('none');

  // ---- Another company ----
  await p.locator('#wiz-co-other').check();
  check((await p.locator('#wiz-callout').innerText()).includes('with your phone company') && !(await p.locator('#wiz-callout').innerText()).includes('Telnyx'), 'another company: 911 advice names the phone company, not Telnyx');
  await p.getByLabel('Server address').fill('sip.example.invalid');
  await p.getByLabel('Your phone number').fill('+15555550188');
  await p.getByLabel('User name', { exact: true }).fill('acct1');
  await p.getByLabel('Password', { exact: true }).fill('another-secret-1');
  await shot('other');
  await p.locator('#wiz-connect').click();
  await p.getByRole('heading', { name: 'Ready to turn it on' }).waitFor();
  let tr = (await api('GET', '/trunks')).body;
  check(tr.length === 1 && tr[0].kind === 'generic' && tr[0].host === 'sip.example.invalid' && tr[0].port === 5060 && tr[0].register, 'another company: a generic line to its address');
  check(reqs.length === 0, 'another company: nothing sent to Telnyx');
  // Back to the start of the line step for the Telnyx path.
  for (const r of (await api('GET', '/inbound')).body) await api('DELETE', '/inbound/' + r.id);
  for (const r of (await api('GET', '/ringgroups')).body) await api('DELETE', '/ringgroups/' + r.id);
  for (const r of (await api('GET', '/outbound')).body) await api('DELETE', '/outbound/' + r.id);
  for (const t of tr) check((await api('DELETE', '/trunks/' + t.id)).status < 300, 'the first line is removed again');

  // ---- Sign in with Telnyx, in guided setup ----
  await wizardLine();
  await p.locator('#wiz-co-telnyx').check();
  await p.locator('#tx-signin').waitFor();
  check(await p.locator('summary', { hasText: 'Use an API key instead' }).isVisible() && await p.locator('summary', { hasText: 'Type the settings in myself' }).isVisible(), 'sign-in, API key and typed settings are all offered');
  await shot('signin');
  await p.locator('#tx-signin').click();
  await p.locator('#tx-numbers').waitFor({ timeout: 15000 });
  check(p.url().endsWith('#/welcome'), 'back in guided setup, the sign-in answer removed from the address');
  check(await p.locator('.tx-num').count() === 3, 'three numbers listed');
  check((await p.locator('.tx-num', { hasText: '555 0101' }).textContent()).includes('now used by “Old system”'), 'a used number says what uses it');
  check((await p.locator('.tx-num', { hasText: '555 0102' }).textContent()).includes('911 address: missing'), 'a number without a 911 address says so');
  check((await p.locator('.tx-num', { hasText: '555 0103' }).textContent()).includes('911 address: set'), 'a number with a 911 address says so');
  check(await p.locator('.tx-num a', { hasText: 'Add it in Telnyx' }).first().getAttribute('href') === 'https://portal.telnyx.com/#/app/numbers/my-numbers', 'the missing 911 address links to Telnyx');
  const writes0 = writes().length;
  await p.locator('.tx-num', { hasText: '555 0102' }).locator('input').check();
  await p.locator('#tx-plan li').first().waitFor();
  const plan = await p.locator('#tx-plan').textContent();
  check(plan.includes('Create a connection “SipDeck” in Telnyx') && plan.includes('Connect +1 555 555 0102'), 'the plan says what will be made: ' + plan.slice(0, 120));
  check(writes().length === writes0, 'looking at the plan changed nothing at Telnyx');
  await shot('plan');
  await p.locator('#tx-go').click();
  await p.getByText('Your line is set up.').waitFor({ timeout: 15000 });
  check(made() === 1 && numbers.find((n) => n.id === 'n-free').conn === Object.keys(conns).find((k) => conns[k].name === 'SipDeck'), 'a SipDeck connection was made and the unused number connected to it');
  await p.locator('#wiz-line-next').click();
  await p.getByRole('heading', { name: 'Ready to turn it on' }).waitFor();
  tr = (await api('GET', '/trunks')).body;
  check(tr.length === 1 && tr[0].name === 'Telnyx 555 555 0102' && tr[0].kind === 'telnyx' && tr[0].telnyx_number === '+15555550102' && tr[0].caller_id_num === '15555550102', 'the line is in SipDeck: ' + (tr[0] || {}).name);
  check(/^sipdeck[a-z0-9]{10}$/.test(tr[0].username) && tr[0].secret !== tr[0].username, 'with its own user name, and the password hidden');
  const inb = (await api('GET', '/inbound')).body, out = (await api('GET', '/outbound')).body;
  check(inb.length === 1 && out.length === 2, 'incoming and outgoing rules were added');
  const st = (await api('GET', '/telnyx/status')).body;
  check(st.signed_in === true && st.by === 'signin', 'the sign-in is held by the server');

  // ---- Connections: a retry after a failure ----
  await p.goto(URL + '/#/connections');
  await p.getByRole('row', { name: /Telnyx 555 555 0102/ }).waitFor();
  check(await p.getByRole('row', { name: /Telnyx 555 555 0102/ }).count() === 1, 'Connections lists the Telnyx line');
  await p.locator('#add-telnyx-line').click();
  await dlg.locator('#tx-numbers').waitFor();
  failPatch = 1;
  await dlg.locator('.tx-num', { hasText: '555 0103' }).locator('input').check();
  await dlg.locator('#tx-go').waitFor();
  const before = made();
  await dlg.locator('#tx-go').click();
  await dlg.locator('.note.bad').waitFor({ timeout: 15000 });
  check(made() === before + 1 && (await dlg.locator('#tx-out').textContent()).includes('Created connection'), 'the failure lists what was made');
  await dlg.locator('#tx-go').click();
  await dlg.getByText('Your line is set up.').waitFor({ timeout: 15000 });
  check(made() === before + 1, 'trying again made no second connection');
  check(numbers.find((n) => n.id === 'n-free2').conn === (await api('GET', '/trunks')).body.find((t) => t.telnyx_number_id === 'n-free2').telnyx_connection_id, 'and the number is now connected');
  await dlg.getByRole('button', { name: 'Done' }).click();

  // ---- a used number: made, left alone, moved, moved back ----
  await p.locator('#add-telnyx-line').click();
  await dlg.locator('#tx-numbers').waitFor();
  await dlg.locator('.tx-num', { hasText: '555 0101' }).locator('input').check();
  await dlg.locator('#tx-plan li').first().waitFor();
  check((await dlg.locator('#tx-plan').textContent()).includes('Leave +1 555 555 0101 with “Old system” for now'), 'the plan says a used number stays with its old connection');
  await dlg.locator('#tx-go').click();
  await dlg.getByText('Your line is set up.').waitFor({ timeout: 15000 });
  check(numbers.find((n) => n.id === 'n-used').conn === 'old-1', 'the used number stayed with “Old system”');
  check((await dlg.locator('.note').last().textContent()).includes('Move my number to SipDeck'), 'it says how to move it later');
  await dlg.getByRole('button', { name: 'Done' }).click();
  const usedRow = p.getByRole('row', { name: /Telnyx 555 555 0101/ });
  await usedRow.getByRole('button', { name: 'Move my number to SipDeck' }).waitFor();
  await shot('lines');
  await usedRow.getByRole('button', { name: 'Move my number to SipDeck' }).click();
  await dlg.getByText('from “Old system” to SipDeck’s connection').waitFor();
  check(numbers.find((n) => n.id === 'n-used').conn === 'old-1', 'the move shows its plan first, changing nothing');
  await dlg.getByRole('button', { name: 'Move it', exact: true }).click();
  await usedRow.getByRole('button', { name: 'Move it back' }).waitFor({ timeout: 10000 });
  const ours = (await api('GET', '/trunks')).body.find((t) => t.telnyx_number_id === 'n-used').telnyx_connection_id;
  check(numbers.find((n) => n.id === 'n-used').conn === ours, 'the number moved to SipDeck’s connection');
  await usedRow.getByRole('button', { name: 'Move it back' }).click();
  await dlg.getByRole('button', { name: 'Move it back', exact: true }).click();
  await usedRow.getByRole('button', { name: 'Move my number to SipDeck' }).waitFor({ timeout: 10000 });
  check(numbers.find((n) => n.id === 'n-used').conn === 'old-1', 'Move it back restored the original connection');

  // ---- nothing else was written at Telnyx; the key and tokens aren't kept ----
  const odd = writes().filter((r) => !(r.method === 'POST' && r.path === '/v2/credential_connections') && !(r.method === 'PATCH' && /^\/v2\/phone_numbers\/n-/.test(r.path)) && !r.path.startsWith('/v2/oauth/'));
  check(odd.length === 0, 'only connections and numbers were written at Telnyx' + (odd.length ? ': ' + JSON.stringify(odd) : ''));
  check(Object.keys(conns).length === 1 + made() && conns['old-1'].name === 'Old system', 'the old connection is untouched');
  await api('POST', '/telnyx/signout');
  check((await api('GET', '/telnyx/status')).body.signed_in === false, 'Sign out of Telnyx forgets the sign-in');
  await p.reload();
  await usedRow.getByRole('button', { name: 'Move my number to SipDeck' }).waitFor();
  await usedRow.getByRole('button', { name: 'Move my number to SipDeck' }).click();
  await p.waitForURL(/127\.0\.0\.1:19443.*#\/trunks/, { timeout: 15000 });
  await dlg.getByText('from “Old system” to SipDeck’s connection').waitFor({ timeout: 15000 });
  check(true, 'Move without a sign-in goes to Telnyx, comes back and carries on');
  await dlg.getByRole('button', { name: 'Cancel' }).click();
  check(numbers.find((n) => n.id === 'n-used').conn === 'old-1', 'cancelling left the number where it was');

  check(errs.length === 0, 'no page errors' + (errs.length ? ': ' + errs.join(' | ') : ''));
  await b.close(); fake.close();
  console.log(fails ? `${fails} FAILED` : 'ALL PASSED');
  process.exit(fails ? 1 : 0);
})().catch(async (e) => {
  console.error(e);
  try { console.error('PAGE: ' + (await page.locator('.modal-bg, #content').allInnerTexts()).slice(0, 1500)); if (SHOTS) await page.screenshot({ path: `${SHOTS}/lines-failed.png` }); } catch { /* the page is gone */ }
  process.exit(1);
});
