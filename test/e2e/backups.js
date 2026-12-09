// Browser test for Backups & history. Run it against a FRESH test install
// (Asterisk not needed):
//   SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_SETUP_TOKEN_FILE=/var/lib/sipdeck/setup-token node test/e2e/backups.js
// SIPDECK_SHOTS=/some/dir saves screenshots.
const { chromium, devices } = require('playwright');
const fs = require('fs');
const os = require('os');
const path = require('path');
const URL = process.env.SIPDECK_URL || 'https://127.0.0.1:8443';
const TOKEN = fs.readFileSync(process.env.SIPDECK_SETUP_TOKEN_FILE, 'utf8').trim();
const DATA = path.dirname(process.env.SIPDECK_SETUP_TOKEN_FILE);
const SHOTS = process.env.SIPDECK_SHOTS || ''; let fails = 0;
const check = (ok, m) => { console.log((ok ? 'PASS ' : 'FAIL ') + m); if (!ok) fails++; };
const PASS = 'purple elephant umbrella 42';

(async () => {
  const host = new globalThis.URL(URL).hostname;
  const b = await chromium.launch({ ...(process.env.HTTPS_PROXY ? { proxy: { server: process.env.HTTPS_PROXY, bypass: host } } : {}) });
  const ctx = await b.newContext({ viewport: { width: 1280, height: 900 }, ignoreHTTPSErrors: true, acceptDownloads: true });
  const p = await ctx.newPage(); const errs = [];
  p.on('pageerror', (e) => errs.push(e.message));
  p.on('dialog', (d) => { errs.push('unexpected dialog: ' + d.message()); d.dismiss(); });
  p.on('console', (m) => { if (m.type() === 'error' && !/service ?worker|SSL|502|503|Bad Gateway|status of 4\d\d|not connected to Asterisk/i.test(m.text())) errs.push(m.text()); });
  await p.goto(URL + '/');
  await p.getByLabel('Setup token').fill(TOKEN);
  await p.getByLabel('Admin username').fill('garrett');
  await p.getByLabel('Password').fill('correct horse battery');
  await p.getByRole('button', { name: 'Create admin' }).click();
  await p.waitForSelector('.content');
  const api = (m, path, body) => p.evaluate(async ([m, path, body]) => {
    const s = await (await fetch('/api/session')).json();
    const r = await fetch('/api' + path, { method: m, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf }, body: body ? JSON.stringify(body) : undefined });
    return { status: r.status, body: r.status === 204 ? null : await r.json().catch(() => null) };
  }, [m, path, body]);
  const shot = async (n) => { if (SHOTS) await p.screenshot({ path: `${SHOTS}/${n}.png`, fullPage: true }); };
  const ext = (number, name) => ({ number, name, codecs: ['ulaw'], max_contacts: 1, voicemail: false, outbound: false });
  const exts = async () => (await api('GET', '/extensions')).body.map((e) => `${e.number}:${e.name}`).sort().join(',');

  // Two applies make two versions.
  const k = (await api('POST', '/extensions', ext('101', 'Kitchen'))).body;
  check((await api('POST', '/apply')).status === 200, 'first apply');
  const { id: kid, ...kbody } = k;
  const ren = await api('PUT', '/extensions/' + kid, { ...kbody, name: 'Kitchen phone' });
  check(ren.status === 200, 'rename -> ' + ren.status);
  await api('POST', '/extensions', ext('102', 'Office'));
  await api('PUT', '/settings', { ...(await api('GET', '/settings')).body, ring_seconds: 40 });
  await api('POST', '/apply');
  const vs = (await api('GET', '/versions')).body;
  check(vs.length === 2 && /102 · Office added/.test(vs[0].summary) && vs[0].user === 'garrett', 'each apply saves a version with a summary: ' + vs[0]?.summary);
  await api('POST', '/apply');
  check((await api('GET', '/versions')).body.length === 2, 'applying with no changes saves nothing new');

  await p.goto(URL + '/#/backups');
  await p.getByRole('heading', { name: 'Configuration history' }).waitFor();
  check(await p.locator('tbody tr').first().getByText('Current').isVisible(), 'newest version marked current');
  await p.locator('tbody tr').first().getByRole('button', { name: 'Changes' }).click();
  const ch = p.getByRole('dialog');
  await ch.getByText('Office').waitFor();
  check(await ch.locator('li', { hasText: '102 · Office' }).getByText('added').isVisible(), 'changes list the added extension');
  const nameRow = ch.locator('.fields li', { hasText: 'name:' });
  check(await nameRow.locator('.from').textContent() === 'Kitchen' && await nameRow.locator('.to').textContent() === 'Kitchen phone', 'a renamed extension shows old → new');
  check(await ch.locator('li', { hasText: 'secret' }).count() === 0, 'unchanged secrets are not listed');
  check(await ch.locator('li', { hasText: 'ring seconds' }).getByText('40').isVisible(), 'changed settings show old → new');
  await shot('backup-changes');
  await ch.getByRole('button', { name: 'Done' }).click();

  // Roll back to the first version, applying at once.
  await p.locator('tbody tr').nth(1).getByRole('button', { name: 'Roll back' }).click();
  const rb = p.getByRole('dialog', { name: /Roll back to/ });
  await rb.getByText('removed').first().waitFor();
  check(await rb.locator('li', { hasText: '102 · Office' }).getByText('removed').isVisible(), 'roll-back preview says what it will remove');
  await rb.getByRole('button', { name: 'Roll back' }).click();
  await p.getByText('Rolled back and applied').waitFor();
  check(await exts() === '101:Kitchen', 'roll-back restored the extensions');
  check((await api('GET', '/settings')).body.ring_seconds === 25, 'roll-back restored settings');
  const vs2 = (await api('GET', '/versions')).body;
  check(vs2.length === 3 && vs2[0].note === 'rollback' && vs2[0].from === vs[1].time, 'the roll-back is itself a version, pointing at the one restored');
  check(await p.locator('tbody tr').first().getByText(/^Rolled back to /).isVisible(), 'the history says it was a roll-back');
  check(!(await api('GET', '/status')).body.dirty, 'nothing left to apply');

  // Nightly backup
  await p.getByRole('button', { name: 'Back up now' }).click();
  await p.locator('.toast', { hasText: /passphrase/ }).waitFor();
  check(true, 'backing up without a passphrase explains why it failed');
  await p.getByRole('button', { name: 'Set passphrase' }).click();
  const pd = p.getByRole('dialog', { name: 'Backup passphrase' });
  await pd.getByLabel('Passphrase', { exact: true }).fill(PASS);
  await pd.getByLabel('Type it again').fill(PASS + 'x');
  await pd.getByRole('button', { name: 'Save' }).click();
  await pd.getByText('don’t match').waitFor();
  await pd.getByLabel('Type it again').fill(PASS);
  await pd.getByRole('button', { name: 'Save' }).click();
  await p.getByText('Passphrase set').waitFor();
  const passFile = path.join(DATA, 'backup-passphrase');
  check((fs.statSync(passFile).mode & 0o777) === 0o600, 'passphrase stored 0600 outside state.json');
  check(!fs.readFileSync(path.join(DATA, 'state.json'), 'utf8').includes(PASS), 'passphrase not in state.json');
  await p.getByLabel('Back up every night').check();
  await p.getByLabel('Also copy to this folder').fill('/nonexistent-share/sipdeck');
  await p.getByRole('button', { name: 'Save', exact: true }).click();
  await p.getByText('Backup settings saved').waitFor();
  await p.getByRole('button', { name: 'Back up now' }).click();
  await p.getByText('Backup made, but not copied to the share').waitFor();
  check(await p.getByText(/doesn't exist \(is the share mounted\?\)/).isVisible(), 'an unmounted share is reported');
  check(!fs.existsSync('/nonexistent-share'), 'the share folder was not created');
  check(await p.locator('td .mono', { hasText: /^sipdeck-\d{8}-\d{6}\.sdbackup$/ }).count() === 1, 'the backup is listed');
  const raw = fs.readFileSync(path.join(DATA, 'backups', fs.readdirSync(path.join(DATA, 'backups')).find((f) => f.endsWith('.sdbackup'))));
  check(raw.slice(0, 8).toString() === 'SDBACKv1' && !raw.includes('Kitchen'), 'the file on disk is encrypted');
  await shot('backup-page');

  // Download a fresh backup with its own passphrase.
  await p.getByLabel('Passphrase for this file').fill('another long passphrase');
  const [dl] = await Promise.all([p.waitForEvent('download'), p.getByRole('button', { name: 'Download backup' }).click()]);
  const file = path.join(os.tmpdir(), 'sipdeck-e2e.sdbackup');
  await dl.saveAs(file);
  check(/^sipdeck-\d{8}-\d{6}\.sdbackup$/.test(dl.suggestedFilename()) && fs.statSync(file).size > 100, 'download gives an .sdbackup file');
  check((await api('POST', '/backups/download', { passphrase: 'short', voicemail: false })).status === 422, 'a short passphrase is refused');

  // Change things, then restore the downloaded file.
  await api('POST', '/extensions', ext('103', 'Garage'));
  await p.getByLabel('Backup file').setInputFiles(file);
  await p.getByLabel('Its passphrase').fill('not the passphrase');
  await p.getByRole('button', { name: 'Check backup…' }).click();
  await p.locator('.toast', { hasText: 'wrong passphrase' }).waitFor();
  check(true, 'a wrong passphrase is reported');
  await p.getByLabel('Its passphrase').fill('another long passphrase');
  await p.getByRole('button', { name: 'Check backup…' }).click();
  const rd = p.getByRole('dialog', { name: 'Restore this backup?' });
  await rd.waitFor();
  check(await rd.getByRole('row', { name: /Extensions 2 1/ }).count() === 1, 'preview compares counts (2 now, 1 in the backup)');
  await shot('backup-restore');
  await rd.getByRole('button', { name: 'Restore' }).click();
  await p.locator('.toast', { hasText: /^Restored/ }).waitFor();
  check(await exts() === '101:Kitchen', 'restore brought back the backed-up extensions');
  check((await api('GET', '/accounts')).status !== 401, 'still signed in after restoring (accounts kept)');
  const fake = path.join(os.tmpdir(), 'not-a-backup.sdbackup');
  fs.writeFileSync(fake, 'hello there, I am not a backup');
  await p.getByLabel('Backup file').setInputFiles(fake);
  await p.getByLabel('Its passphrase').fill('another long passphrase');
  await p.getByRole('button', { name: 'Check backup…' }).click();
  await p.locator('.toast', { hasText: "isn't a SipDeck backup" }).waitFor();
  check(true, 'a random file is refused');
  check(fs.readdirSync(path.join(DATA, 'tmp')).filter((f) => f.startsWith('restore-')).length === 0, 'no staging folders left behind');

  // iPhone layout
  const m = await b.newContext({ ...devices['iPhone 14'], ignoreHTTPSErrors: true, storageState: await ctx.storageState() });
  const mp = await m.newPage();
  await mp.goto(URL + '/#/backups');
  await mp.getByRole('heading', { name: 'Configuration history' }).waitFor();
  const over = await mp.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  check(over <= 1, `fits an iPhone screen (${over})`);
  await m.close();

  fs.rmSync(file, { force: true }); fs.rmSync(fake, { force: true });
  check(!errs.length, 'no page errors' + (errs.length ? ': ' + errs.join(' | ') : ''));
  await b.close();
  console.log(fails ? `${fails} FAILED` : 'ALL PASSED');
  process.exit(fails ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
