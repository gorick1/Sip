// A person's alerts: which events tell them, how, and when to stay quiet.
import { h, api, toast, attempt } from './ui.js';

const KINDS = [
  ['missed_call', 'Missed calls'],
  ['voicemail', 'New voicemail'],
  ['emergency', '911 calls'],
  ['ai_missed', 'AI couldn’t answer'],
  ['offline', 'A line or phone goes offline'],
  ['doorbell', 'Doorbell'],
  ['assistant', 'Messages from AI assistants'],
];
const CHANNELS = [['text', 'Text'], ['email', 'E-mail'], ['ha', 'Home Assistant'], ['webhook', 'Webhook']];

// The Alerts block for the person page. e is the person; section() wraps it.
export function alertsBody(e) {
  const saved = e.alerts || {};
  const rules = Object.fromEntries((saved.rules || []).map((r) => [r.kind, r.via || []]));
  const boxes = {};
  const ha = h('input', { type: 'text', id: 'p-alerts-ha', placeholder: 'notify.mobile_app_phone', value: saved.ha_notify || '', autocomplete: 'off', spellcheck: 'false' });

  const why = {
    text: !e.cell || !e.texts_agreed ? 'Needs a cell number and agreement' : '',
    email: !e.email ? 'Needs an e-mail address' : '',
    ha: () => (ha.value.trim() ? '' : 'Needs a Home Assistant notification name'),
    webhook: '',
  };
  const reason = (ch) => (typeof why[ch] === 'function' ? why[ch]() : why[ch]);
  const notes = h('ul', { class: 'alerts-why muted small-text', id: 'p-alerts-why' });
  const refresh = () => {
    notes.replaceChildren();
    for (const [ch, name] of CHANNELS) {
      const r = reason(ch);
      for (const [kind, cb] of Object.entries(boxes)) {
        if (!cb[ch]) continue;
        cb[ch].disabled = !!r;
        cb[ch].closest('td').classList.toggle('off', !!r);
        if (r && ch !== 'text') cb[ch].checked = false; // can't be sent without the setup
        if (r && ch === 'text' && !e.cell) cb[ch].checked = false;
      }
      if (r) notes.append(h('li', {}, `${name}: ${r}`));
    }
  };
  ha.addEventListener('input', refresh);

  const rows = KINDS.map(([kind, label]) => {
    const cells = {};
    boxes[kind] = cells;
    const tds = CHANNELS.map(([ch, name]) => {
      const cb = h('input', { type: 'checkbox', id: `p-alert-${kind}-${ch}`, 'aria-label': `${label}: ${name}`, checked: (rules[kind] || []).includes(ch) });
      cells[ch] = cb;
      return h('td', { class: 'tick' }, cb);
    });
    return h('tr', {}, h('th', { scope: 'row' }, label,
      kind === 'emergency' ? h('div', { class: 'hint', id: 'p-alerts-911' }, '911 alerts always come through, even in quiet hours.') : null), tds);
  });
  refresh();

  const quietOn = h('input', { type: 'checkbox', id: 'p-quiet-on', checked: !!saved.quiet_on });
  const from = h('input', { type: 'time', id: 'p-quiet-from', value: saved.quiet_from || '22:00', 'aria-label': 'Quiet hours from' });
  const to = h('input', { type: 'time', id: 'p-quiet-to', value: saved.quiet_to || '07:00', 'aria-label': 'Quiet hours to' });
  const sync = () => { from.disabled = to.disabled = !quietOn.checked; };
  quietOn.addEventListener('change', sync);
  sync();

  const read = () => ({
    ha_notify: ha.value.trim(),
    quiet_on: quietOn.checked, quiet_from: from.value, quiet_to: to.value,
    rules: KINDS.map(([kind]) => ({ kind, via: CHANNELS.map(([ch]) => ch).filter((ch) => boxes[kind][ch].checked) })).filter((r) => r.via.length),
  });
  const save = async () => { const a = read(); await api('PUT', `/extensions/${e.id}/alerts`, a); e.alerts = a; };

  const results = h('ul', { class: 'alerts-results', id: 'p-alerts-results', 'aria-live': 'polite' });
  const saveBtn = h('button', { class: 'btn primary', type: 'button', id: 'p-alerts-save', onclick: async () => { await attempt(save, 'Saved').catch(() => {}); } }, 'Save alerts');
  const testBtn = h('button', { class: 'btn', type: 'button', id: 'p-alerts-test', onclick: async () => {
    testBtn.disabled = true;
    results.replaceChildren();
    try {
      await save();
      const r = await api('POST', `/extensions/${e.id}/alerts/test`);
      for (const line of r.results || []) results.append(h('li', {}, line));
    } catch (err) { toast(err.message, true); } finally { testBtn.disabled = false; }
  } }, 'Send a test alert');

  return [
    h('p', { class: 'muted small-text' }, `Choose what tells ${e.name}, and how.`),
    h('div', { class: 'field' }, h('label', { for: 'p-alerts-ha' }, 'Home Assistant notification'), ha),
    h('table', { class: 'alerts-grid', id: 'p-alerts-grid' },
      h('thead', {}, h('tr', {}, h('th', {}, h('span', { class: 'sr-only' }, 'Alert')), CHANNELS.map(([, name]) => h('th', { scope: 'col' }, name)))),
      h('tbody', {}, rows)),
    notes,
    h('div', { class: 'alerts-quiet' }, h('label', { class: 'check', for: 'p-quiet-on' }, quietOn, 'Quiet hours'),
      h('label', { for: 'p-quiet-from' }, 'From'), from, h('label', { for: 'p-quiet-to' }, 'To'), to),
    h('div', { class: 'hint' }, 'Alerts in quiet hours are skipped, not saved for later.'),
    h('div', { class: 'row' }, saveBtn, testBtn),
    results,
  ];
}
