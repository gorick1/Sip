// Configuration history (undo any Apply) and encrypted backups.
import { h, clear, api, toast, attempt, modal, pill, table, icon, fmtTime, form, busy } from './ui.js';

const quiet = (pr) => pr.catch(() => null);
const fmtBytes = (n) => n >= 1 << 30 ? `${(n / (1 << 30)).toFixed(1)} GB` : n >= 1 << 20 ? `${(n / (1 << 20)).toFixed(1)} MB` : `${Math.max(1, Math.round(n / 1024))} KB`;
const noteText = (v) => v.note === 'rollback' ? `Rolled back to ${fmtTime(v.from)}` : v.note === 'restore' ? `Restored from a backup made ${fmtTime(v.from)}` : v.note;
const plural = (n, one, many) => `${n} ${n === 1 ? one : many}`;
const COUNT_LABELS = { extensions: 'People and rooms', phones: 'Phones', trunks: 'Phone lines', ring_groups: 'Ring groups', menus: 'Call menus', contacts: 'Contacts', recordings: 'Recordings', mailboxes: 'Shared mailboxes', doorbells: 'Doorbells', accounts: 'Accounts' };

// changeList draws a diff as a readable list.
export function changeList(changes, empty = 'No differences.') {
  if (!changes.length) return h('p', { class: 'muted' }, empty);
  return h('ul', { class: 'changes' }, changes.map((c) => h('li', { class: 'chg-' + c.kind },
    h('div', {}, h('b', {}, c.section), c.item ? [' · ', c.item] : null, ' ', pill(c.kind, c.kind === 'added' ? 'ok' : c.kind === 'removed' ? 'warn' : '')),
    c.fields?.length ? h('ul', { class: 'fields' }, c.fields.map((f) => h('li', {}, h('span', { class: 'muted' }, f.field + ': '),
      h('span', { class: 'from' }, f.from), ' → ', h('span', { class: 'to' }, f.to)))) : null)));
}

async function download(res, fallback) {
  const blob = await res.blob();
  const m = /filename="([^"]+)"/.exec(res.headers.get('Content-Disposition') || '');
  const a = h('a', { download: m ? m[1] : fallback });
  a.href = URL.createObjectURL(blob); // h() refuses non-http links; a blob: URL of our own data is safe
  document.body.append(a); a.click(); a.remove();
  setTimeout(() => URL.revokeObjectURL(a.href), 10000);
}

