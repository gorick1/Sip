// Contacts, spam screening, follow-me, and setting up phone apps by QR code.
import { h, clear, api, toast, attempt, modal, confirmBox, pill, table, icon, tile, busy, fmtTime, form } from './ui.js';

const LABELS = [['mobile', 'Mobile'], ['home', 'Home'], ['work', 'Work'], ['other', 'Other']];
const labelName = (l) => (LABELS.find((x) => x[0] === l) || [l, l])[1];
const copy = (text, what = 'Copied') => navigator.clipboard.writeText(text).then(() => toast(what), () => toast('Copy failed — select the text and copy it yourself', true));

// Pretty-print a North American number; leave others alone.
export function fmtNumber(n) {
  if (!n) return '';
  const d = n.replace(/^\+/, '');
  if (/^1?\d{10}$/.test(d)) { const x = d.slice(-10); return `(${x.slice(0, 3)}) ${x.slice(3, 6)}-${x.slice(6)}`; }
  return n;
}

// ---------------- contacts ----------------

export async function contactsPage(c, { header, route }) {
  const contacts = (await api('GET', '/contacts')) || [];
  const file = h('input', { type: 'file', accept: '.vcf,.csv,text/vcard,text/csv', class: 'hidden' });
  file.onchange = async () => {
    const f = file.files[0];
    if (!f) return;
    const r = await attempt(() => api('POST', '/contacts/import', new Blob([f], { type: 'text/plain' })));
    toast(`Imported ${r.added} contact${r.added === 1 ? '' : 's'}` + (r.skipped ? ` · ${r.skipped} skipped (already there or invalid)` : ''));
    route();
  };
  header(c, 'Contacts', 'Your phone book. Contacts show up in the phones’ directories, name incoming calls, and always get past spam screening.',
    h('div', { class: 'row' },
      h('button', { class: 'btn', onclick: () => file.click() }, icon('upload'), 'Import…'),
      h('a', { class: 'btn', href: '/api/contacts/export?format=vcf', download: 'sipdeck-contacts.vcf' }, 'Export'),
      h('button', { class: 'btn primary', onclick: () => edit(null) }, icon('plus'), 'Add')), file);

  if (!contacts.length) {
    c.append(h('div', { class: 'card how mb' }, tile('book', 'green'), h('h3', {}, 'Bring your iPhone contacts'),
      h('p', {}, 'On iPhone: open Contacts, tap ', h('b', {}, 'Lists'), ', touch and hold ', h('b', {}, 'All Contacts'), ', then ', h('b', {}, 'Export'),
        '. Send the .vcf file to this computer and press ', h('b', {}, 'Import…'), '. Google Contacts and spreadsheets (CSV with name and number columns) work too.')));
  }

  const search = h('input', { type: 'search', placeholder: 'Search name or number', 'aria-label': 'Search contacts', value: sessionStorage.getItem('ctSearch') || '' });
  const box = h('div');
  c.append(h('div', { class: 'toolbar mb' }, search, h('span', { class: 'muted' }, `${contacts.length} contact${contacts.length === 1 ? '' : 's'}`)), box);
  const draw = () => {
    sessionStorage.setItem('ctSearch', search.value);
    const q = search.value.trim().toLowerCase();
    const qd = q.replace(/\D/g, '');
    const rows = contacts.filter((x) => !q || x.name.toLowerCase().includes(q) || (x.company || '').toLowerCase().includes(q) || (qd && x.numbers.some((n) => n.number.includes(qd))))
      .sort((a, b) => (b.favorite - a.favorite) || a.name.localeCompare(b.name));
    clear(box).append(table([
      { label: 'Name', get: (x) => [x.favorite ? h('span', { class: 'star', title: 'Favorite' }, icon('star')) : null, h('b', {}, x.name), x.company ? h('div', { class: 'muted' }, x.company) : null] },
      { label: 'Numbers', get: (x) => x.numbers.map((n) => h('div', {}, h('span', { class: 'muted' }, labelName(n.label) + ' '), h('span', { class: 'mono' }, fmtNumber(n.number)))) },
      { label: '', class: 'actions', get: (x) => [
        h('button', { class: 'btn small', onclick: () => edit(x) }, 'Edit'), ' ',
        h('button', { class: 'btn small danger', onclick: async () => { if (await confirmBox(`Delete ${x.name}?`)) { await attempt(() => api('DELETE', '/contacts/' + x.id), 'Deleted'); route(); } } }, 'Delete')] },
    ], rows, contacts.length ? 'No matches.' : 'No contacts yet.'));
  };
  search.oninput = draw;
  draw();
  c.append(h('p', { class: 'muted mt' }, 'Phones load the phone book from SipDeck: Yealink as “Contacts” in the directory, Grandstream as the phone book, Poly as the contact directory. Press ',
    h('b', {}, 'Re-sync'), ' on the Phones page after big changes (phones also refresh it every few hours).'));

  async function edit(x) {
    const obj = x ? structuredClone(x) : { name: '', company: '', favorite: false, numbers: [{ label: 'mobile', number: '' }] };
    const nums = h('div');
    const rows = [];
    const addRow = (n) => {
      const sel = h('select', { 'aria-label': 'Type' }, LABELS.map(([v, l]) => h('option', { value: v }, l)));
      sel.value = n.label || 'mobile';
      const inp = h('input', { type: 'tel', value: n.number || '', placeholder: '+1 555 123 4567', 'aria-label': 'Number' });
      const row = h('div', { class: 'row ordrow' }, sel, inp, h('button', { class: 'btn small danger', type: 'button', onclick: () => { row.remove(); rows.splice(rows.indexOf(r), 1); } }, 'Remove'));
      const r = { sel, inp };
      rows.push(r);
      nums.append(row);
    };
    obj.numbers.forEach(addRow);
    const f = form([
      { key: 'name', label: 'Name', placeholder: 'Grandma', half: true },
      { key: 'company', label: 'Company', placeholder: 'optional', half: true },
      { key: 'favorite', label: 'Favorite', type: 'checkbox', hint: 'Listed first in the phones’ directory.' },
    ], obj);
    const body = h('div', {}, f.el, h('div', { class: 'field' }, h('label', {}, 'Numbers'), nums,
      h('button', { class: 'btn small', type: 'button', onclick: () => { if (rows.length < 8) addRow({}); } }, icon('plus'), 'Add number')));
    const saved = await modal(x ? 'Edit contact' : 'New contact', body, { onSave: () => {
      const v = { ...f.values(), numbers: rows.map((r) => ({ label: r.sel.value, number: r.inp.value.trim() })).filter((n) => n.number) };
      if (!v.numbers.length) throw new Error('Add at least one number.');
      return x ? api('PUT', '/contacts/' + x.id, v) : api('POST', '/contacts', v);
    } });
    if (saved) { toast('Saved'); route(); }
  }
}

