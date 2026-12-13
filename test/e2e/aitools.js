// Browser test for AI tools: the Tools section of the AI assistant sheet.
// Run it against a FRESH test install (Asterisk not needed) started like the
// texting suite's (SIPDECK_TUNNEL_SAFE=1 and the fake cloudflared; nothing
// real is contacted). The ThunderPhone button is checked in the large test.
// SIPDECK_SHOTS=/some/dir saves screenshots.
const { chromium } = require('playwright');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const SHOTS = process.env.SIPDECK_SHOTS || ''; let fails = 0;
const check = (ok, m) => { console.log((ok ? 'PASS ' : 'FAIL ') + m); if (!ok) fails++; };

if (process.env.SIPDECK_TUNNEL_SAFE !== '1') { console.log('SKIP aitools: set SIPDECK_TUNNEL_SAFE=1 (see the header)'); process.exit(0); }

const NAMES = ['text_person', 'send_alert', 'ring_room', 'recent_calls', 'recent_texts'];

(async () => {
  const host = new globalThis.URL(URL).hostname;
  const b = await chromium.launch({ ...(process.env.HTTPS_PROXY ? { proxy: { server: process.env.HTTPS_PROXY, bypass: host } } : {}) });
  const ctx = await b.newContext({ viewport: { width: 1280, height: 1100 }, ignoreHTTPSErrors: true });
  const p = await ctx.newPage(); const errs = [];
  p.on('pageerror', (e) => errs.push(e.message));
  p.on('dialog', (d) => { errs.push('unexpected dialog: ' + d.message()); d.dismiss(); });
  p.on('console', (m) => { if (m.type() === 'error' && !/service ?worker|SSL|502|503|Bad Gateway|status of 422/i.test(m.text())) errs.push(m.text()); });
  await p.goto(URL + '/');
  await p.getByLabel('Username').fill('garrett');
  await p.getByLabel('Password').fill('correct horse battery');
  await p.getByRole('button', { name: 'Create account' }).click();
  await p.waitForSelector('.content');
  const call = (m, path, body) => p.evaluate(async ([m, path, body]) => {
    const s = await (await fetch('/api/session')).json();
    const r = await fetch('/api' + path, { method: m, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf }, body: body ? JSON.stringify(body) : undefined });
    return { status: r.status, body: r.status === 204 ? null : await r.json() };
  }, [m, path, body]);
  const api = async (m, path, body) => (await call(m, path, body)).body;

  const kitchen = await api('POST', '/extensions', { number: '101', name: 'Kitchen', codecs: ['ulaw'], max_contacts: 1, voicemail: false });
  const made = await call('POST', '/assistants', { provider: 'sip', number: '301', name: 'Helper', sip_uri: 'sip:agent-1@ai.example.invalid',
    reach: [kitchen.id], then: { type: 'extension', target: kitchen.id, number: '' } });
  check(made.status === 201, 'an assistant to give tools to');
  const asst = made.body;
  check(!asst.tools && asst.has_tool_token === false, 'a new assistant has no tools and no token');

  const open = async () => {
    await p.goto(URL + '/#/extensions'); await p.locator('.card', { hasText: 'Helper' }).getByRole('button', { name: 'Edit' }).click();
    await p.locator('#ai-tools').waitFor();
  };

  // ---- the tunnel is off: ticks are disabled and say why ----
  await open();
  const states = await Promise.all(NAMES.map(async (n) => ({ dis: await p.locator('#ai-tool-' + n).isDisabled(), on: await p.locator('#ai-tool-' + n).isChecked() })));
  check(states.every((s) => s.dis && !s.on), 'with the tunnel off, every tool is off and disabled');
  check((await p.locator('#ai-tools-tunnel').innerText()) === 'Tools need Reach from the internet. Set it up under Connections.', 'the tunnel-off line says what to do');
  const labels = await p.locator('#ai-tools-ticks label').allInnerTexts();
  check(labels.join('|') === 'Text a person|Send an alert|Ring a room and speak|Read recent calls|Read recent texts', 'the five ticks are labelled: ' + labels.join('|'));
  check((await p.locator('#ai-tools').innerText()).includes('At most 20 texts and 20 alerts an hour. Every use shows in the activity log.'), 'the limits line is shown');
  check((await p.locator('#ai-tools-read-note').innerText()).startsWith('Only answered for calls from house phones or saved cell numbers.'), 'a public assistant shows the caller ID note');
  check(await p.locator('#ai-tools-diy').count() === 1 && await p.locator('#ai-tools-add').count() === 0, 'without a ThunderPhone key it offers Set them up yourself');
  await p.keyboard.press('Escape');

  // ---- turn the tunnel on (nothing real is contacted in the safe setup) ----
  const TOKEN = 'eyJhIjoiMDEyMzQ1Njc4OWFiY2RlZiIsInQiOiJ0ZXN0LXRva2VuLW5vdC1yZWFsIiwicyI6InNlY3JldCJ9';
  check((await call('PUT', '/tunnel', { enabled: true, token: TOKEN, hostname: 'sipdeck.example.invalid' })).status === 200, 'the tunnel is on (safe test setup)');
  await open();
  check(await p.locator('#ai-tool-text_person').isEnabled() && await p.locator('#ai-tools-tunnel').count() === 0, 'with the tunnel on, the ticks work');
  check(!(await p.locator('#ai-tool-text_person').isChecked()) && !(await p.locator('#ai-tool-ring_room').isChecked()), 'they start off');

  // ---- the ticks save ----
  await p.locator('#ai-tool-text_person').check();
  await p.locator('#ai-tool-recent_calls').check();
  await p.getByRole('button', { name: 'Save', exact: true }).click();
  await p.locator('.modal-bg').waitFor({ state: 'detached' });
  const list = await api('GET', '/assistants');
  const a = list.find((x) => x.id === asst.id);
  check(JSON.stringify(a.tools) === JSON.stringify(['text_person', 'recent_calls']), 'the ticks are saved: ' + JSON.stringify(a.tools));
  check(!('tool_token_hash' in a) && !('integrations' in a) && a.has_tool_token === false, 'the browser never gets a hash');

  // ---- Make a token: once, then "Made <date>" ----
  await open();
  check(await p.locator('#ai-tool-text_person').isChecked() && await p.locator('#ai-tool-recent_calls').isChecked() && !(await p.locator('#ai-tool-send_alert').isChecked()), 'the ticks come back');
  await p.locator('#ai-tool-token-btn').click();
  await p.locator('#ai-tool-token').waitFor();
  const token = await p.locator('#ai-tool-token').innerText();
  check(/^sdt_[A-Za-z0-9_-]{43}$/.test(token), 'a token is shown: ' + token.slice(0, 8) + '…');
  check((await p.locator('#ai-tool-token-box').innerText()).includes('Paste this into each tool’s X-SipDeck-Token header in ThunderPhone. It won’t be shown again.'), 'it says to paste it and that it won’t be shown again');
  await p.keyboard.press('Escape');
  await open();
  check(await p.locator('#ai-tool-token').count() === 0 && (await p.locator('#ai-tool-token-made').innerText()).startsWith('Made '), 'the second visit shows Made <date>, not the token');
  const hashes = JSON.stringify(await api('GET', '/assistants'));
  check(!hashes.includes(token) && (await api('GET', '/assistants')).find((x) => x.id === asst.id).has_tool_token === true, 'the token itself is not kept');

  // ---- the do-it-yourself panel lists ticked tools only ----
  const urls = await p.locator('.ai-tool-url').allInnerTexts();
  check(urls.length === 2 && urls.includes('https://sipdeck.example.invalid/tools/text_person') && urls.includes('https://sipdeck.example.invalid/tools/recent_calls'), 'Set them up yourself lists URLs for ticked tools only: ' + urls.join(', '));
  check((await p.locator('#ai-tools-diy pre').first().innerText()).includes('"name": "text_person"'), 'each shows its schema');
  if (SHOTS) await p.screenshot({ path: `${SHOTS}/aitools.png` });
  await p.keyboard.press('Escape');

  // ---- an edit can't set the hash or the ThunderPhone tool ids, and unknown tools are dropped ----
  const { id: _id, sync: _s, addresses: _a, has_tool_token: _h, tool_token_at: _t, ...rest } = a;
  const put = await call('PUT', '/assistants/' + asst.id, { ...rest, tool_token_hash: 'a'.repeat(64), integrations: { text_person: 'x' }, tools: ['recent_calls', 'bogus', 'text_person'] });
  check(put.status === 200 && JSON.stringify(put.body.tools) === JSON.stringify(['text_person', 'recent_calls']) && put.body.has_tool_token === true, 'unknown tools are dropped and the token is kept: ' + put.status);
  const again = await call('POST', '/assistants/' + asst.id + '/tool-token');
  check(again.status === 200 && again.body.token !== token, 'a new token is a different token');

  check(errs.length === 0, 'no page errors' + (errs.length ? ': ' + errs.join(' | ') : ''));
  await b.close();
  console.log(fails ? `${fails} FAILED` : 'ALL PASSED');
  process.exit(fails ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
