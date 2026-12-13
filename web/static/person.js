// One person or room: their phone, its buttons and sound, voicemail, cell
// phone and calls, on one page.
import { h, api, toast, attempt, modal, confirmBox, icon, form, table, fmtTime, rowMenu, drawer, prettyNumber } from './ui.js';
import { roomKey, roomState, everySecond } from './house.js';
import { liveCalls, callCols } from './calls.js';
import { followMeSheet, setFollowMe, phoneAppSheet } from './people.js';
import { settingsPanel, settingDefs, phoneName } from './phonesettings.js';
import { messageList } from './voicemail.js';
import { alertsBody } from './alerts.js';

const BRAND = { yealink: 'Yealink', grandstream: 'Grandstream', poly: 'Poly', generic: 'Other' };

const section = (id, title, ...body) => h('section', { class: 'psec', id, 'aria-labelledby': id + '-h' }, h('h2', { id: id + '-h' }, title), h('div', { class: 'psec-body' }, body));

function switchRow(id, label, hint, on, change) {
  const sw = h('input', { type: 'checkbox', class: 'switch', role: 'switch', id, checked: on });
  sw.onchange = async () => {
    sw.disabled = true;
    try { await change(sw.checked); } catch (e) { sw.checked = !sw.checked; toast(e.message, true); } finally { sw.disabled = false; }
  };
  return h('div', { class: 'switchrow' }, h('label', { for: id }, h('div', { class: 'lbl' }, label), hint ? h('div', { class: 'hint' }, hint) : null), sw);
}