// ---------------- spam screening ----------------

const VERDICTS = {
  contact: ['Contact', 'ok'], allowed: ['Allowed', 'ok'], passed: ['Passed the check', 'ok'], unknown: ['Unknown caller', ''],
  anonymous: ['No caller ID', 'warn'], blocked: ['Blocked', 'bad'], failed: ['Didn’t press the key', 'bad'],
};

export async function screeningPage(c, { header, route }) {
  const [sc, list, log, media] = await Promise.all([api('GET', '/screening'), api('GET', '/screenlist'), api('GET', '/screenlog'), api('GET', '/media')]);
  header(c, 'Spam screening', 'Stop robocalls before they ring. Contacts always get through.');

  const f = form([
    { key: 'enabled', label: 'Screen calls from outside', type: 'checkbox', hint: 'Applies to every inbound route except the ones marked “skip screening”.' },
    { key: 'unknown', label: 'Callers who aren’t contacts', type: 'select', options: [['allow', 'Let them ring'], ['challenge', 'Ask them to press a key first']],
      hint: 'Robocallers almost never press the key. Real people hear “press 4” and are put through.' },
    { key: 'anonymous', label: 'No caller ID (withheld / “Unknown”)', type: 'select', options: [['allow', 'Let them ring'], ['challenge', 'Ask them to press a key first'], ['block', 'Block']] },
    { key: 'challenge_key', label: 'Key to press', type: 'select', half: true, options: [['random', 'A random key each time'], ...'123456789'.split('').map((d) => [d, d])] },
    { key: 'block_action', label: 'Blocked callers hear', type: 'select', half: true,
      options: [['disconnected', '“Not in service” tones'], ['busy', 'A busy signal'], ['hangup', 'Nothing (call rejected)']],
      hint: 'The not-in-service tones make some robodialers remove your number.' },
    { key: 'challenge_media', label: 'Greeting before “press …”', type: 'select', blank: 'None (just “press 4”)',
      options: (media || []).filter((m) => m.category !== 'moh').map((m) => [m.id, m.name]), hint: 'e.g. “You’ve reached the Smiths. To be connected,” — make one in Voice studio.' },
    { key: 'remember_passed', label: 'Remember callers who pass', type: 'checkbox', hint: 'They go on the allow list and aren’t asked again.' },
  ], sc);
  const save = h('button', { class: 'btn primary', onclick: async () => {
    await busy(save, () => attempt(() => api('PUT', '/screening', { ...sc, ...f.values() }), 'Saved'));
    route();
  } }, 'Save');
  c.append(h('div', { class: 'card' }, f.el, h('div', { class: 'row mt' }, save)));
  c.append(h('p', { class: 'muted' }, 'Got a spam call? Dial ', h('b', { class: 'mono' }, '*32'), ' right after hanging up to block that number from any phone.'));

  // Block / allow list.
  const num = h('input', { type: 'tel', placeholder: 'Number, or a prefix like 1900*', 'aria-label': 'Number to list' });
  const lbl = h('input', { type: 'text', placeholder: 'Note (optional)', 'aria-label': 'Note' });
  const kind = h('select', { 'aria-label': 'List' }, h('option', { value: 'block' }, 'Block'), h('option', { value: 'allow' }, 'Allow'));
  const add = h('button', { class: 'btn', onclick: async () => {
    if (!num.value.trim()) return;
    await busy(add, () => attempt(() => api('POST', '/screenlist', { number: num.value.trim(), label: lbl.value.trim(), kind: kind.value }), 'Added'));
    route();
  } }, icon('plus'), 'Add');
  c.append(h('h2', { class: 'mt' }, 'Blocked and allowed numbers'), h('div', { class: 'toolbar mb' }, num, lbl, kind, add));
  const SOURCES = { manual: 'Added here', challenge: 'Passed the check', phone: 'Blocked with *32' };
  c.append(table([
    { label: 'Number', get: (e) => [h('b', { class: 'mono' }, e.number.endsWith('*') ? e.number : fmtNumber(e.number)), e.label ? h('div', { class: 'muted' }, e.label) : null] },
    { label: 'List', get: (e) => e.kind === 'block' ? pill('Blocked', 'bad') : pill('Allowed', 'ok') },
    { label: 'From', get: (e) => h('span', { class: 'muted' }, SOURCES[e.source] || e.source) },
    { label: 'Calls', get: (e) => e.hits ? `${e.hits} · last ${fmtTime(e.last_hit)}` : '—' },
    { label: '', class: 'actions', get: (e) => [
      h('button', { class: 'btn small', onclick: async () => { await attempt(() => api('PUT', '/screenlist/' + e.id, { ...e, kind: e.kind === 'block' ? 'allow' : 'block' })); route(); } },
        e.kind === 'block' ? 'Allow instead' : 'Block instead'), ' ',
      h('button', { class: 'btn small danger', onclick: async () => { await attempt(() => api('DELETE', '/screenlist/' + e.id), 'Removed'); route(); } }, 'Remove')] },
  ], list || [], 'Nothing listed yet.'));

  // Recent calls.
  c.append(h('div', { class: 'row mt' }, h('h2', { class: 'grow' }, 'Recent outside calls'),
    (log || []).length ? h('button', { class: 'btn small', onclick: async () => { if (await confirmBox('Clear the list of recent calls?', 'Clear')) { await api('DELETE', '/screenlog'); route(); } } }, 'Clear') : null));
  const listed = new Map((list || []).map((e) => [e.number, e.kind]));
  c.append(table([
    { label: 'When', get: (e) => fmtTime(e.time) },
    { label: 'Caller', get: (e) => [h('b', {}, e.name || (e.number === 'anonymous' ? 'No caller ID' : fmtNumber(e.number))), e.name ? h('div', { class: 'muted mono' }, fmtNumber(e.number)) : null] },
    { label: 'Result', get: (e) => pill(...(VERDICTS[e.verdict] || [e.verdict])) },
    { label: '', class: 'actions', get: (e) => e.number === 'anonymous' || e.verdict === 'contact' ? null : [
      listed.get(e.number) !== 'block' ? h('button', { class: 'btn small danger', onclick: async () => { await attempt(() => api('POST', '/screening/block', { number: e.number, kind: 'block' }), 'Blocked'); route(); } }, 'Block') : null, ' ',
      listed.get(e.number) !== 'allow' ? h('button', { class: 'btn small', onclick: async () => { await attempt(() => api('POST', '/screening/block', { number: e.number, kind: 'allow' }), 'Allowed'); route(); } }, 'Allow') : null] },
  ], log || [], 'No outside calls yet.'));
}

