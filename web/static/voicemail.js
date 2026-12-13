// Voicemail: everyone's messages in one list, newest first.
import { h, clear, api, attempt, confirmBox, icon, fmtTime, fmtSecs, rowMenu, prettyNumber, modal, form, table, toast } from './ui.js';
import { playButton } from './voice.js';
import { blockCaller } from './people.js';

// Things already listened to or dismissed in this browser. Phones keep their
// own count, so the light on a desk phone stays on until it's heard there.
const KEY = 'seen';
const load = () => { try { return JSON.parse(localStorage.getItem(KEY) || '[]'); } catch { return []; } };
const keyOf = (x) => (typeof x === 'string' ? x : `vm:${x.mailbox}:${x.time}:${x.duration}`);
export const wasSeen = (x) => load().includes(keyOf(x));
export const markSeen = (x) => { const k = keyOf(x); const l = load(); if (!l.includes(k)) localStorage.setItem(KEY, JSON.stringify([...l, k].slice(-300))); };
export const isNew = (m) => m.folder !== 'Old' && !wasSeen(m);
export const callerName = (m) => m.from || prettyNumber(m.number) || 'Someone';

export function messageList(msgs, { showBox = true, onChange }) {
  return h('ul', { class: 'msgs' }, msgs.map((m) => {
    const who = callerName(m);
    const li = h('li', { class: 'msg' + (isNew(m) ? ' new' : '') });
    const url = `/voicemail/${m.mailbox}/${m.folder}/${m.id}`;
    li.append(playButton(() => { markSeen(m); li.classList.remove('new'); return '/api' + url; }, `Play the message from ${who}`),
      h('div', { class: 'msg-text' },
        h('div', {}, h('b', {}, who), h('span', { class: 'msg-new' }, 'New'), showBox ? h('span', { class: 'muted' }, ' for ', m.box_name) : null),
        m.transcript ? h('p', { class: 'msg-said' }, m.transcript) : m.from && m.number ? h('div', { class: 'muted small-text' }, prettyNumber(m.number)) : null),
      h('div', { class: 'msg-when muted small-text' }, h('div', {}, fmtTime(m.time)), h('div', {}, fmtSecs(m.duration))),
      rowMenu(`the message from ${who}`, [
        /^\+?\d{7,}$/.test(m.number) ? ['Block this caller', () => blockCaller(m.number)] : null,
        ['Delete', async () => { if (await confirmBox(`Delete the message from ${who}?`)) { await attempt(() => api('DELETE', url), 'Deleted'); onChange(); } }, true]]));
    return li;
  }));
}

// First number from 300 that nothing else in the house uses.
async function freeNumber() {
  const lists = await Promise.all(['extensions', 'mailboxes', 'ringgroups', 'ivrs', 'pagegroups'].map((n) => api('GET', '/' + n).catch(() => [])));
  const used = new Set(lists.flat().map((x) => x.number));
  let n = 300;
  while (used.has(String(n))) n++;
  return String(n);
}

// Add a shared mailbox, or change one.
async function mailboxSheet(m) {
  const obj = m ? structuredClone(m) : { number: await freeNumber() };
  const f = form([
    { key: 'name', label: 'Name', placeholder: 'Family', half: true },
    { key: 'number', label: 'Number', half: true, hint: 'Dial it from a phone in the house to hear the messages.' },
    { key: 'pin', label: 'PIN', placeholder: 'Made for you if blank', half: true },
    { key: 'email', label: 'E-mail', type: 'email', placeholder: 'Optional', half: true, hint: 'Each new message is e-mailed here. Needs e-mail set up in Settings.' },
  ], obj);
  const saved = await modal(m ? `Edit ${m.name}` : 'New shared mailbox', f.el, { onSave: () => {
    const body = { ...obj, ...f.values() }; delete body.id;
    return m ? api('PUT', '/mailboxes/' + m.id, body) : api('POST', '/mailboxes', body);
  } });
  if (saved) toast('Saved. Press Apply changes.');
  return saved;
}

export async function voicemailPage(c, { header, route }) {
  const [msgs, exts, shared] = await Promise.all([api('GET', '/voicemail'), api('GET', '/extensions'), api('GET', '/mailboxes')]);
  // Someone who uses a shared box keeps their own box in the list only while old messages are left in it.
  const own = exts.filter((e) => e.voicemail && (!e.mailbox_id || msgs.some((m) => m.mailbox === e.number)));
  const boxes = [...own.map((e) => ({ number: e.number, name: e.name })), ...shared.map((m) => ({ number: m.number, name: m.name }))];
  header(c, 'Voicemail', ['Messages people left when nobody answered. From a phone, dial ', h('b', {}, '*97'), '.'],
    h('button', { class: 'btn', type: 'button', onclick: async () => { if (await mailboxSheet(null)) route(); } }, icon('plus'), 'Add a shared mailbox'));
  if (!boxes.length) { c.append(h('div', { class: 'card empty' }, 'Nobody has voicemail yet. Open someone in ', h('a', { href: '#/extensions' }, 'People & rooms'), ' to turn it on.')); return; }
  // #/voicemail?box=101 opens on one person.
  const asked = new URLSearchParams(location.hash.split('?')[1] || '').get('box');
  let box = boxes.some((b) => b.number === asked) ? asked : '';
  const bar = h('div', { class: 'filterbar', role: 'group', 'aria-label': 'Whose messages' });
  const list = h('div', { id: 'vm-list' });
  const draw = () => {
    const count = (n) => msgs.filter((m) => !n || m.mailbox === n).length;
    clear(bar).append(...[['', 'Everyone'], ...boxes.map((b) => [b.number, b.name])].map(([n, l]) =>
      h('button', { type: 'button', class: 'filter', 'aria-pressed': n === box ? 'true' : 'false', onclick: () => { box = n; history.replaceState(null, '', '#/voicemail' + (n ? '?box=' + n : '')); draw(); bar.querySelector('[aria-pressed=true]')?.focus(); } }, l, h('span', { class: 'count' }, String(count(n))))));
    const shown = msgs.filter((m) => !box || m.mailbox === box);
    clear(list).append(shown.length ? messageList(shown, { showBox: !box, onChange: route })
      : h('div', { class: 'card empty' }, h('span', { class: 'empty-ic' }, icon('voicemail')), h('div', {}, box ? `No messages for ${boxes.find((b) => b.number === box).name}.` : 'No messages. They show up here as soon as a caller leaves one.')));
  };
  draw();
  if (boxes.length > 1) c.append(bar);
  c.append(list);
  if (shared.length) {
    const edit = async (m) => { if (await mailboxSheet(m)) route(); };
    c.append(h('h2', { class: 'mt' }, 'Shared mailboxes'),
      table([{ label: 'Name', class: 'r-title', get: (m) => h('b', {}, m.name) }, { label: 'Number', class: 'r-side', get: (m) => m.number },
        { label: 'E-mail', class: 'r-sub', get: (m) => m.email || h('span', { class: 'muted' }, 'None') },
        { label: '', class: 'actions', get: (m) => [h('button', { class: 'btn small', type: 'button', onclick: () => edit(m) }, 'Edit'),
          rowMenu(m.name, [['Delete', async () => { if (await confirmBox(`Delete the shared mailbox “${m.name}”? Its messages are kept but won’t be shown.`)) { await attempt(() => api('DELETE', '/mailboxes/' + m.id), 'Deleted').then(route, () => {}); } }, true]])] }],
      shared, '', { class: 'rows' }));
  }
}