export async function backupsPage(c, { header, route }) {
  header(c, 'Backups & history', 'Undo a change you applied, and keep an encrypted copy of everything somewhere safe.');
  const [versions, b] = await Promise.all([api('GET', '/versions'), api('GET', '/backups')]);

  // ---------- configuration history ----------
  c.append(h('div', { class: 'section-head' }, h('h2', {}, 'Configuration history')));
  c.append(h('p', { class: 'muted' }, 'Each time you press Apply, SipDeck keeps a copy of the configuration (the last 50). Roll back to undo. Accounts, contacts, block lists, recordings and pictures are not changed by a roll-back.'));
  const showChanges = async (v) => {
    const d = await api('GET', '/versions/' + v.id);
    await modal(`Changes applied ${fmtTime(v.time)}`, h('div', {},
      h('p', { class: 'muted' }, `By ${v.user || 'someone'}${v.note ? ' — ' + noteText(v) : ''}`),
      d.first ? h('p', {}, 'This is the oldest version kept.') : changeList(d.changes, 'Nothing changed in the configuration.')), { wide: true });
  };
  const rollBack = async (v) => {
    const d = await api('GET', '/versions/' + v.id);
    const applyNow = h('input', { type: 'checkbox', class: 'switch', role: 'switch', id: 'rb-apply', checked: true });
    const body = h('div', {},
      h('p', {}, 'Rolling back makes these changes to the current configuration:'),
      changeList(d.rollback, 'The current configuration already matches this version.'),
      h('div', { class: 'field' }, h('div', { class: 'switchrow' }, h('label', { for: 'rb-apply' }, h('div', { class: 'lbl' }, 'Apply right away'),
        h('div', { class: 'hint' }, 'Otherwise press Apply changes when you’re ready.')), applyNow)));
    const r = await modal(`Roll back to ${fmtTime(v.time)}?`, body, { wide: true, saveLabel: 'Roll back',
      onSave: () => api('POST', `/versions/${v.id}/restore`, { apply: applyNow.checked }) });
    if (!r) return;
    if (r.apply_error) toast(r.apply_error, true); else toast(applyNow.checked ? 'Rolled back and applied' : 'Rolled back — press Apply changes to make it live');
    route();
  };
  c.append(table([
    { label: 'Applied', get: (v) => fmtTime(v.time) },
    { label: 'By', get: (v) => v.user || '—' },
    { label: 'What changed', get: (v) => [v.note ? [h('b', {}, noteText(v)), ' · '] : null, h('span', { class: 'muted' }, v.summary || '')] },
    { label: '', class: 'actions', get: (v) => [
      h('button', { class: 'btn small', onclick: () => quiet(showChanges(v)) }, 'Changes'),
      v.id === versions[0]?.id ? pill('Current', 'ok') : h('button', { class: 'btn small', onclick: () => quiet(attempt(() => rollBack(v))) }, icon('back'), 'Roll back')] },
  ], versions, 'Nothing yet. A version is saved each time you press Apply changes.'));

  // ---------- backups ----------
  c.append(h('div', { class: 'section-head mt' }, h('h2', {}, 'Nightly backup')));
  const s = b.settings;
  const passState = h('span');
  const drawPass = (has) => { clear(passState).append(has ? pill('Passphrase set', 'ok') : pill('No passphrase yet', 'warn')); };
  drawPass(b.has_passphrase);
  const setPass = async () => {
    const p1 = h('input', { type: 'password', id: 'bk-p1', autocomplete: 'new-password', minlength: b.min_passphrase, required: true });
    const p2 = h('input', { type: 'password', id: 'bk-p2', autocomplete: 'new-password', required: true });
    const ok = await modal('Backup passphrase', h('div', {},
      h('div', { class: 'note warn' }, 'Write it down somewhere other than this box. Without it a backup can’t be opened — not even by SipDeck.'),
      h('div', { class: 'field' }, h('label', { for: 'bk-p1' }, 'Passphrase'), p1, h('div', { class: 'hint' }, `At least ${b.min_passphrase} characters. A few random words work well.`)),
      h('div', { class: 'field' }, h('label', { for: 'bk-p2' }, 'Type it again'), p2)), {
      saveLabel: 'Save', onSave: async () => {
        if (p1.value !== p2.value) throw new Error('The two passphrases don’t match.');
        await api('PUT', '/backups/passphrase', { passphrase: p1.value });
        return true;
      } });
    if (ok) { toast('Passphrase saved'); drawPass(true); }
  };
  const hours = Array.from({ length: 24 }, (_, i) => [String(i), new Date(2000, 0, 1, i).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' })]);
  const f = form([
    { key: 'enabled', label: 'Back up every night', type: 'checkbox' },
    { key: 'hour', label: 'At', type: 'select', options: hours, half: true },
    { key: 'keep', label: 'Backups to keep', type: 'number', min: 1, max: 60, half: true },
    { key: 'voicemail', label: 'Include voicemail messages', type: 'checkbox' },
    { key: 'copy_dir', label: 'Also copy to this folder', placeholder: '/mnt/sipdeck-backup', hint: 'Optional: a network share mounted on this box, e.g. Home Assistant’s Samba share. SipDeck never creates this folder, so an unmounted share is reported instead of filling the local disk.' },
  ], { ...s, hour: String(s.hour) });
  const saveBtn = h('button', { class: 'btn primary', onclick: (e) => busy(e.currentTarget, async () => {
    const v = f.values();
    await quiet(attempt(() => api('PUT', '/backups/settings', { ...v, hour: +v.hour, keep: +v.keep }), 'Backup settings saved'));
  }) }, 'Save');
  const lastBox = h('div');
  const files = h('div');
  const drawLast = (r) => {
    clear(lastBox);
    if (!r) { lastBox.append(h('p', { class: 'muted' }, 'No backup has been made yet.')); return; }
    lastBox.append(h('div', { class: 'note' + (r.ok && !r.copy_error ? '' : ' warn') },
      h('b', {}, r.ok ? 'Last backup: ' : 'Last backup failed: '), fmtTime(r.time), r.ok ? ` · ${fmtBytes(r.bytes)}` : ` — ${r.error}`,
      r.copied ? ' · copied to the share' : null, r.copy_error ? h('div', {}, r.copy_error) : null, r.warning ? h('div', {}, r.warning) : null));
  };
  const drawFiles = (list) => {
    clear(files).append(table([{ label: 'Backup', get: (x) => h('span', { class: 'mono' }, x.name) }, { label: 'Made', get: (x) => fmtTime(x.time) }, { label: 'Size', get: (x) => fmtBytes(x.size) },
      { label: '', class: 'actions', get: (x) => h('button', { class: 'btn small', onclick: (e) => busy(e.currentTarget, () => quiet(attempt(async () => download(await api('GET', '/backups/files/' + x.name, undefined, { raw: true }), x.name)))) }, icon('share'), 'Download') }],
    list, 'Backups made on this box show up here.'));
  };
  drawLast(b.last); drawFiles(b.files);
  const runBtn = h('button', { class: 'btn', onclick: (e) => busy(e.currentTarget, async () => {
    const r = await quiet(attempt(() => api('POST', '/backups/run')));
    const fresh = await api('GET', '/backups');
    drawLast(fresh.last); drawFiles(fresh.files);
    if (r) toast(r.copy_error ? 'Backup made, but not copied to the share' : 'Backup made', !!r.copy_error);
  }) }, 'Back up now');
  c.append(h('div', { class: 'card' },
    h('div', { class: 'row between mb' }, h('div', {}, h('b', {}, 'Encryption '), passState), h('button', { class: 'btn small', onclick: () => quiet(attempt(setPass)) }, icon('lock'), 'Set passphrase')),
    f.el, h('div', { class: 'row mt' }, saveBtn, runBtn), h('div', { class: 'mt' }, lastBox)));
  c.append(h('h3', { class: 'mt' }, 'Kept on this box'), files);

  // ---------- import from FreePBX ----------
  c.append(h('div', { class: 'section-head mt' }, h('h2', {}, 'Import from FreePBX')));
  c.append(h('div', { class: 'card' }, h('p', { class: 'muted' }, 'Bring people, groups, phone lines and rules over from a FreePBX backup, with a guide for moving your phones and number.'),
    h('div', { class: 'row mt' }, h('a', { class: 'btn', href: '#/move', id: 'import-freepbx' }, 'Import from FreePBX'))));

  // ---------- download / restore ----------
  c.append(h('div', { class: 'section-head mt' }, h('h2', {}, 'Download or restore')));
  const dlPass = h('input', { type: 'password', id: 'dl-pass', autocomplete: 'new-password', placeholder: `at least ${b.min_passphrase} characters` });
  const dlVM = h('input', { type: 'checkbox', class: 'switch', role: 'switch', id: 'dl-vm', checked: true });
  const dlBtn = h('button', { class: 'btn primary', onclick: (e) => busy(e.currentTarget, () => quiet(attempt(async () => {
    const res = await api('POST', '/backups/download', { passphrase: dlPass.value, voicemail: dlVM.checked }, { raw: true });
    await download(res, 'sipdeck.sdbackup');
    dlPass.value = '';
  }, 'Backup downloaded'))) }, icon('share'), 'Download backup');
  c.append(h('div', { class: 'card' }, h('h3', {}, 'Download a backup now'),
    h('p', { class: 'muted' }, 'Everything: settings, people and rooms with their passwords, recordings, pictures, call history, doorbell visits, certificates and (optionally) voicemail — encrypted with the passphrase you type here.'),
    h('div', { class: 'form' }, h('div', { class: 'field' }, h('label', { for: 'dl-pass' }, 'Passphrase for this file'), dlPass),
      h('div', { class: 'field' }, h('div', { class: 'switchrow' }, h('label', { for: 'dl-vm' }, h('div', { class: 'lbl' }, 'Include voicemail messages')), dlVM))),
    h('div', { class: 'row mt' }, dlBtn)));

  const file = h('input', { type: 'file', id: 'rs-file', accept: '.sdbackup,application/octet-stream' });
  const rsPass = h('input', { type: 'password', id: 'rs-pass', autocomplete: 'off' });
  const rsBtn = h('button', { class: 'btn', onclick: (e) => busy(e.currentTarget, () => quiet(attempt(async () => {
    if (!file.files[0]) throw new Error('Choose a backup file first.');
    const p = await api('POST', '/backups/restore', file.files[0], { headers: { 'X-Backup-Passphrase': rsPass.value } });
    rsPass.value = '';
    await confirmRestore(p);
  }))) }, icon('upload'), 'Check backup…');
  c.append(h('div', { class: 'card mt' }, h('h3', {}, 'Restore from a backup'),
    h('p', { class: 'muted' }, 'Pick a .sdbackup file. SipDeck checks it and shows what it holds before anything changes.'),
    h('div', { class: 'form' }, h('div', { class: 'field' }, h('label', { for: 'rs-file' }, 'Backup file'), file),
      h('div', { class: 'field' }, h('label', { for: 'rs-pass' }, 'Its passphrase'), rsPass)),
    h('div', { class: 'row mt' }, rsBtn)));

  async function confirmRestore(p) {
    const m = p.manifest;
    const rows = Object.keys(COUNT_LABELS).map((k) => ({ k, label: COUNT_LABELS[k], now: p.current[k] ?? 0, then: m.counts[k] ?? 0 }));
    const acc = h('input', { type: 'checkbox', class: 'switch', role: 'switch', id: 'rs-acc' });
    const ap = h('input', { type: 'checkbox', class: 'switch', role: 'switch', id: 'rs-apply', checked: true });
    const body = h('div', {},
      h('p', {}, `Made ${fmtTime(m.created)}${m.source_host ? ' on ' + m.source_host : ''} · ${m.files} files, ${fmtBytes(m.bytes)}${m.voicemail ? ', with voicemail' : ''}.`),
      table([{ label: '', get: (r) => r.label }, { label: 'Now', get: (r) => String(r.now) }, { label: 'In the backup', get: (r) => r.now === r.then ? String(r.then) : h('b', {}, String(r.then)) }], rows),
      h('details', { class: 'mt' }, h('summary', {}, plural(p.changes.length, 'configuration difference', 'configuration differences')), changeList(p.changes)),
      h('div', { class: 'field mt' }, h('div', { class: 'switchrow' }, h('label', { for: 'rs-acc' }, h('div', { class: 'lbl' }, 'Also restore sign-in accounts'),
        h('div', { class: 'hint' }, 'Off keeps today’s accounts and passwords. Turn on when setting up a replacement box.')), acc)),
      h('div', { class: 'field' }, h('div', { class: 'switchrow' }, h('label', { for: 'rs-apply' }, h('div', { class: 'lbl' }, 'Apply right away')), ap)),
      p.tunnel_on ? h('div', { class: 'note warn' }, 'This turns on the internet tunnel here. Turn it off on the old SipDeck first.') : null,
      h('div', { class: 'note warn' }, 'Files in the backup replace files with the same name here. Nothing else is deleted.'));
    const r = await modal('Restore this backup?', body, { wide: true, saveLabel: 'Restore',
      onSave: () => api('POST', '/backups/restore/' + p.token, { accounts: acc.checked, apply: ap.checked }) });
    if (!r) { quiet(api('DELETE', '/backups/restore/' + p.token)); return; }
    if (r.file_error || r.apply_error) toast(r.file_error || r.apply_error, true);
    else toast(`Restored (${r.files} files)`);
    route();
  }
}