// ---------------- follow-me ----------------

export async function followMePage(c, { header, route }) {
  const rows = (await api('GET', '/followme')) || [];
  header(c, 'Follow-me', 'Ring your cell phone when the desk phone isn’t answered. Calls go out through your outbound routes (e.g. Telnyx).');
  c.append(h('div', { class: 'grid mb' },
    h('div', { class: 'card how' }, tile('forward', 'teal'), h('h3', {}, 'How it works'),
      h('p', {}, 'Calls to the extension ring the desk phone first, then your cell. With “press 1 to accept” your cell’s voicemail can’t grab the call — if nobody presses 1 it goes to SipDeck voicemail.')),
    h('div', { class: 'card how' }, tile('hash', 'pink'), h('h3', {}, 'Switch it from a phone'),
      h('p', {}, 'Dial ', h('b', { class: 'mono' }, '*21'), ' on the desk phone to turn follow-me on or off for that extension. Do-not-disturb pauses it.'))));
  c.append(table([
    { label: 'Extension', get: (r) => [h('b', {}, r.name), h('div', { class: 'muted mono' }, r.number)] },
    { label: 'On', get: (r) => {
      if (!r.config.numbers.length) return h('span', { class: 'muted' }, 'No number');
      if (r.on === null) return h('span', { class: 'muted', title: 'Asterisk isn’t connected' }, '—');
      const sw = h('input', { type: 'checkbox', class: 'switch', role: 'switch', checked: r.on, 'aria-label': `Follow-me for ${r.name}` });
      sw.onchange = async () => {
        try { await api('PUT', `/extensions/${r.extension_id}/followme`, { config: r.config, on: sw.checked }); toast(sw.checked ? `Follow-me on for ${r.name}` : `Follow-me off for ${r.name}`); }
        catch (e) { sw.checked = !sw.checked; toast(e.message, true); }
      };
      return sw;
    } },
    { label: 'Rings', get: (r) => r.config.numbers.length ? [h('div', {}, r.config.numbers.map(fmtNumber).join(', ')),
      h('div', { class: 'muted' }, r.config.mode === 'together' ? `with the desk phone · ${r.config.cell_seconds}s` : `after ${r.config.desk_seconds}s on the desk phone`, r.config.confirm ? ' · press 1' : ''),
      (r.unroutable || []).length ? h('div', { class: 'note warn' }, `No outbound route can dial ${r.unroutable.map(fmtNumber).join(', ')} — follow-me can’t reach it. Fix the number or add a pattern under Outbound routes.`) : null] : '—' },
    { label: '', class: 'actions', get: (r) => h('button', { class: 'btn small', onclick: () => edit(r) }, r.config.numbers.length ? 'Edit' : 'Set up') },
  ], rows, 'Add an extension first.'));

  async function edit(r) {
    const cfg = { numbers: [], mode: 'after', desk_seconds: 15, cell_seconds: 25, confirm: true, show_caller: false, ...r.config };
    const ins = [0, 1, 2].map((i) => h('input', { type: 'tel', value: cfg.numbers[i] || '', placeholder: i ? 'another number (optional)' : '+1 555 123 4567', 'aria-label': `Cell number ${i + 1}` }));
    const f = form([
      { key: 'mode', label: 'When', type: 'select', options: [['after', 'After the desk phone rings for a while'], ['together', 'At the same time as the desk phone']] },
      { key: 'desk_seconds', label: 'Desk phone rings first (seconds)', type: 'number', min: 5, max: 120, half: true },
      { key: 'cell_seconds', label: 'Cell rings for (seconds)', type: 'number', min: 10, max: 120, half: true, hint: 'Keep it shorter than your cell’s voicemail delay (usually 25-30 s).' },
      { key: 'confirm', label: '“Press 1 to accept” on the cell', type: 'checkbox', hint: 'Stops your cell voicemail answering SipDeck calls.' },
      { key: 'show_caller', label: 'Show the caller’s number on my cell', type: 'checkbox', hint: 'Off shows your own number. Some carriers (Telnyx included) only allow numbers you own unless enabled on your account.' },
    ], cfg);
    const on = h('input', { type: 'checkbox', class: 'switch', role: 'switch', checked: r.on ?? true, id: 'fm-on' });
    const body = h('div', {}, h('div', { class: 'field' }, h('label', {}, 'Cell numbers'), ...ins), f.el,
      h('div', { class: 'field' }, h('div', { class: 'switchrow' }, h('label', { for: 'fm-on' }, h('div', { class: 'lbl' }, 'Follow-me on')), on)));
    const saved = await modal(`Follow-me for ${r.name}`, body, { onSave: () => {
      const v = f.values();
      const config = { ...cfg, ...v, numbers: ins.map((i) => i.value.trim()).filter(Boolean) };
      return api('PUT', `/extensions/${r.extension_id}/followme`, { config, on: r.on === null ? null : (config.numbers.length ? on.checked : false) });
    } });
    if (saved) { toast('Saved — press Apply changes'); route(); }
  }
}

