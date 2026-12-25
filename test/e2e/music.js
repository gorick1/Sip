// Browser test for Music Assistant: speakers, hold music from a playlist,
// and ringtones. Run it against a FRESH test install, with the fake Music
// Assistant (test/fakema) built:
//   go build -o /tmp/fakema ./test/fakema
//   SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck \
//   SIPDECK_FAKEMA=/tmp/fakema SIPDECK_PROV=http://127.0.0.1:8088 node test/e2e/music.js
// Asterisk isn't needed: the test checks what reaches Music Assistant.
const { chromium, devices } = require('playwright');
const fs = require('fs');
const http = require('http');
const { spawn } = require('child_process');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const PROV = process.env.SIPDECK_PROV || 'http://127.0.0.1:8088';
const SHOTS = process.env.SIPDECK_SHOTS || '';
const MA_TOKEN = 'ma-token-abcdefghijklmnopqrstuvwxyz';
let fails = 0;
const check = (ok, m) => { console.log((ok ? 'PASS ' : 'FAIL ') + m); if (!ok) fails++; };
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const until = async (fn, ms) => { const end = Date.now() + ms; while (Date.now() < end) { const v = await fn(); if (v) return v; await sleep(400); } return null; };
const getJSON = (u, auth) => new Promise((res, rej) => http.get(u, { headers: auth ? { Authorization: 'Basic ' + Buffer.from(auth).toString('base64') } : {} }, (r) => {
  const chunks = []; r.on('data', (d) => chunks.push(d)); r.on('end', () => res({ status: r.statusCode, body: Buffer.concat(chunks) }));
}).on('error', rej));
const maState = async () => JSON.parse((await getJSON('http://127.0.0.1:18095/state')).body);

