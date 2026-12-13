// Call history and live calls (hang up / transfer from the browser).
import { h, clear, api, toast, attempt, modal, confirmBox, pill, table, icon, fmtTime, fmtSecs, rowMenu, prettyNumber } from './ui.js';

const quiet = (pr) => pr.catch(() => null);
const DIR = { in: 'Incoming', out: 'Outgoing', internal: 'Internal', door: 'Doorbell' };
const RESULT = { answered: ['Answered', 'ok'], missed: ['Missed', 'warn'], voicemail: ['Voicemail', 'accent'], busy: ['Busy', ''], failed: ['Failed', 'warn'] };

const fmtDur = (s) => s >= 3600 ? `${Math.floor(s / 3600)}:${fmtSecs(s % 3600).padStart(5, '0')}` : fmtSecs(s);
const who = (num, label, name) => {
  if (label) return [h('b', {}, label), ' ', h('span', { class: 'muted' }, prettyNumber(num))];
  if (name && name !== num) return [h('b', {}, name), ' ', h('span', { class: 'muted' }, prettyNumber(num))];
  return [h('b', {}, prettyNumber(num) || 'Unknown')];
};

export function callFrom(r) { return r.direction === 'door' ? [h('b', {}, 'Doorbell')] : who(r.from, r.from_label, r.from_name); }
export function callTo(r) {
  if (r.transferred) return [h('span', { class: 'muted' }, 'Transferred to '), ...who(r.to, r.to_label)];
  if (r.answered_by && r.answered_by !== r.to) return [...who(r.answered_by, r.answered_by_label), r.to && r.direction !== 'door' ? h('span', { class: 'muted' }, ` (dialed ${prettyNumber(r.to)})`) : null];
  return r.to ? who(r.to, r.to_label) : [h('span', { class: 'muted' }, '—')];
}
export function resultPill(r) { const [t, k] = RESULT[r.disposition] || [r.disposition, '']; return pill(t, k); }

export function callCols(short) {
  return [
    { label: 'When', class: 'c-when', get: (r) => fmtTime(r.start) },
    { label: 'Type', class: 'c-type', get: (r) => h('span', { class: 'dir dir-' + r.direction }, DIR[r.direction] || r.direction) },
    { label: 'From', class: 'c-from', get: callFrom },
    { label: 'To', class: 'c-to', get: callTo },
    { label: 'Result', class: 'c-res', get: resultPill },
    short ? null : { label: 'Talk', class: 'c-talk', get: (r) => r.talk ? fmtDur(r.talk) : h('span', { class: 'muted' }, '—') },
    short ? null : { label: 'Line', class: 'c-line', get: (r) => h('span', { class: 'muted' }, r.trunk_label || '') },
    short ? null : { label: 'Path', class: 'c-path', get: pathCell },
  ].filter(Boolean);
}

// "Show path" opens the Call flow map with the steps this call took lit up.
function pathCell(r) {
  if (!r.path?.length) return r.direction === 'in' ? h('span', { class: 'muted small-text', title: 'Calls from before SipDeck recorded paths have none' }, 'Not recorded') : '';
  return h('button', { class: 'btn small', type: 'button', onclick: (e) => {
    e.stopPropagation();
    sessionStorage.setItem('flowCall', JSON.stringify({ path: r.path, start: r.start, from: r.from_label || r.from_name || r.from, disposition: r.disposition,
      answered_by: r.answered_by_label || r.answered_by || '', talk: r.talk }));
    sessionStorage.removeItem('flowCam');
    location.hash = '#/flow';
  } }, icon('tree'), 'Show path');
}

