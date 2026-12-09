// Activity log: who changed what, from where, and every sign-in.
import { h, clear, api, pill, table, icon, fmtTime } from './ui.js';

const KINDS = [['', 'Everything'], ['change', 'Changes'], ['signin', 'Sign-ins'], ['security', 'Security']];

export async function activityPage(c, { header }) {
  header(c, 'Activity log', 'Every change made in SipDeck and every sign-in, kept for a year.');
  const q = h('input', { type: 'search', id: 'act-q', placeholder: 'Search', 'aria-label': 'Search the activity log' });
  const who = h('select', { id: 'act-user', 'aria-label': 'Person' }, h('option', { value: '' }, 'Everyone'));
  const kind = h('select', { id: 'act-kind', 'aria-label': 'Type' }, KINDS.map(([v, l]) => h('option', { value: v }, l)));
  const failed = h('input', { type: 'checkbox', id: 'act-failed' });
  const csv = h('a', { class: 'btn', href: '/api/audit.csv', download: 'sipdeck-activity.csv' }, icon('share'), 'CSV');
  const list = h('div');
  const more = h('div', { class: 'row mt' });
  c.append(h('div', { class: 'filters row' }, q, who, kind, h('label', { class: 'check', for: 'act-failed' }, failed, 'Failed only'), csv), list, more);

  let entries = [];
  let usersLoaded = false;
  const params = (offset) => {
    const p = new URLSearchParams();
    if (q.value.trim()) p.set('q', q.value.trim());
    if (who.value) p.set('user', who.value);
    if (kind.value) p.set('kind', kind.value);
    if (failed.checked) p.set('failed', '1');
    p.set('limit', '100'); p.set('offset', String(offset));
    return p;
  };
  const load = async (append) => {
    const p = params(append ? entries.length : 0);
    const r = await api('GET', '/audit?' + p);
    entries = append ? entries.concat(r.entries) : r.entries;
    if (!usersLoaded) { usersLoaded = true; who.append(...r.users.map((u) => h('option', { value: u }, u))); }
    const cp = new URLSearchParams(p); cp.delete('limit'); cp.delete('offset');
    csv.href = '/api/audit.csv?' + cp;
    clear(list).append(table([
      { label: 'When', get: (e) => fmtTime(e.time) },
      { label: 'Who', get: (e) => e.user || h('span', { class: 'muted' }, '—') },
      { label: 'What', get: (e) => [e.action, e.target ? h('div', { class: 'muted small-text' }, e.target) : null] },
      { label: 'Result', get: (e) => e.ok ? pill('OK', 'ok') : [pill('Failed', 'bad'), e.detail ? h('div', { class: 'muted small-text clamp' }, e.detail) : null] },
      { label: 'From', get: (e) => e.ip ? h('code', {}, e.ip) : '' },
    ], entries, 'Nothing matches.'));
    clear(more);
    if (entries.length < r.total) more.append(h('button', { class: 'btn', type: 'button', onclick: () => load(true) }, `Show more (${r.total - entries.length} older)`));
  };
  let t;
  q.addEventListener('input', () => { clearTimeout(t); t = setTimeout(() => load(false), 250); });
  for (const el of [who, kind, failed]) el.addEventListener('change', () => load(false));
  await load(false);
}