export async function personPage(c, ctx) {
  const { L, lookups, route, editPerson, editPhone, keysField, keyText } = ctx;
  const id = location.hash.split('?')[0].split('/')[2] || '';
  await lookups('extensions', 'keyprofiles', 'pagegroups', 'haactions', 'featurecodes', 'moh');
  const back = h('a', { class: 'backlink', href: '#/extensions' }, icon('chevron'), 'People & rooms');
  const e = L.extensions.find((x) => x.id === id);
  if (!e) { c.append(back, h('h1', {}, 'Not found'), h('p', { class: 'muted' }, 'This person or room was deleted.')); return; }
  const [s, defs, phones, profiles, pics, follow, boxes, msgs, calls] = await Promise.all([api('GET', '/status'), settingDefs(), api('GET', '/phones'), api('GET', '/settingprofiles'), api('GET', '/pictures'),
    api('GET', '/followme'), api('GET', '/mailboxes'), e.voicemail ? api('GET', '/voicemail') : [], api('GET', `/calls?ext=${encodeURIComponent(e.number)}&limit=5`).catch(() => ({ calls: [], total: 0 }))]);
  document.title = `${e.name} · SipDeck`;
  const put = async (change) => { const { id: _id, ...rest } = e; await api('PUT', '/extensions/' + e.id, { ...rest, ...change }); };

  const key = roomKey(e, { link: false });
  key.el.classList.add('big');
  let st = s, live = null;
  const paint = () => key.set(roomState(e, st, live));
  paint();
  everySecond(key.el, key.tick);
  const onStatus = (ev) => { if (!key.el.isConnected) { window.removeEventListener('sipdeck:status', onStatus); return; } st = ev.detail; paint(); };
  window.addEventListener('sipdeck:status', onStatus);
  c.append(back, h('div', { class: 'person-head' }, h('div', { class: 'deck' }, key.el),
    h('div', { class: 'row' }, h('button', { class: 'btn', type: 'button', onclick: async () => { if (await editPerson(e)) route(); } }, icon('pencil'), 'Edit'),
      rowMenu(e.name, [['Set up iPhone app', () => phoneAppSheet(e, { route })], ['Delete', async () => {
        if (!await confirmBox(`Delete “${e.name}”? Their number stops working.`)) return;
        await attempt(() => api('DELETE', '/extensions/' + e.id), 'Deleted'); location.hash = '#/extensions';
      }, true]]))));
  liveCalls(c, { exts: L.extensions, only: e.number, quiet: true, onLive: (r) => { live = r; paint(); } });

  // ---------- phone ----------
  const mine = (phones || []).filter((p) => p.extension_id === e.id);
  const phone = (p) => {
    const layout = L.keyprofiles.find((k) => k.id === p.key_profile_id);
    const keys = p.key_overrides?.length ? p.key_overrides : layout?.keys || [];
    const panel = h('div');
    settingsPanel(panel, [p], { defs, profiles: profiles || [], pics: pics || [], ctx, head: false });
    const look = drawer('Ring, screen and picture', null, panel);
    look.classList.add('phone-look');
    return h('div', { class: 'pphone' },
      h('div', { class: 'pline' }, h('div', { class: 'grow' }, h('b', {}, phoneName(p)), h('div', { class: 'muted small-text' }, [`${BRAND[p.vendor] || p.vendor} ${p.model || ''}`.trim(), p.last_provisioned ? `updated ${fmtTime(p.last_provisioned).replace(/^(Today|Yesterday)/, (x) => x.toLowerCase())}` : 'restart it to pick up its setup'].join(', '))),
        h('button', { class: 'btn small', type: 'button', onclick: () => editPhone(p) }, 'Edit phone'),
        rowMenu(phoneName(p), [['Update now', () => attempt(() => api('POST', `/phones/${p.id}/resync`), 'The phone is updating').catch(() => {})]])),
      h('div', { class: 'pline' }, h('div', { class: 'grow' }, h('div', { class: 'lbl' }, 'Buttons'),
        keys.length ? h('ol', { class: 'minikeys' }, keys.slice(0, 12).map((k) => h('li', {}, keyText(k))), keys.length > 12 ? h('li', { class: 'muted' }, `${keys.length - 12} more`) : null)
          : h('div', { class: 'muted small-text' }, 'None yet. Add one-touch buttons for people you call a lot.')),
      h('button', { class: 'btn small', type: 'button', 'aria-label': `Change the buttons on ${phoneName(p)}`, onclick: () => editButtons(p) }, keys.length ? 'Change' : 'Add buttons')),
      look);
  };
  async function editButtons(p) {
    const f = form([{ key: 'key_profile_id', label: 'Shared layout', type: 'select', blank: 'None', options: () => L.keyprofiles.map((k) => [k.id, k.name]), hint: 'Used when this phone has no buttons of its own below.' },
      keysField('Buttons just for this phone', 'key_overrides', '“Call + busy light” shows when that person is on a call.', p)], { key_profile_id: p.key_profile_id, key_overrides: p.key_overrides || [] });
    if (await modal(`Buttons on ${phoneName(p)}`, f.el, { wide: true, onSave: () => { const { id: pid, ...rest } = p; return api('PUT', '/phones/' + pid, { ...rest, ...f.values() }); } })) {
      await api('POST', `/phones/${p.id}/resync`).catch(() => {});
      toast('Saved'); route();
    }
  }
  const page = h('div', { class: 'psecs' });
  c.append(page);
  page.append(section('p-phone', mine.length > 1 ? 'Phones' : 'Phone', mine.length ? mine.map(phone)
    : [h('p', { class: 'muted' }, 'No desk phone yet. Add one, or use an iPhone as this phone.'),
      h('div', { class: 'row' }, h('a', { class: 'btn small', href: '#/phones' }, 'Add a desk phone'), h('button', { class: 'btn small', type: 'button', onclick: () => phoneAppSheet(e, { route }) }, 'Set up iPhone app'))]));

  // ---------- voicemail ----------
  const own = (msgs || []).filter((m) => m.mailbox === e.number);
  const shared = e.voicemail && (boxes || []).find((m) => m.id === e.mailbox_id);
  page.append(section('p-vm', 'Voicemail',
    switchRow('p-vm-on', 'Take messages', e.voicemail ? (shared ? `Messages go to ${shared.name} (${shared.number})` : e.email ? `Also e-mailed to ${e.email}` : 'When nobody answers, or the phone is busy') : 'Callers hear ringing, then the call ends', e.voicemail, async (on) => { await put({ voicemail: on }); toast('Saved. Press Apply changes.'); route(); }),
    shared ? [own.length ? messageList(own.slice(0, 3), { showBox: false, onChange: route }) : null, h('a', { href: '#/voicemail?box=' + shared.number }, `See messages for ${shared.name}`)] : e.voicemail ? (own.length ? [messageList(own.slice(0, 3), { showBox: false, onChange: route }), own.length > 3 ? h('a', { href: '#/voicemail?box=' + e.number }, `See all ${own.length} messages`) : null] : h('p', { class: 'muted small-text' }, 'No messages.')) : null));

  // ---------- cell ----------
  const fm = (follow || []).find((x) => x.extension_id === e.id);
  if (fm) {
    fm.config.numbers = fm.config.numbers || [];
    const has = fm.config.numbers.length > 0;
    const edit = h('button', { class: 'btn small', type: 'button', onclick: async () => { if (await followMeSheet(fm)) route(); } }, has ? 'Edit' : 'Set up');
    const how = has ? `${fm.config.numbers.map(prettyNumber).join(', ')}, ${fm.config.mode === 'together' ? 'at the same time' : `after ${fm.config.desk_seconds} seconds`}` : 'Calls also ring a cell phone, so you can answer away from home.';
    page.append(section('p-cell', 'Ring my cell too',
      has && fm.on !== null ? [switchRow('p-cell-on', 'Ring the cell', how, fm.on, async (on) => { await setFollowMe(fm, on); }), h('div', {}, edit)]
        : h('div', { class: 'pline' }, h('div', { class: 'grow muted' }, how), edit),
      (fm.unroutable || []).length ? h('div', { class: 'note warn' }, `Your phones can’t call ${fm.unroutable.map(prettyNumber).join(', ')} yet. Fix the number, or allow it in Where calls go, under Going out.`) : null));
  }

  // ---------- alerts ----------
  page.append(section('p-alerts', 'Alerts', alertsBody(e)));

  // ---------- calls ----------
  page.append(section('p-calls', 'Calls',
    switchRow('p-out', 'Can call outside numbers', 'Off means house phones only, and no 911.', e.outbound, async (on) => {
      if (!on && !await confirmBox(`${e.name} won’t be able to call anyone outside the house, including 911.`, 'Turn off')) { route(); return; }
      await put({ outbound: on }); toast('Saved. Press Apply changes.'); route();
    }),
    calls.calls.length ? [table(callCols(true), calls.calls, '', { class: 'calls compact flat' }), calls.total > 5 ? h('a', { href: '#/calls?ext=' + e.number }, `See all ${calls.total} calls`) : null] : h('p', { class: 'muted small-text' }, 'No calls yet.')));
}