// ---------------- history page ----------------
export async function callsPage(c, { header }) {
  const exts = (await api('GET', '/extensions').catch(() => [])) || [];
  const who = h('select', { 'aria-label': 'Person or room' }, h('option', { value: '' }, 'Everyone'), exts.map((e) => h('option', { value: e.number }, e.name)));
  const asked = new URLSearchParams(location.hash.split('?')[1] || '').get('ext'); // from a person's page
  if (exts.some((e) => e.number === asked)) who.value = asked;
  const q = h('input', { type: 'search', placeholder: 'Search numbers or names', 'aria-label': 'Search calls' });
  const dir = h('select', { 'aria-label': 'Call type' }, [['', 'All types'], ...Object.entries(DIR)].map(([v, l]) => h('option', { value: v }, l)));
  const res = h('select', { 'aria-label': 'Result' }, [['', 'All results'], ...Object.entries(RESULT).map(([k, v]) => [k, v[0]])].map(([v, l]) => h('option', { value: v }, l)));
  const when = h('select', { 'aria-label': 'Period' }, [['1', 'Today'], ['7', 'Last 7 days'], ['30', 'Last 30 days'], ['', 'All time']].map(([v, l]) => h('option', { value: v }, l)));
  when.value = who.value ? '' : '30';
  const exportLink = h('a', { class: 'btn', download: 'sipdeck-calls.csv' }, icon('share'), 'Export CSV');
  const menu = rowMenu('call history', [['Delete all calls…', async () => {
    if (!await confirmBox('Delete the whole call history? This cannot be undone.', 'Delete all')) return;
    if (await quiet(attempt(() => api('DELETE', '/calls'), 'Call history cleared').then(() => true))) load(false);
  }, true]]);
  header(c, 'Call history', 'Every call through SipDeck: who called, who answered, and how long you talked.', h('div', { class: 'row' }, exportLink, menu));
  const summary = h('p', { class: 'muted' });
  const body = h('div');
  const more = h('button', { class: 'btn', hidden: true, onclick: () => load(true) }, 'Show more');
  c.append(h('div', { class: 'card filters mb' }, q, who, dir, res, when), summary, body, h('div', { class: 'row mt' }, more));

  let rows = [], timer = 0;
  const params = (offset) => {
    const p = new URLSearchParams();
    if (q.value.trim()) p.set('q', q.value.trim());
    if (who.value) p.set('ext', who.value);
    if (dir.value) p.set('dir', dir.value);
    if (res.value) p.set('disp', res.value);
    if (when.value) {
      const d = new Date(); d.setHours(0, 0, 0, 0); d.setDate(d.getDate() - (+when.value - 1));
      p.set('since', d.toISOString().replace(/\.\d{3}Z$/, 'Z'));
    }
    p.set('limit', '100');
    if (offset) p.set('offset', String(offset));
    return p;
  };
  async function load(append) {
    const p = params(append ? rows.length : 0);
    const ex = new URLSearchParams(p); ex.delete('limit'); ex.delete('offset');
    exportLink.href = '/api/calls.csv?' + ex;
    let r;
    try { r = await api('GET', '/calls?' + p); } catch (e) { clear(body).append(h('div', { class: 'err' }, e.message)); return; }
    rows = append ? rows.concat(r.calls) : r.calls;
    summary.textContent = r.total === 1 ? '1 call' : `${r.total} calls`;
    clear(body).append(table(callCols(false), rows, 'No calls match. Calls show up here as soon as they end.', { class: 'calls', icon: 'phone' }));
    more.hidden = rows.length >= r.total;
  }
  q.oninput = () => { clearTimeout(timer); timer = setTimeout(() => load(false), 250); };
  for (const s of [who, dir, res, when]) s.onchange = () => load(false);
  await load(false);
}