// ---------------- phone app setup (QR) ----------------

export async function phoneAppSheet(ext, { route }) {
  const settings = (await api('GET', '/settings')) || {};
  const hosts = [settings.pbx_host, settings.external_address].filter(Boolean);
  const host = h('input', { type: 'text', value: hosts[0] || '', placeholder: '192.168.1.10', list: 'pa-hosts', 'aria-label': 'Server address' });
  const dl = h('datalist', { id: 'pa-hosts' }, hosts.map((x) => h('option', { value: x })));
  const tr = h('select', { 'aria-label': 'Transport' }, h('option', { value: 'udp' }, 'UDP'), settings.enable_tcp ? h('option', { value: 'tcp' }, 'TCP (better on cell data / VPN)') : null);
  const out = h('div', { class: 'qrbox' });
  let timer;
  const make = h('button', { class: 'btn primary', type: 'button', onclick: () => busy(make, async () => {
    const r = await attempt(() => api('POST', `/extensions/${ext.id}/mobile`, { host: host.value.trim(), transport: tr.value }));
    clearInterval(timer);
    const left = h('span');
    const tick = () => {
      const s = Math.max(0, Math.round((new Date(r.expires) - Date.now()) / 1000));
      left.textContent = s ? `Works once, for ${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')} more` : 'Expired — make a new one';
      if (!s) clearInterval(timer);
    };
    timer = setInterval(tick, 1000);
    tick();
    const pw = h('span', { class: 'mono' }, '••••••••');
    clear(out).append(
      h('div', { class: 'qrgrid' },
        h('div', {}, h('img', { src: r.qr, alt: 'QR code to set up the phone app', class: 'qrimg' }), h('div', { class: 'muted small-text center' }, left)),
        h('ol', { class: 'steps' },
          h('li', {}, 'Install ', h('b', {}, 'Linphone'), ' from the App Store (free).'),
          h('li', {}, 'Open it and choose ', h('b', {}, 'Use SIP account'), ' → ', h('b', {}, 'Fetch remote configuration'), ' (or ', h('b', {}, 'Scan QR code'), ').'),
          h('li', {}, 'Point the camera at this code. The account appears and registers within a few seconds.'),
          h('li', {}, 'Make a test call to another extension.'))),
      r.max_contacts < 2 ? h('div', { class: 'note warn mt' }, `Extension ${ext.number} allows only one device, so the app would replace the desk phone. `,
        h('button', { class: 'btn small', type: 'button', onclick: async () => {
          const { id, ...rest } = ext;
          await attempt(() => api('PUT', '/extensions/' + id, { ...rest, max_contacts: 2 }), 'Now 2 devices — press Apply changes');
          route();
        } }, 'Allow 2 devices')) : null,
      h('details', { class: 'mt' }, h('summary', {}, 'Other apps (Zoiper, Groundwire, Bria…) — type these in'),
        h('dl', { class: 'kv' },
          h('dt', {}, 'Server / domain'), h('dd', { class: 'mono' }, r.port === 5060 ? r.server : `${r.server}:${r.port}`),
          h('dt', {}, 'Username'), h('dd', { class: 'mono' }, r.username),
          h('dt', {}, 'Password'), h('dd', {}, pw, ' ', h('button', { class: 'btn small', type: 'button', onclick: async () => {
            const s = (await api('POST', `/extensions/${ext.id}/reveal`)).secret;
            pw.textContent = s;
            copy(s, 'Password copied');
          } }, 'Show & copy')),
          h('dt', {}, 'Transport'), h('dd', { class: 'mono' }, r.transport.toUpperCase()))));
  }) }, icon('qr'), 'Make QR code');

  await modal(`Phone app for ${ext.name}`, h('div', {},
    h('p', {}, 'Use an iPhone (or Android) as extension ', h('b', {}, ext.number), '. Scan a code once and it’s set up — no typing passwords.'),
    h('div', { class: 'two' }, h('div', { class: 'field' }, h('label', {}, 'Address the app connects to'), host, dl,
      h('div', { class: 'hint' }, 'Your PBX’s address on home Wi-Fi. Away from home, use a VPN (WireGuard or Tailscale) and its address.')),
      h('div', { class: 'field' }, h('label', {}, 'Transport'), tr)),
    h('div', { class: 'row mb' }, make), out,
    h('p', { class: 'muted small-text mt' }, 'iPhones pause apps in the background, so Linphone rings most reliably while it’s open or recently used. The QR code only works on your home network and only once.')),
    { saveLabel: 'Done', onSave: () => true, cancelLabel: 'Close' });
  clearInterval(timer);
}
