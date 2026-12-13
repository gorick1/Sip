// Messages: texts to and from the house numbers, as conversations.
import { h, clear, api, attempt, icon, fmtTime, prettyNumber, modal, form, toast } from './ui.js';

const STATUS = { sending: 'Sending', sent: 'Sent', delivered: 'Delivered', failed: 'Didn’t send', refused: 'Not sent', received: '' };
const who = (c) => c.name || prettyNumber(c.other);

export async function messagesPage(c, { header, route }) {
  const asked = new URLSearchParams(location.hash.split('?')[1] || '').get('conv');
  const [tx, exts] = await Promise.all([api('GET', '/texting?status=0'), api('GET', '/extensions')]);
  const people = exts.filter((e) => e.cell && e.texts_agreed && !e.texts_stopped);
  const newText = h('button', { class: 'btn primary', type: 'button', disabled: !tx.enabled, onclick: () => newTextSheet(tx, people, route) }, icon('plus'), 'New text');
  if (asked) return threadView(c, asked, tx, header);
  header(c, 'Messages', 'Texts to and from your house numbers.', newText);
  const convs = await api('GET', '/messages');
  if (!tx.enabled) {
    c.append(h('div', { class: 'card empty', id: 'texting-off' }, h('span', { class: 'empty-ic' }, icon('chat')),
      h('div', {}, 'Texting is off. Set it up under ', h('a', { href: '#/connections' }, 'Connections'), '.')));
  }
  if (!convs.length) {
    if (tx.enabled) c.append(h('div', { class: 'card empty' }, h('span', { class: 'empty-ic' }, icon('chat')), h('div', {}, 'No texts yet. Texts to your house number show up here.')));
    return;
  }
  c.append(h('ul', { class: 'convs', id: 'conv-list' }, convs.map((v) =>
    h('li', {}, h('a', { class: 'conv' + (v.unread ? ' unread' : ''), href: '#/messages?conv=' + encodeURIComponent(v.conv) },
      h('span', { class: 'conv-dot', 'aria-label': v.unread ? 'Unread' : null }),
      h('span', { class: 'conv-text' },
        h('b', { class: 'conv-who' }, who(v)),
        h('span', { class: 'conv-last' }, (v.last_dir === 'out' ? 'You: ' : '') + v.last_text)),
      h('span', { class: 'conv-when muted small-text' }, fmtTime(v.last_at)))))));
}

async function threadView(c, conv, tx, header) {
  let t = await api('GET', '/messages/' + encodeURIComponent(conv));
  c.append(h('a', { class: 'backlink', href: '#/messages' }, icon('chevron'), 'Messages'));
  header(c, t.name || prettyNumber(t.other), ['With ', prettyNumber(t.other), ' on ', prettyNumber(t.house)]);
  const list = h('ul', { class: 'thread', id: 'thread', 'aria-live': 'polite' });
  const bottom = h('div', { class: 'thread-end' });
  const draw = () => {
    list.replaceChildren(...t.messages.map((m) => h('li', { class: 'bubble ' + m.dir + (m.status === 'failed' || m.status === 'refused' ? ' bad' : '') },
      h('div', { class: 'bubble-text' }, m.text),
      h('div', { class: 'bubble-meta muted small-text' }, fmtTime(m.at), STATUS[m.status] ? ' · ' + STATUS[m.status] : ''))));
  };
  draw();
  const box = h('textarea', { id: 'reply-text', 'aria-label': 'Your reply', maxlength: '1600', rows: '3', placeholder: 'Write a reply' });
  const send = h('button', { class: 'btn primary', type: 'submit' }, 'Send');
  const reload = async () => { t = await api('GET', '/messages/' + encodeURIComponent(conv)); draw(); };
  const composer = t.can_reply
    ? h('form', { class: 'reply', onsubmit: async (e) => {
      e.preventDefault();
      const text = box.value.trim();
      if (!text) return;
      send.disabled = true;
      try { await attempt(() => api('POST', `/messages/${encodeURIComponent(conv)}/reply`, { text })); box.value = ''; }
      catch { /* the message is shown by attempt */ }
      send.disabled = false;
      await reload();
    } }, box, send)
    : h('div', { class: 'card muted', id: 'reply-note' }, t.reply_note || 'You can’t reply to this one.');
  c.append(list, bottom, composer);
  // New texts and delivery news show up without a reload.
  const timer = setInterval(() => { if (!list.isConnected) clearInterval(timer); else reload().catch(() => {}); }, 8000);
}

async function newTextSheet(tx, people, route) {
  if (!people.length) {
    await modal('New text', h('p', {}, 'Nobody has agreed to texts yet. Open a person in ', h('a', { href: '#/extensions' }, 'People & rooms'), ', add their cell phone and tick Agreed to texts.'));
    return;
  }
  const f = form([
    { key: 'person', label: 'To', type: 'select', options: people.map((p) => [p.id, p.name]) },
    ...(tx.numbers.length > 1 ? [{ key: 'from', label: 'From', type: 'select', options: tx.numbers.map((n) => [n.number, (n.name ? n.name + ' · ' : '') + prettyNumber(n.number)]) }] : []),
    { key: 'text', label: 'Text', type: 'custom', render: () => {
      const i = h('textarea', { id: 'new-text', 'aria-label': 'Text', maxlength: '1600', rows: '4' });
      return { el: h('div', { class: 'field' }, h('label', { for: 'new-text' }, 'Text'), i), get: () => i.value.trim() };
    } },
  ], { from: tx.numbers[0]?.number });
  const ok = await modal('New text', f.el, { saveLabel: 'Send', onSave: () => {
    const v = f.values();
    return api('POST', '/messages/new', { person: v.person, from: v.from || tx.numbers[0].number, text: v.text });
  } });
  if (ok) { toast('Sent'); route(); }
}