// ---------------- live calls ----------------
function party(ch) {
  const name = ch.label || ch.name;
  return name && name !== ch.number ? `${name}, ${prettyNumber(ch.number)}` : (prettyNumber(ch.number) || ch.channel.replace(/^PJSIP\//, '').replace(/-[0-9a-f]+$/, ''));
}

function stateText(call) {
  if (call.channels.some((x) => x.bridged)) return ['Talking', ''];
  if (call.channels.some((x) => /ring/i.test(x.state))) return ['Ringing', 'accent'];
  const app = call.channels[0]?.app || '';
  if (/voicemail/i.test(app)) return ['In voicemail', ''];
  if (/audiosocket|agi/i.test(app)) return ['With SipDeck', ''];
  return [call.channels[0]?.state || 'Up', ''];
}

async function transferSheet(call, exts) {
  const sel = h('select', { id: 'xfer-who' }, call.channels.map((ch, i) => h('option', { value: ch.channel }, i === 0 ? `${party(ch)} — the caller` : party(ch))));
  const to = h('input', { id: 'xfer-to', type: 'text', inputmode: 'tel', placeholder: '102 or +15551234567', list: 'xfer-exts', autocomplete: 'off', required: true });
  const dl = h('datalist', { id: 'xfer-exts' }, exts.map((e) => h('option', { value: e.number }, e.name)));
  const body = h('div', { class: 'form' },
    h('div', { class: 'field' }, h('label', { for: 'xfer-who' }, 'Who to move'), sel, h('div', { class: 'hint' }, 'Everyone else on the call is hung up.')),
    h('div', { class: 'field' }, h('label', { for: 'xfer-to' }, 'Send them to'), to, dl, h('div', { class: 'hint' }, 'A person’s number, a ring group, a star code or an outside number.')));
  return modal('Transfer call', body, { saveLabel: 'Transfer', onSave: () => api('POST', '/live/transfer', { channel: sel.value, to: to.value.trim() }) });
}

// liveCalls draws the calls in progress into c and keeps them fresh while
// they are on screen. only: just this number's calls. quiet: draw nothing
// when there are none. onLive gets every answer, for lamps elsewhere.
export function liveCalls(c, { exts = [], only = '', quiet: silent = false, onLive } = {}) {
  const list = h('div', { class: 'livecalls' });
  c.append(list);
  let last = '', timer = 0, seen = false, clocks = [];
  async function refresh() {
    clearTimeout(timer);
    if (seen && !list.isConnected) return;
    seen = true;
    let r;
    try { r = await api('GET', '/live'); } catch { r = null; }
    if (r) {
      onLive?.(r);
      const shown = { ...r, calls: r.calls.filter((x) => !only || x.channels.some((ch) => ch.endpoint === only)) };
      // Redraw only when something other than the clock changed, so a button keeps its focus.
      const key = JSON.stringify(shown, (k, v) => (k === 'seconds' ? undefined : v));
      if (key !== last) { last = key; draw(shown); }
    }
    timer = setTimeout(() => { if (list.isConnected) refresh(); }, document.visibilityState === 'visible' ? 2000 : 10000);
  }
  function draw(r) {
    clear(list);
    clocks = [];
    if (silent && !r.calls.length) return;
    if (!r.connected) { list.append(h('p', { class: 'muted' }, 'Asterisk is offline, so live calls can’t be shown.')); return; }
    if (!r.calls.length) { list.append(h('p', { class: 'muted empty-live' }, 'No calls right now.')); return; }
    for (const call of r.calls) {
      const [st, kind] = stateText(call);
      const clock = h('span', { class: 'mono' }, fmtDur(call.seconds));
      clocks.push([clock, call.seconds, Date.now()]);
      const parties = call.channels.map((ch) => h('span', { class: 'party' }, party(ch)));
      const hang = h('button', { class: 'btn small danger', 'aria-label': 'Hang up', onclick: async () => {
        if (!await confirmBox(`Hang up the call with ${party(call.channels[0])}?`, 'Hang up')) return;
        if (await quiet(attempt(() => api('POST', '/live/hangup', { channel: call.channels[0].channel }), 'Hung up').then(() => true))) refresh();
      } }, icon('hangup'), 'Hang up');
      const xfer = h('button', { class: 'btn small', onclick: async () => { if (await transferSheet(call, exts)) { toast('Transferred'); refresh(); } } }, icon('forward'), 'Transfer');
      list.append(h('div', { class: 'card livecall' },
        h('div', { class: 'livehead' }, h('span', { class: 'dir dir-' + call.direction }, DIR[call.direction] || call.direction), pill(st, kind), clock),
        h('div', { class: 'parties' }, parties.flatMap((p, i) => i ? [h('span', { class: 'muted' }, ' ↔ '), p] : [p])),
        h('div', { class: 'row' }, xfer, hang)));
    }
  }
  const tick = setInterval(() => {
    if (seen && !list.isConnected) { clearInterval(tick); return; }
    for (const [el, s, t0] of clocks) el.textContent = fmtDur(s + Math.floor((Date.now() - t0) / 1000));
  }, 1000);
  refresh();
}