(async () => {
  const ma = spawn(process.env.SIPDECK_FAKEMA, ['-token', MA_TOKEN], { stdio: 'ignore' });
  await sleep(500);
  const host = new globalThis.URL(URL).hostname;
  const b = await chromium.launch({ ...(process.env.HTTPS_PROXY ? { proxy: { server: process.env.HTTPS_PROXY, bypass: host + ',127.0.0.1' } } : {}) });
  const ctx = await b.newContext({ viewport: { width: 1280, height: 900 }, ignoreHTTPSErrors: true });
  const p = await ctx.newPage(); const errs = [];
  p.on('pageerror', (e) => errs.push(e.message));
  p.on('dialog', (d) => { errs.push('unexpected dialog: ' + d.message()); d.dismiss(); });
  p.on('console', (m) => { if (m.type() === 'error' && !/service ?worker|SSL|status of 4\d\d|status of 50[23]/i.test(m.text())) errs.push(m.text()); });
  await p.goto(URL + '/');
  await p.getByLabel('Username').fill('garrett');
  await p.getByLabel('Password').fill('correct horse battery');
  await p.getByRole('button', { name: 'Create account' }).click();
  await p.waitForSelector('.content');
  const api = (m, path, body) => p.evaluate(async ([m, path, body]) => {
    const s = await (await fetch('/api/session')).json();
    const r = await fetch('/api' + path, { method: m, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf }, body: body ? JSON.stringify(body) : undefined });
    return { status: r.status, body: r.status === 204 ? null : await r.json().catch(() => null) };
  }, [m, path, body]);
  const shot = async (name) => { if (SHOTS) await p.screenshot({ path: `${SHOTS}/${name}.png`, fullPage: true }); };

  // A phone and a page group to play through.
  const ext = (await api('POST', '/extensions', { number: '201', name: 'Kitchen', codecs: ['ulaw'], max_contacts: 1 })).body;
  const grp = (await api('POST', '/pagegroups', { name: 'Kitchen', number: '7001', members: [ext.id], beep: false })).body;
  check(grp && grp.id, 'page group made');

  // ---- connection
  await p.goto(URL + '/#/music');
  await p.waitForSelector('#music-conn');
  check(await p.locator('.nav a[href="#/music"]').count() === 1, 'Music is in the menu');
  check(await p.locator('#music-off').isVisible(), 'asks to turn Music Assistant on first');
  check(await p.locator('#rt-make').count() === 0, 'no ringtone maker while off');
  check((await api('PUT', '/music', { enabled: true, url: '', speakers: [] })).status === 422, 'turning on without an address is refused');
  check((await api('PUT', '/music', { enabled: false, url: 'http://ma.lan:8095/\nx', speakers: [] })).status === 422, 'a bad address is refused');
  check((await api('PUT', '/music', { enabled: false, url: 'http://ma.lan:8095', token: 'short', speakers: [] })).status === 422, 'a bad token is refused');
  check((await api('PUT', '/music', { enabled: false, url: 'http://ma.lan:8095', speakers: [{ name: 'X', page_group: '0123456789abcdef' }] })).status === 422, 'a speaker without a real page group is refused');
  await p.goto(URL + '/#/music');
  await p.waitForSelector('#music-conn');
  await p.locator('#music-conn .switchrow input').check();
  await p.locator('#music-conn').getByLabel('Music Assistant address').fill('127.0.0.1:18095');
  await p.locator('#music-conn').getByLabel('Token').fill(MA_TOKEN);
  await p.locator('#music-conn').getByLabel('Slimproto address (optional)').fill('127.0.0.1:13483');
  await p.click('#music-save');
  await p.waitForSelector('#music-speakers');
  const saved = (await api('GET', '/music')).body;
  check(saved.settings.url === 'http://127.0.0.1:18095' && saved.settings.token === '••••••••' && saved.settings.enabled, 'saved: address tidied, token masked (' + saved.settings.url + ')');
  await p.click('#music-check-btn');
  await p.waitForSelector('#music-check .note');
  check(/Connected to Music Assistant 2\.7\.1/.test(await p.textContent('#music-check')), 'check connection: ' + (await p.textContent('#music-check')).trim());

  // ---- speakers
  await p.click('#speaker-add');
  await p.getByLabel('Name in Music Assistant').fill('Kitchen phones');
  await p.locator('.modal button[type=submit]').click();
  await p.waitForSelector('#music-speakers td >> text=Kitchen phones');
  const ok = await until(async () => (await maState()).players.some((x) => x.name === 'Kitchen phones'), 10000);
  check(ok, 'the speaker shows up in Music Assistant as a player');
  check(await until(async () => /Ready/.test(await p.textContent('#music-speakers')), 12000), 'speaker status turns Ready');
  await shot('music-page');
  await p.locator('#music-speakers').getByRole('button', { name: 'Play' }).click();
  await p.waitForSelector('#ma-results [data-uri]');
  check(await p.locator('#ma-results [data-uri]').count() === 3, 'playlist picker lists 3 playlists');
  await p.fill('#ma-search', 'jazz');
  await until(async () => (await p.locator('#ma-results [data-uri]').count()) === 1, 4000);
  check(await p.locator('#ma-results [data-uri]').count() === 1, 'filtering playlists works');
  await shot('music-picker');
  await p.locator('.modal button[type=submit]').click();
  check(await p.locator('.modal .err').isVisible(), 'choosing nothing is refused');
  await p.click('#ma-results [data-uri]');
  await p.locator('.modal button[type=submit]').click();
  await p.waitForSelector('.toast >> text=Playing Jazz Evenings');
  const spk = (await api('GET', '/music')).body.settings.speakers[0];
  const spkPlayer = (await api('GET', '/music')).body.players.find((x) => x.kind === 'speaker');
  spkPlayer.player_id = 'pl' + spkPlayer.player_id.replaceAll(':', ''); // the id Music Assistant 2.11 gives it
  check((await maState()).commands.includes(`player_queues/play_media ${spkPlayer.player_id} library://playlist/2`), 'Music Assistant was asked to play the playlist on the speaker');
  check(await until(async () => /Playing/.test(await p.textContent('#music-speakers')), 12000), 'status turns Playing');
  await p.locator('#music-speakers').getByRole('button', { name: 'Stop' }).click();
  check(await until(async () => (await maState()).commands.includes('player_queues/stop ' + spkPlayer.player_id), 5000), 'Stop stops the queue');
  check((await api('POST', '/music/speakers/' + spk.id + '/play', { uri: 'javascript:alert(1)' })).status === 422, 'a bad media URI is refused');
  check((await api('POST', '/music/speakers/0123456789abcdef/play', { uri: 'library://playlist/1' })).status === 404, 'an unknown speaker is refused');

  // ---- hold music from a playlist
  await p.goto(URL + '/#/media');
  await p.waitForSelector('.content h1');
  await p.locator('.content').getByRole('button', { name: 'Add' }).last().click();
  await p.getByLabel('Name').fill('Lobby');
  await p.click('#moh-src-ma');
  await p.locator('.modal button[type=submit]').first().click();
  await p.waitForSelector('.modal .err:not([hidden])');
  check(/playlist/i.test(await p.locator('.modal .err').first().textContent()), 'Music Assistant hold music needs a playlist: ' + (await p.locator('.modal .err').first().textContent()));
  await p.click('#moh-pick');
  await p.waitForSelector('#ma-results [data-uri="library://playlist/1"]');
  await p.dblclick('#ma-results [data-uri="library://playlist/1"]');
  await p.waitForSelector('#moh-playlist >> text=Hold Music');
  await shot('music-moh-edit');
  await p.locator('.modal button[type=submit]').click();
  await p.waitForSelector('td >> text=Music Assistant');
  const cls = (await api('GET', '/moh')).body.find((x) => x.name === 'Lobby');
  check(cls && cls.source === 'ma' && cls.playlist === 'library://playlist/1' && cls.playlist_name === 'Hold Music', 'hold music class plays the Music Assistant playlist');
  check(await until(async () => (await maState()).players.some((x) => x.name === 'SipDeck hold: Lobby'), 10000), 'its player shows up in Music Assistant');
  // Back to files: the playlist is dropped.
  await p.locator('tr', { hasText: 'Lobby' }).getByRole('button', { name: 'Edit' }).click();
  check(await p.locator('#moh-src-ma.active').count() === 1, 'editor reopens on Music Assistant');
  await p.click('#moh-src-files');
  await p.locator('.modal button[type=submit]').click();
  await p.waitForSelector('.modal', { state: 'detached' });
  await sleep(300);
  const cls2 = (await api('GET', '/moh')).body.find((x) => x.name === 'Lobby');
  check(!cls2.source && !cls2.playlist, 'switching back to files drops the playlist');
  await api('PUT', '/moh/' + cls.id, { ...cls, id: undefined });
  await p.goto(URL + '/#/music');
  await p.waitForSelector('#music-hold');
  check(/Lobby/.test(await p.textContent('#music-hold')) && /Hold Music/.test(await p.textContent('#music-hold')), 'Music page lists the hold music');
  check(/Not used yet/.test(await p.textContent('#music-hold')), 'it says nobody hears it yet');
  await p.click('#music-hold [data-hold-use]');
  await p.waitForSelector('.toast >> text=Apply changes');
  check((await api('GET', '/settings')).body.default_moh === cls.id && /Everyone/.test(await p.textContent('#music-hold')), 'Use for everyone makes it the hold music');

  // ---- ringtone
  await p.click('#rt-pick');
  await p.fill('#ma-search', 'bells');
  await p.waitForSelector('#ma-results [data-uri="library://track/11"]');
  check(/The Ringers/.test(await p.textContent('#ma-results')), 'song search shows the artist');
  await p.click('#ma-results [data-uri="library://track/11"]');
  await p.locator('.modal button[type=submit]').click();
  check((await p.inputValue('#rt-name')) === 'Morning Bells', 'name filled from the song');
  await p.fill('#rt-start', '5');
  await p.click('#rt-make');
  await p.waitForSelector('#music-ringtones td >> text=Morning Bells', { timeout: 40000 });
  const rt = (await api('GET', '/media')).body.find((m) => m.category === 'ringtone');
  check(rt && rt.name === 'Morning Bells' && Math.round(rt.seconds) === 10, 'ringtone recorded: 10 s');
  check((await maState()).commands.some((c) => c.startsWith('player_queues/seek ')), 'skipped to the start point');
  await shot('music-ringtone');
  const defs = (await api('GET', '/phone-settings')).body;
  check(defs.find((d) => d.key === 'ringtone').options.some(([v, l]) => v === rt.id && /Morning Bells/.test(l)), 'ringtone offered in phone settings');
  check((await api('POST', '/music/ringtone', { uri: 'library://track/11', name: '', start: 0 })).status === 422, 'a ringtone needs a name');
  check((await api('POST', '/music/ringtone', { uri: 'library://track/11', name: 'x', start: -4 })).status === 422, 'start must be in the song');
  const ph = (await api('POST', '/phones', { mac: '805ec0aa0042', vendor: 'yealink', model: 'SIP-T46U', extension_id: ext.id, settings: { ringtone: rt.id } }));
  check(ph.status === 201, 'phone set to the ringtone');
  const prov = (await api('POST', '/provisioning/reveal')).body;
  const auth = prov.username + ':' + prov.password;
  const cfg = (await getJSON(PROV + '/805ec0aa0042.cfg', auth)).body.toString();
  check(cfg.includes(`phone_setting.ring_type = Custom:sipdeck-${rt.id}.wav`) && /ringtone\.url = http:\/\/.*\/sipdeck-[0-9a-f]{16}\.wav/.test(cfg), 'phone config points at the ringtone');
  const wav = await getJSON(`${PROV}/sipdeck-${rt.id}.wav`, auth);
  check(wav.status === 200 && wav.body.length < 95000 && wav.body.readUInt16LE(20) === 7 && wav.body.readUInt32LE(24) === 8000, `ringtone file: ${wav.body.length} bytes of 8 kHz µ-law`);
  check((await getJSON(`${PROV}/sipdeck-${rt.id}.wav`)).status === 401, 'ringtone needs the provisioning password');

  // ---- remove the speaker
  await p.goto(URL + '/#/music');
  await p.waitForSelector('#music-speakers');
  await p.locator('#music-speakers').getByRole('button', { name: 'Remove' }).click();
  await p.locator('.modal button[type=submit]').click();
  await p.waitForSelector('#music-speakers .empty');
  check(await until(async () => !(await maState()).players.some((x) => x.name === 'Kitchen phones'), 8000), 'removed speaker leaves Music Assistant');

  // ---- phone layout
  const m = await b.newContext({ ...devices['iPhone 13'], ignoreHTTPSErrors: true });
  const mp = await m.newPage();
  await mp.goto(URL + '/');
  await mp.getByLabel('Username').fill('garrett');
  await mp.getByLabel('Password').fill('correct horse battery');
  await mp.getByRole('button', { name: 'Sign in' }).click();
  await mp.waitForSelector('.content');
  await mp.goto(URL + '/#/music');
  await mp.waitForSelector('#music-ringtones');
  const wide = await mp.evaluate(() => document.documentElement.scrollWidth > window.innerWidth + 1);
  check(!wide, 'no sideways scrolling on a phone');
  if (SHOTS) await mp.screenshot({ path: `${SHOTS}/music-phone.png`, fullPage: true });

  check(errs.length === 0, 'no page errors' + (errs.length ? ': ' + errs.join(' | ') : ''));
  await b.close();
  ma.kill();
  console.log(fails ? `${fails} FAILED` : 'ALL PASSED');
  process.exit(fails ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
