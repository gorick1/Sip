// Call flow: a tree of where every call goes — phone numbers, schedules,
// call menus and their submenus — that you can edit in place.
import { h, clear, api, toast, attempt, modal, confirmBox, pill, form, icon, tile } from './ui.js';
import { playButton } from './voice.js';

const DAYS = [['mon', 'M', 'Monday'], ['tue', 'T', 'Tuesday'], ['wed', 'W', 'Wednesday'], ['thu', 'T', 'Thursday'], ['fri', 'F', 'Friday'], ['sat', 'S', 'Saturday'], ['sun', 'S', 'Sunday']];
const KEYS = '1234567890*#'.split('');

// What each kind of destination looks like in the tree and the picker.
export const DEST_TYPES = [
  ['extension', 'Ring a phone', 'person', 'blue'],
  ['ringgroup', 'Ring a group', 'users', 'orange'],
  ['ivr', 'Call menu', 'tree', 'indigo'],
  ['timerule', 'Schedule', 'clock', 'teal'],
  ['voicemail', 'Voicemail', 'voicemail', 'cyan'],
  ['page', 'Page / intercom group', 'megaphone', 'orange'],
  ['trunk', 'Outside line / AI agent / Home Assistant', 'cloud', 'purple'],
  ['playback', 'Play a recording', 'play', 'pink'],
  ['moh', 'Hold music', 'music', 'red'],
  ['hangup', 'Hang up', 'hangup', 'gray'],
];
const META = Object.fromEntries(DEST_TYPES.map(([t, label, ic, color]) => [t, { label, ic, color }]));
META.wakeup = { label: 'Wake-up call menu', ic: 'alarm', color: 'orange' };

export function daysLabel(days) {
  const set = new Set(days);
  const on = DAYS.map(([d]) => set.has(d));
  if (on.every(Boolean)) return 'Every day';
  if (on.slice(0, 5).every(Boolean) && !on[5] && !on[6]) return 'Mon–Fri';
  if (!on.slice(0, 5).some(Boolean) && on[5] && on[6]) return 'Weekends';
  // Collapse runs: Mon–Wed, Fri
  const out = []; let i = 0;
  while (i < 7) {
    if (!on[i]) { i++; continue; }
    let j = i; while (j + 1 < 7 && on[j + 1]) j++;
    const a = DAYS[i][2].slice(0, 3); const b = DAYS[j][2].slice(0, 3);
    out.push(j - i >= 2 ? `${a}–${b}` : j > i ? `${a}, ${b}` : a);
    i = j + 1;
  }
  return out.join(', ');
}
const fmt12 = (hm) => { const [hh, mm] = hm.split(':').map(Number); const p = hh >= 12 ? 'pm' : 'am'; const h12 = hh % 12 || 12; return mm ? `${h12}:${String(mm).padStart(2, '0')}${p}` : `${h12}${p}`; };
export const rangeLabel = (r) => `${daysLabel(r.days)} ${fmt12(r.start)}–${fmt12(r.end)}`;

export async function flowPage(c, ctx) {
  const { header, route, mediaSelect } = ctx;
  const F = await api('GET', '/flow');
  const byId = (list, id) => F[list].find((x) => x.id === id);
  const ext = (id) => byId('extensions', id);
  const extLabel = (id) => { const e = ext(id); return e ? `${e.name} · ${e.number}` : 'missing phone'; };

  // ---------- saving ----------
  // After a change made from a node's detail sheet, reopen that sheet on
  // the refreshed map so you can see the result.
  let currentInspect = null;
  const save = async (fn, msg = 'Saved — press Apply changes') => {
    const reopen = currentInspect;
    try { await fn(); toast(msg); if (reopen) sessionStorage.setItem('flowReopen', reopen); route(); } catch (e) { toast(e.message, true); }
  };
  const strip = (o) => { const b = structuredClone(o); delete b.id; return b; };
  const putIVR = (m) => api('PUT', `/ivrs/${m.id}`, strip(m));
  const putRule = (t) => api('PUT', `/timerules/${t.id}`, strip(t));

  // ---------- destination picker ----------
  async function pickDest(title, current, { allowNone = false, noneLabel = 'Hang up' } = {}) {
    let type = current?.type || '';
    let target = current?.target || '';
    let number = current?.number || '';
    const list = h('div', { class: 'group pick-list' });
    const detail = h('div');
    const opts = (t) => ({
      extension: F.extensions.map((e) => [e.id, `${e.name} · ${e.number}`]),
      voicemail: F.extensions.filter((e) => e.extra).map((e) => [e.id, `${e.name} · ${e.number}`]),
      ringgroup: F.ringgroups.map((g) => [g.id, `${g.name} · ${g.number}`]),
      page: (F.pagegroups || []).map((g) => [g.id, `${g.name} · ${g.number}`]),
      ivr: F.ivrs.map((m) => [m.id, m.name]),
      timerule: F.timerules.map((r) => [r.id, r.name]),
      trunk: F.trunks.filter((t) => t.extra).map((t) => [t.id, t.name]),
      playback: F.media.map((m) => [m.id, m.name]),
      moh: F.moh.map((m) => [m.id, m.name]),
    }[t]);
    const draw = () => {
      clear(list);
      const rows = allowNone ? [['', noneLabel, 'hangup', 'gray'], ...DEST_TYPES.filter((d) => d[0] !== 'hangup')] : DEST_TYPES;
      for (const [t, label, ic, color] of rows) {
        list.append(h('button', { type: 'button', class: 'group-row link pick' + (t === type ? ' sel' : ''), 'aria-pressed': t === type ? 'true' : 'false', onclick: () => { type = t; target = ''; draw(); } },
          tile(ic, color), h('div', { class: 'gt' }, h('div', { class: 't' }, label)), t === type ? icon('check', 'tick') : null));
      }
      clear(detail);
      const o = opts(type);
      if (o) {
        if (!o.some((x) => x[0] === target)) target = o[0]?.[0] || '';
        const sel = h('select', { 'aria-label': 'Which one', onchange: () => { target = sel.value; } }, o.map(([v, l]) => h('option', { value: v }, l)));
        if (type === 'ivr' || type === 'timerule') sel.append(h('option', { value: '__new' }, type === 'ivr' ? '+ New call menu…' : '+ New schedule…'));
        sel.value = target || (o.length ? o[0][0] : '__new');
        target = sel.value;
        detail.append(h('div', { class: 'field' }, h('label', {}, 'Which one'), o.length || type === 'ivr' || type === 'timerule' ? sel : h('div', { class: 'muted' }, 'None set up yet.')));
      }
      if (type === 'trunk') {
        const n = h('input', { type: 'text', value: number, placeholder: 'Digits, e.g. 15551234567 or 100', oninput: () => { number = n.value.trim(); } });
        detail.append(h('div', { class: 'field' }, h('label', {}, 'Number to send'), n));
      }
    };
    draw();
    const ok = await modal(title, h('div', {}, list, detail), {
      onSave: async () => {
        if (!type) return { none: true };
        if (target === '__new') {
          const made = type === 'ivr' ? await editMenu(null) : await editRule(null);
          if (!made) throw new Error('Nothing created.');
          target = made.id;
        }
        if (opts(type) && !target) throw new Error('Pick which one.');
        return { type, target: opts(type) ? target : '', number: type === 'trunk' ? number : '' };
      },
    });
    if (!ok) return null;
    return ok.none ? { none: true } : ok;
  }

  // ---------- editors ----------
  async function editMenu(m) {
    const obj = m ? structuredClone(m) : { name: '', number: '', greeting: '', timeout: 5, repeats: 2, direct_dial: false, options: [] };
    const f = form([
      { key: 'name', label: 'Name', placeholder: 'Main menu' },
      mediaSelect('Greeting', 'greeting', 'prompt', 'Say the choices, e.g. “Press 1 for the kitchen, 2 for the office, or stay on the line.”', () => ({ name: obj.name || 'Menu' })),
      { key: 'timeout', label: 'Wait for a key (seconds)', type: 'number', min: 1, max: 30, half: true },
      { key: 'repeats', label: 'Play greeting up to (times)', type: 'number', min: 1, max: 5, half: true },
      { key: 'direct_dial', label: 'Callers can dial an extension number', type: 'checkbox', hint: 'Lets callers type 101 to reach the Kitchen. Keys that start an extension number wait 3 seconds for more digits.' },
      { key: 'number', label: 'Internal number (optional)', placeholder: 'e.g. 700 — dial it from a phone to try the menu' },
    ], obj);
    const saved = await modal(m ? `Edit ${m.name}` : 'New call menu', f.el, {
      onSave: () => {
        const body = { ...strip(obj), ...f.values() };
        return m ? api('PUT', `/ivrs/${m.id}`, body) : api('POST', '/ivrs', body);
      },
    });
    if (saved && !m) F.ivrs.push(saved);
    return saved;
  }

  function rangesEditor(ranges) {
    const rows = ranges.map((r) => ({ ...r, days: [...r.days] }));
    const box = h('div');
    const draw = () => {
      clear(box);
      rows.forEach((r, i) => {
        const days = h('div', { class: 'daypick', role: 'group', 'aria-label': 'Days' }, DAYS.map(([d, short, long]) =>
          h('button', { type: 'button', class: r.days.includes(d) ? 'on' : '', title: long, 'aria-label': long, 'aria-pressed': r.days.includes(d) ? 'true' : 'false',
            onclick: () => { r.days = r.days.includes(d) ? r.days.filter((x) => x !== d) : DAYS.map((x) => x[0]).filter((x) => x === d || r.days.includes(x)); draw(); } }, short)));
        const st = h('input', { type: 'time', value: r.start, 'aria-label': 'From', onchange: () => { r.start = st.value; } });
        const en = h('input', { type: 'time', value: r.end, 'aria-label': 'Until', onchange: () => { r.end = en.value; } });
        box.append(h('div', { class: 'range-row' }, days, h('div', { class: 'times' }, st, h('span', { class: 'muted' }, 'to'), en,
          h('button', { class: 'btn small danger', type: 'button', 'aria-label': 'Remove these hours', onclick: () => { rows.splice(i, 1); draw(); } }, '✕'))));
      });
      box.append(h('div', { class: 'row' },
        h('button', { class: 'btn small', type: 'button', onclick: () => { rows.push({ days: ['mon', 'tue', 'wed', 'thu', 'fri'], start: '09:00', end: '17:00' }); draw(); } }, icon('plus'), 'Weekdays 9–5'),
        h('button', { class: 'btn small', type: 'button', onclick: () => { rows.push({ days: ['sat', 'sun'], start: '10:00', end: '16:00' }); draw(); } }, icon('plus'), 'Weekends'),
        h('button', { class: 'btn small', type: 'button', onclick: () => { rows.push({ days: DAYS.map((d) => d[0]), start: '07:00', end: '22:00' }); draw(); } }, icon('plus'), 'Every day')));
    };
    draw();
    return { el: h('div', { class: 'field' }, h('label', {}, 'Open hours'), box, h('div', { class: 'hint' }, `Uses the server’s clock (now ${F.server_time}). For hours past midnight, add two rows.`)), get: () => rows };
  }

  async function editRule(t) {
    const obj = t ? structuredClone(t) : { name: '', ranges: [{ days: ['mon', 'tue', 'wed', 'thu', 'fri'], start: '09:00', end: '17:00' }], override: '' };
    const f = form([{ key: 'name', label: 'Name', placeholder: 'Office hours' }], obj);
    const re = rangesEditor(obj.ranges);
    const body = h('div', {}, f.el, re.el, t ? null : h('p', { class: 'hint' }, 'Both branches hang up until you choose where they go on the map.'));
    const saved = await modal(t ? `Edit ${t.name}` : 'New schedule', body, {
      onSave: () => {
        const b = { ...strip(obj), ...f.values(), ranges: re.get() };
        if (!t) { b.open = { type: 'hangup', target: '', number: '' }; b.closed = { type: 'hangup', target: '', number: '' }; }
        return t ? api('PUT', `/timerules/${t.id}`, b) : api('POST', '/timerules', b);
      },
    });
    if (saved && !t) F.timerules.push(saved);
    return saved;
  }

  async function editOption(m, i) {
    const o = i === null ? null : m.options[i];
    const used = new Set(m.options.map((x) => x.digit));
    const free = KEYS.filter((k) => !used.has(k) || (o && k === o.digit));
    const obj = o ? structuredClone(o) : { digit: free[0], label: '', dest: null };
    if (!o) {
      const d = await pickDest(`Press ${obj.digit}: send calls to…`, null);
      if (!d || d.none) return;
      obj.dest = d;
    }
    const f = form([
      { key: 'digit', label: 'Key', type: 'select', options: free.map((k) => [k, k]), half: true },
      { key: 'label', label: 'Label (shown here only)', placeholder: 'Kitchen', half: true },
    ], obj);
    const where = h('div', { class: 'muted' }, destText(obj.dest));
    const change = h('button', { class: 'btn small', type: 'button', onclick: async () => { const d = await pickDest('Send calls to…', obj.dest); if (d && !d.none) { obj.dest = d; where.textContent = destText(d); } } }, 'Change');
    const body = h('div', {}, f.el, h('div', { class: 'field' }, h('label', {}, 'Goes to'), h('div', { class: 'inline-field' }, where, change)),
      o ? h('button', { class: 'btn danger small mt', type: 'button', onclick: async () => { if (await confirmBox(`Remove key ${o.digit}?`, 'Remove')) ctrl.close('remove'); } }, 'Remove this key') : null);
    let ctrl;
    const ok = await modal(o ? `Key ${o.digit} in ${m.name}` : `New key in ${m.name}`, body, { onSave: async () => true, init: (c2) => { ctrl = c2; } });
    if (!ok) return;
    if (ok === 'remove') { const mm = structuredClone(m); mm.options.splice(i, 1); save(() => putIVR(mm), 'Key removed — press Apply changes'); return; }
    const v = f.values();
    if (!v.label) v.label = shortName(obj.dest);
    const mm = structuredClone(m);
    const opt = { digit: v.digit, label: v.label.slice(0, 24), dest: obj.dest };
    if (i === null) mm.options.push(opt); else mm.options[i] = opt;
    mm.options.sort((a, b) => KEYS.indexOf(a.digit) - KEYS.indexOf(b.digit));
    save(() => putIVR(mm));
  }

  async function newNumber() {
    const obj = { name: '', did: '' };
    const f = form([{ key: 'name', label: 'Name', placeholder: 'Main line', half: true }, { key: 'did', label: 'Phone number', placeholder: '+15551234567 or any', half: true, hint: '“any” catches calls to numbers that aren’t listed.' }], obj);
    const ok = await modal('Add a phone number', f.el, { saveLabel: 'Next', onSave: async () => f.values() });
    if (!ok) return;
    const d = await pickDest(`Calls to ${ok.did || 'this number'} go to…`, null);
    if (!d || d.none) return;
    save(() => api('POST', '/inbound', { ...ok, dest: d }));
  }

  // ---------- text ----------
  function shortName(d) {
    if (!d) return '';
    const n = { extension: () => ext(d.target)?.name, voicemail: () => 'Voicemail', ringgroup: () => byId('ringgroups', d.target)?.name, ivr: () => byId('ivrs', d.target)?.name,
      timerule: () => byId('timerules', d.target)?.name, page: () => byId('pagegroups', d.target)?.name, trunk: () => byId('trunks', d.target)?.name, playback: () => 'Recording', moh: () => 'Hold music', hangup: () => 'Hang up' }[d.type];
    return ((n && n()) || META[d.type]?.label || '').slice(0, 24);
  }
  function destText(d) {
    if (!d) return 'Hang up';
    switch (d.type) {
      case 'extension': return `Ring ${extLabel(d.target)}`;
      case 'voicemail': return `Voicemail for ${extLabel(d.target)}`;
      case 'ringgroup': { const g = byId('ringgroups', d.target); return g ? `Ring group ${g.name} · ${g.number}` : 'Missing ring group'; }
      case 'ivr': return `Menu: ${byId('ivrs', d.target)?.name || 'missing'}`;
      case 'timerule': return `Schedule: ${byId('timerules', d.target)?.name || 'missing'}`;
      case 'page': return `Page ${byId('pagegroups', d.target)?.name || 'missing group'}`;
      case 'trunk': return `${byId('trunks', d.target)?.name || 'Trunk'} → ${d.number}`;
      case 'playback': return `Play “${byId('media', d.target)?.name || 'missing'}”`;
      case 'moh': return `Hold music: ${byId('moh', d.target)?.name || 'missing'}`;
      default: return META[d.type]?.label || d.type;
    }
  }

  async function setOverride(t, v) {
    const before = await api('GET', '/status');
    const tt = structuredClone(t); tt.override = v;
    try {
      await putRule(tt);
      if (!before.dirty) { await api('POST', '/apply'); toast(v === '' ? `${t.name} follows its hours again` : `${t.name} is now ${v} — applied`); }
      else toast('Saved — press Apply changes to switch it (other changes are waiting too)');
      if (currentInspect) sessionStorage.setItem('flowReopen', currentInspect);
      route();
    } catch (e) { toast(e.message, true); }
  }

  // ---------- model ----------
  // Every number becomes a tree of nodes. A node knows how to describe
  // itself, which branches leave it, and how to change the branch that led
  // to it, so the map, the list and the detail sheet all share one model.
  let drawnInTree = new Set();
  const everDrawn = new Set();
  const nodesByKey = new Map();
  let uid = 0;

  function make(d, edge, change, path) {
    const n = { uid: 'n' + (uid++), d, edge, change, kids: [], type: d?.type || 'hangup' };
    const m = META[n.type] || META.hangup;
    Object.assign(n, { ic: m.ic, color: m.color });
    if (!d) { n.type = 'hangup'; n.title = 'Hang up'; n.sub = 'Call ends'; return n; }
    const key = d.type + ':' + d.target;
    const big = d.type === 'ivr' || d.type === 'timerule' || d.type === 'ringgroup';
    if (big && drawnInTree.has(key)) {
      n.ref = key; n.ic = 'back'; n.color = 'gray';
      n.title = shortName(d) || 'Missing';
      n.sub = path.has(key) ? 'Loops back' : 'Shown above';
      return n;
    }
    if (big) { drawnInTree.add(key); everDrawn.add(key); n.key = key; if (!nodesByKey.has(key)) nodesByKey.set(key, n); }
    const p = new Set(path); p.add(key);
    switch (d.type) {
      case 'extension': {
        const e = ext(d.target);
        if (!e) return Object.assign(n, { title: 'Missing phone', sub: 'Deleted', missing: true });
        return Object.assign(n, { title: e.name, sub: `Ext ${e.number}${e.extra ? ' · then voicemail' : ''}` });
      }
      case 'voicemail': { const e = ext(d.target); return Object.assign(n, { title: e ? `${e.name} voicemail` : 'Missing mailbox', sub: e ? `Box ${e.number}` : '', missing: !e }); }
      case 'ringgroup': {
        const g = byId('ringgroups', d.target);
        if (!g) return Object.assign(n, { title: 'Missing ring group', missing: true });
        Object.assign(n, { title: g.name, sub: `Group ${g.number} · ${g.members.length} phone${g.members.length === 1 ? '' : 's'}`, obj: g });
        n.kids = [make(g.failover, 'No answer', () => changeFailover(g), p)];
        return n;
      }
      case 'ivr': {
        const m = byId('ivrs', d.target);
        if (!m) return Object.assign(n, { title: 'Missing menu', missing: true });
        Object.assign(n, { title: m.name, sub: m.number ? `Menu · dial ${m.number}` : `Menu · ${m.options.length} key${m.options.length === 1 ? '' : 's'}`, obj: m });
        n.kids = m.options.map((o, i) => Object.assign(make(o.dest, o.label || shortName(o.dest), () => editOption(m, i), p), { digit: o.digit }));
        n.kids.push(make(m.fallback, 'No key', () => changeFallback(m), p));
        return n;
      }
      case 'timerule': {
        const t = byId('timerules', d.target);
        if (!t) return Object.assign(n, { title: 'Missing schedule', missing: true });
        const open = F.open_now[t.id];
        Object.assign(n, { title: t.name, sub: t.override ? (t.override === 'open' ? 'Forced open' : 'Forced closed') : open ? 'Open now' : 'Closed now', obj: t, status: open ? 'ok' : 'warn' });
        const a = make(t.open, 'Open', () => changeRule(t, 'open'), p); a.live = open;
        const b = make(t.closed, 'Closed', () => changeRule(t, 'closed'), p); b.live = !open;
        n.kids = [a, b];
        return n;
      }
      case 'trunk': { const t = byId('trunks', d.target); return Object.assign(n, { title: t ? t.name : 'Missing trunk', sub: `→ ${d.number}${t && !t.extra ? ' · off' : ''}`, missing: !t }); }
      case 'playback': { const md = byId('media', d.target); return Object.assign(n, { title: md ? md.name : 'Missing recording', sub: 'Plays, then hangs up', missing: !md }); }
      case 'moh': return Object.assign(n, { title: byId('moh', d.target)?.name || 'Hold music', sub: 'Hold music' });
      case 'wakeup': return Object.assign(n, { title: 'Wake-up menu', sub: 'Schedule a call' });
      case 'page': { const g = byId('pagegroups', d.target); return Object.assign(n, { title: g ? g.name : 'Missing page group', sub: g ? `Pages ${g.members.length} phone${g.members.length === 1 ? '' : 's'} · speakers` : '', missing: !g }); }
      default: return Object.assign(n, { type: 'hangup', title: 'Hang up', sub: 'Call ends' });
    }
  }

  const changeFailover = async (g) => {
    const nd = await pickDest(`If nobody answers ${g.name}…`, g.failover, { allowNone: true });
    if (nd) save(() => api('PUT', `/ringgroups/${g.id}`, { number: g.number, name: g.name, members: g.members, ring_seconds: g.ring_seconds, failover: nd.none ? null : nd }));
  };
  const changeFallback = async (m) => {
    const nd = await pickDest(`If the caller presses nothing in ${m.name}…`, m.fallback, { allowNone: true });
    if (nd) { const mm = structuredClone(m); mm.fallback = nd.none ? null : nd; save(() => putIVR(mm)); }
  };
  const changeRule = async (t, which) => {
    const nd = await pickDest(which === 'open' ? `${t.name}: during open hours…` : `${t.name}: outside open hours…`, t[which]);
    if (nd && !nd.none) { const tt = structuredClone(t); tt[which] = nd; save(() => putRule(tt)); }
  };

  // Roots: phone numbers, dial codes and anything not connected yet.
  const roots = [];
  const root = (o, d, change) => {
    drawnInTree = new Set();
    const r = { uid: 'n' + (uid++), root: true, type: 'root', ...o, kids: [make(d, '', change, new Set())] };
    roots.push(r);
    return r;
  };
  const anyRoute = F.inbound.find((r) => r.did === 'any');
  for (const r of [...F.inbound.filter((x) => x.did !== 'any'), ...(anyRoute ? [anyRoute] : [])]) {
    root({ ic: 'phone', color: 'green', title: r.did === 'any' ? 'Other numbers' : r.did, sub: r.name, inbound: r }, r.dest, async () => {
      const nd = await pickDest(`Calls to ${r.did === 'any' ? 'other numbers' : r.did} go to…`, r.dest);
      if (nd && !nd.none) save(() => api('PUT', `/inbound/${r.id}`, { name: r.name, did: r.did, dest: nd }));
    });
  }
  for (const m of F.ivrs.filter((x) => x.number)) root({ ic: 'hash', color: 'pink', title: `Dial ${m.number}`, sub: 'Internal' }, { type: 'ivr', target: m.id, number: '' }, null);
  for (const f of F.features) {
    root({ ic: 'hash', color: 'pink', title: `Dial ${f.code}`, sub: f.name }, f.dest, async () => {
      const nd = await pickDest(`Dialling ${f.code} goes to…`, f.dest);
      if (nd && !nd.none) save(() => api('PUT', `/featurecodes/${f.id}`, { code: f.code, name: f.name, enabled: true, dest: nd }));
    });
  }
  for (const m of F.ivrs.filter((x) => !everDrawn.has('ivr:' + x.id))) root({ ic: 'link', color: 'gray', title: 'Not connected', sub: m.name, loose: true }, { type: 'ivr', target: m.id, number: '' }, null);
  for (const t of F.timerules.filter((x) => !everDrawn.has('timerule:' + x.id))) root({ ic: 'link', color: 'gray', title: 'Not connected', sub: t.name, loose: true }, { type: 'timerule', target: t.id, number: '' }, null);

  // ---------- detail sheet ----------
  const row = (left, title, sub, ...right) => h('div', { class: 'group-row' }, left, h('div', { class: 'gt' }, h('div', { class: 't' }, title), sub ? h('div', { class: 'muted small-text' }, sub) : null), ...right);
  const btn = (label, fn, cls = '') => h('button', { class: 'btn small ' + cls, type: 'button', onclick: fn }, label);

  async function inspect(n) {
    if (n.ref) { const target = nodesByKey.get(n.ref); if (target) focusNode(target.uid); return; }
    let ctrl;
    const close = () => ctrl?.close(null);
    const after = (fn) => async () => { close(); currentInspect = n.key || null; try { await fn(); } finally { currentInspect = null; } };
    const body = h('div', { class: 'inspect' });
    const head = h('div', { class: 'inspect-head' }, h('span', { class: 'disc lg t-' + (n.missing ? 'red' : n.color) }, icon(n.missing ? 'hangup' : n.ic)),
      h('div', {}, h('div', { class: 'inspect-title' }, n.title), n.sub ? h('div', { class: 'muted' }, n.sub) : null));
    body.append(head);
    const groups = [];
    if (n.root && n.inbound) {
      groups.push(h('div', { class: 'group' }, row(tile('route', 'purple'), 'Goes to', destText(n.inbound.dest), btn('Change', after(n.kids[0].change)))));
      groups.push(h('div', { class: 'row mt' }, btn('Remove this number', after(async () => { if (await confirmBox(`Remove the number ${n.inbound.did}? Calls to it will be rejected.`, 'Remove')) save(() => api('DELETE', `/inbound/${n.inbound.id}`), 'Removed — press Apply changes'); }), 'danger')));
    } else if (n.type === 'ivr' && n.obj) {
      const m = n.obj;
      const greet = m.greeting ? byId('media', m.greeting) : null;
      groups.push(h('div', { class: 'group' },
        row(tile('wave', 'purple'), greet ? `Greeting: ${greet.name}` : 'No greeting yet', 'Callers hear this first', greet ? playButton(() => `/api/media/${greet.id}/audio`) : null),
        row(tile('clock', 'teal'), `Waits ${m.timeout}s for a key`, m.repeats > 1 ? `Repeats the greeting up to ${m.repeats} times` : 'Plays the greeting once'),
        m.direct_dial ? row(tile('person', 'blue'), 'Callers can dial extensions', 'e.g. 101 rings that phone') : null,
        m.number ? row(tile('hash', 'pink'), `Dial ${m.number} to try it`, 'From any phone in the house') : null));
      groups.push(h('div', { class: 'group-label' }, 'Keys'));
      groups.push(h('div', { class: 'group' },
        m.options.map((o, i) => row(h('kbd', { class: 'key big' }, o.digit), o.label || shortName(o.dest), destText(o.dest), btn('Change', after(() => editOption(m, i))))),
        row(tile('more', 'gray'), 'No key, or a wrong key', destText(m.fallback), btn('Change', after(() => changeFallback(m)))),
        m.options.length < 12 ? h('button', { class: 'group-row link', type: 'button', onclick: after(() => editOption(m, null)) }, tile('plus', 'blue'), h('div', { class: 'gt' }, h('div', { class: 't accent-text' }, 'Add a key'))) : null));
      groups.push(h('div', { class: 'row mt' }, btn('Edit menu', after(async () => { if (await editMenu(m)) { toast('Saved — press Apply changes'); route(); } })),
        btn('Delete menu', after(async () => { if (await confirmBox(`Delete the menu “${m.name}”? Anything that still sends calls here must be changed first.`)) save(() => api('DELETE', `/ivrs/${m.id}`), 'Deleted'); }), 'danger')));
    } else if (n.type === 'timerule' && n.obj) {
      const t = n.obj;
      const seg = h('div', { class: 'seg', role: 'group', 'aria-label': `${t.name} mode` }, [['', 'Follow hours'], ['open', 'Force open'], ['closed', 'Force closed']].map(([v, l]) =>
        h('button', { type: 'button', class: (t.override || '') === v ? 'active' : '', 'aria-pressed': (t.override || '') === v ? 'true' : 'false', onclick: after(() => setOverride(t, v)) }, l)));
      groups.push(h('div', { class: 'inspect-status' }, pill(F.open_now[t.id] ? 'Open now' : 'Closed now', F.open_now[t.id] ? 'ok' : 'warn'), h('span', { class: 'muted small-text' }, `Server time ${F.server_time}`)));
      groups.push(seg);
      groups.push(h('div', { class: 'group-label' }, 'Open hours'));
      groups.push(h('div', { class: 'group' }, t.ranges.length ? t.ranges.map((r) => row(tile('clock', 'teal'), rangeLabel(r), null)) : row(tile('clock', 'gray'), 'No open hours', 'Always uses the Closed branch unless forced open')));
      groups.push(h('div', { class: 'group-label' }, 'Where calls go'));
      groups.push(h('div', { class: 'group' },
        row(tile('check', 'green'), 'While open', destText(t.open), btn('Change', after(() => changeRule(t, 'open')))),
        row(tile('stop', 'orange'), 'While closed', destText(t.closed), btn('Change', after(() => changeRule(t, 'closed'))))));
      groups.push(h('div', { class: 'row mt' }, btn('Edit hours', after(async () => { if (await editRule(t)) { toast('Saved — press Apply changes'); route(); } })),
        btn('Delete schedule', after(async () => { if (await confirmBox(`Delete the schedule “${t.name}”?`)) save(() => api('DELETE', `/timerules/${t.id}`), 'Deleted'); }), 'danger')));
    } else if (n.type === 'ringgroup' && n.obj) {
      const g = n.obj;
      groups.push(h('div', { class: 'group' }, g.members.map((id) => row(tile('person', 'blue'), ext(id)?.name || 'Missing', ext(id) ? `Ext ${ext(id).number}` : '')),
        row(tile('clock', 'teal'), `Rings for ${g.ring_seconds}s`, 'All phones ring at once'),
        row(tile('more', 'gray'), 'If nobody answers', destText(g.failover), btn('Change', after(() => changeFailover(g))))));
      groups.push(h('div', { class: 'row mt' }, h('a', { class: 'btn small', href: '#/ringgroups' }, 'Edit ring group')));
    } else if (n.type === 'extension') {
      groups.push(h('div', { class: 'group' }, row(tile('clock', 'teal'), `Rings for ${F.ring_seconds}s`, ext(n.d.target)?.extra ? 'Then goes to voicemail' : 'Then hangs up')));
    } else if (n.type === 'playback') {
      groups.push(h('div', { class: 'group' }, row(tile('play', 'pink'), 'Listen', null, playButton(() => `/api/media/${n.d.target}/audio`))));
    }
    if (n.change && !n.root) {
      groups.unshift(h('div', { class: 'group' }, row(tile('route', 'purple'), n.edge ? `Branch: ${n.digit ? 'key ' + n.digit + ' · ' : ''}${n.edge}` : 'Calls arrive here', 'Send them somewhere else instead', btn('Change', after(n.change)))));
    }
    body.append(...groups);
    await modal(n.title, body, { cls: 'inspect-sheet', init: (c2) => { ctrl = c2; } });
  }

  // ---------- map ----------
  const NW = 128, NH = 82, GX = 14, LV = 140, ROOTGAP = 56;
  const collapsed = new Set(JSON.parse(localStorage.getItem('flowCollapsed') || '[]'));
  const isShut = (n) => n.kids.length && collapsed.has(n.key || n.uid);
  const visKids = (n) => (isShut(n) ? [] : n.kids);
  function measure(n) {
    const k = visKids(n);
    k.forEach(measure);
    n.w = k.length ? Math.max(NW, k.reduce((s, x) => s + x.w, 0) + GX * (k.length - 1)) : NW;
  }
  function place(n, x, y) {
    n.y = y; n.left = x;
    const k = visKids(n);
    if (!k.length) { n.x = x + n.w / 2; return; }
    const kw = k.reduce((s, c2) => s + c2.w, 0) + GX * (k.length - 1);
    let cx = x + (n.w - kw) / 2;
    for (const c2 of k) { place(c2, cx, y + LV); cx += c2.w + GX; }
    n.x = (k[0].x + k[k.length - 1].x) / 2;
  }

  const SVGNS = 'http://www.w3.org/2000/svg';
  const svgEl = (tag, attrs) => { const e = document.createElementNS(SVGNS, tag); for (const [k, v] of Object.entries(attrs)) e.setAttribute(k, String(v)); return e; };
  const byUid = new Map();
  let cam = JSON.parse(sessionStorage.getItem('flowCam') || 'null');
  let stage, svg, viewport, fitNow;

  function drawMap(host) {
    viewport = h('div', { class: 'flowmap', tabindex: '0', 'aria-label': 'Call flow map. Drag to move, pinch or Ctrl+scroll to zoom.' });
    stage = h('div', { class: 'stage' });
    svg = svgEl('svg', { class: 'wires', 'aria-hidden': 'true' });
    stage.append(svg);
    viewport.append(stage);
    host.append(viewport);
    layout();
    controls(host);
    sizeViewport();
    if (cam) apply(); else fit();
    const reopen = sessionStorage.getItem('flowReopen');
    if (reopen) { sessionStorage.removeItem('flowReopen'); const n = nodesByKey.get(reopen); if (n) setTimeout(() => inspect(n), 50); }
  }

  function layout() {
    clear(stage); stage.append(svg); while (svg.firstChild) svg.firstChild.remove();
    byUid.clear();
    let x = 0;
    for (const r of roots) { measure(r); place(r, x, 0); x += r.w + ROOTGAP; }
    const all = [];
    const walk = (n) => { all.push(n); byUid.set(n.uid, n); visKids(n).forEach(walk); };
    roots.forEach(walk);
    const maxX = Math.max(...all.map((n) => n.x), 0) + NW, maxY = Math.max(...all.map((n) => n.y), 0) + NH + 40;
    svg.setAttribute('width', maxX + 40); svg.setAttribute('height', maxY);
    stage.dataset.w = maxX; stage.dataset.h = maxY;
    for (const n of all) {
      stage.append(nodeEl(n));
      const k = visKids(n);
      if (n.kids.length) wires(n, k);
    }
  }

  function wires(n, k) {
    const sy = n.y + NH - 2, jy = n.y + NH + 16;
    const g = svgEl('g', {});
    if (k.length) {
      g.append(svgEl('path', { d: `M${n.x},${sy} V${jy}`, class: 'wire' }));
      for (const c2 of k) {
        const r = Math.min(10, Math.abs(c2.x - n.x) / 2);
        const dir = c2.x > n.x ? 1 : -1;
        const d = Math.abs(c2.x - n.x) < 1 ? `M${n.x},${jy} V${c2.y}` : `M${n.x},${jy} H${c2.x - dir * r} Q${c2.x},${jy} ${c2.x},${jy + r} V${c2.y}`;
        const cls = 'wire' + (c2.live === false ? ' idle' : c2.live ? ' live' : '') + (c2.missing ? ' bad' : '') + (c2.ref ? ' ref' : '');
        g.append(svgEl('path', { d, class: cls }));
        if (c2.edge) {
          const lab = h('div', { class: 'wire-label' + (c2.live ? ' live' : c2.live === false ? ' idle' : '') }, c2.digit ? h('kbd', { class: 'key' }, c2.digit) : null, h('span', {}, c2.edge));
          lab.style.left = (c2.x + 6) + 'px'; lab.style.top = (jy + 6) + 'px';
          stage.append(lab);
        }
      }
    }
    svg.append(g);
    // Junction dot: collapse / expand this branch.
    const shut = isShut(n);
    const dot = h('button', { class: 'junction' + (shut ? ' shut' : ''), type: 'button', 'aria-label': shut ? `Show ${n.kids.length} branches under ${n.title}` : `Hide branches under ${n.title}`,
      onclick: (e) => { e.stopPropagation(); const id = n.key || n.uid; if (collapsed.has(id)) collapsed.delete(id); else collapsed.add(id); localStorage.setItem('flowCollapsed', JSON.stringify([...collapsed])); layout(); } },
      shut ? String(n.kids.length) : '–');
    dot.style.left = n.x + 'px'; dot.style.top = (shut ? sy + 10 : jy) + 'px';
    stage.append(dot);
  }

  function nodeEl(n) {
    const color = n.missing ? 'red' : n.color;
    const el = h('button', { class: 'fnode' + (n.root ? ' root' : '') + (n.ref ? ' ref' : '') + (n.loose ? ' loose' : ''), type: 'button', id: n.uid,
      'aria-label': `${n.title}${n.sub ? ', ' + n.sub : ''}`, onclick: () => { if (!moved) inspect(n); } },
    h('span', { class: 'disc t-' + color }, icon(n.missing ? 'hangup' : n.ic), n.status ? h('span', { class: 'status s-' + n.status }) : null),
    h('span', { class: 'fn-title' + (n.root && /^[+\d]|^Dial /.test(n.title) ? ' mono' : '') }, n.title),
    n.sub ? h('span', { class: 'fn-sub' }, n.sub) : null);
    el.style.left = (n.x - NW / 2) + 'px'; el.style.top = n.y + 'px';
    return el;
  }

  // ---------- camera: drag to pan, pinch / ctrl-wheel to zoom ----------
  let moved = false;
  const clamp = (v, a, b) => Math.max(a, Math.min(b, v));
  function apply() {
    stage.style.transform = `translate(${cam.x}px, ${cam.y}px) scale(${cam.s})`;
    sessionStorage.setItem('flowCam', JSON.stringify(cam));
  }
  function zoomAt(f, px, py) {
    const s = clamp(cam.s * f, 0.25, 2.5);
    cam.x = px - (px - cam.x) * (s / cam.s); cam.y = py - (py - cam.y) * (s / cam.s); cam.s = s; apply();
  }
  // Show everything if it fits at a readable size; otherwise start at the
  // first number's tree, readable, and let people pan to the rest.
  function fit() {
    const W = viewport.clientWidth, H = viewport.clientHeight;
    const w = Number(stage.dataset.w) + 40, hh = Number(stage.dataset.h);
    const all = Math.min(W / w, H / hh, 1.1);
    if (all >= 0.7) { cam = { s: all, x: (W - w * all) / 2, y: 24 }; apply(); return; }
    const r = roots[0];
    const s = clamp(Math.min((W - 24) / (r.w + 20), 1), 0.6, 1);
    cam = { s, x: r.w * s < W ? (W - r.w * s) / 2 - r.left * s : W / 2 - r.x * s, y: 24 };
    apply();
  }
  fitNow = () => { stage.classList.add('glide'); fit(); setTimeout(() => stage.classList.remove('glide'), 300); };
  function focusNode(id) {
    const n = byUid.get(id) || [...byUid.values()].find((x) => x.uid === id);
    if (!n) return;
    stage.classList.add('glide');
    cam.s = Math.max(cam.s, 0.9);
    cam.x = viewport.clientWidth / 2 - n.x * cam.s; cam.y = viewport.clientHeight / 3 - n.y * cam.s; apply();
    setTimeout(() => stage.classList.remove('glide'), 300);
    const el = document.getElementById(id);
    if (el) { el.classList.remove('flash'); void el.offsetWidth; el.classList.add('flash'); }
  }
  function sizeViewport() {
    const top = viewport.getBoundingClientRect().top + window.scrollY;
    const tab = document.querySelector('.tabbar');
    const bottom = tab && getComputedStyle(tab).display !== 'none' ? tab.getBoundingClientRect().height : 0;
    viewport.style.height = Math.max(320, window.innerHeight - top - bottom - 12) + 'px';
  }
  const onResize = () => { if (viewport?.isConnected) sizeViewport(); else window.removeEventListener('resize', onResize); };
  window.addEventListener('resize', onResize);

  function controls(host) {
    const pts = new Map(); let start = null;
    viewport.addEventListener('pointerdown', (e) => {
      if (e.target.closest('.junction')) return;
      pts.set(e.pointerId, { x: e.clientX, y: e.clientY });
      moved = false;
      start = { cam: { ...cam }, pts: new Map([...pts].map(([k, v]) => [k, { ...v }])) };
    });
    viewport.addEventListener('pointermove', (e) => {
      if (!pts.has(e.pointerId) || !start) return;
      pts.set(e.pointerId, { x: e.clientX, y: e.clientY });
      const r = viewport.getBoundingClientRect();
      if (pts.size === 1 && start.pts.size === 1) {
        const p0 = [...start.pts.values()][0], p1 = [...pts.values()][0];
        const dx = p1.x - p0.x, dy = p1.y - p0.y;
        if (!moved && Math.hypot(dx, dy) < 6) return;
        if (!moved) { moved = true; viewport.setPointerCapture(e.pointerId); viewport.classList.add('panning'); }
        cam.x = start.cam.x + dx; cam.y = start.cam.y + dy; apply();
      } else if (pts.size === 2 && start.pts.size === 2) {
        moved = true;
        const [a0, b0] = [...start.pts.values()], [a1, b1] = [...pts.values()];
        const d0 = Math.hypot(a0.x - b0.x, a0.y - b0.y), d1 = Math.hypot(a1.x - b1.x, a1.y - b1.y);
        const m0 = { x: (a0.x + b0.x) / 2 - r.left, y: (a0.y + b0.y) / 2 - r.top }, m1 = { x: (a1.x + b1.x) / 2 - r.left, y: (a1.y + b1.y) / 2 - r.top };
        const s = clamp(start.cam.s * (d1 / d0), 0.25, 2.5);
        cam.s = s;
        cam.x = m1.x - (m0.x - start.cam.x) * (s / start.cam.s);
        cam.y = m1.y - (m0.y - start.cam.y) * (s / start.cam.s);
        apply();
      }
    });
    const end = (e) => {
      pts.delete(e.pointerId);
      start = pts.size ? { cam: { ...cam }, pts: new Map([...pts].map(([k, v]) => [k, { ...v }])) } : null;
      viewport.classList.remove('panning');
      setTimeout(() => { if (!pts.size) moved = false; }, 0);
    };
    viewport.addEventListener('pointerup', end);
    viewport.addEventListener('pointercancel', end);
    viewport.addEventListener('wheel', (e) => {
      e.preventDefault();
      const r = viewport.getBoundingClientRect();
      if (e.ctrlKey || e.metaKey) zoomAt(Math.exp(-e.deltaY * 0.01), e.clientX - r.left, e.clientY - r.top);
      else { cam.x -= e.deltaX; cam.y -= e.deltaY; apply(); }
    }, { passive: false });
    viewport.addEventListener('keydown', (e) => {
      const step = 60;
      if (e.key === '+' || e.key === '=') zoomAt(1.2, viewport.clientWidth / 2, viewport.clientHeight / 2);
      else if (e.key === '-') zoomAt(1 / 1.2, viewport.clientWidth / 2, viewport.clientHeight / 2);
      else if (e.key === 'ArrowLeft') { cam.x += step; apply(); } else if (e.key === 'ArrowRight') { cam.x -= step; apply(); }
      else if (e.key === 'ArrowUp') { cam.y += step; apply(); } else if (e.key === 'ArrowDown') { cam.y -= step; apply(); }
      else if (e.key === '0') fitNow();
      else return;
      e.preventDefault();
    });

    const tool = (ic, label, fn) => h('button', { class: 'tool', type: 'button', title: label, 'aria-label': label, onclick: fn }, icon(ic));
    const allShut = () => roots.every((r) => r.kids.every((k) => !k.kids.length || isShut(k)));
    const bar = h('div', { class: 'maptools', role: 'toolbar', 'aria-label': 'Map controls' },
      h('div', { class: 'toolgroup' },
        tool('list', 'Show as a list', () => { localStorage.setItem('flowView', 'list'); route(); }),
        tool('target', 'Fit everything on screen', fitNow),
        tool('search', 'Find a menu, phone or number', findSheet)),
      h('div', { class: 'toolgroup zoom' },
        tool('plus', 'Zoom in', () => zoomAt(1.25, viewport.clientWidth / 2, viewport.clientHeight / 2)),
        tool('minus', 'Zoom out', () => zoomAt(0.8, viewport.clientWidth / 2, viewport.clientHeight / 2))),
      h('div', { class: 'toolgroup' }, tool(allShut() ? 'chevron-down' : 'chevron-up', allShut() ? 'Expand everything' : 'Collapse to the first level', () => {
        const shut = !allShut();
        collapsed.clear();
        if (shut) for (const r of roots) for (const k of r.kids) if (k.kids.length) collapsed.add(k.key || k.uid);
        localStorage.setItem('flowCollapsed', JSON.stringify([...collapsed]));
        route();
      })));
    const add = h('button', { class: 'map-add', type: 'button', 'aria-label': 'Add a number, menu or schedule', onclick: addSheet }, icon('plus'));
    viewport.append(bar, add);
    void host;
  }

  async function findSheet() {
    const all = [...byUid.values()].filter((n) => !n.ref);
    const q = h('input', { type: 'search', placeholder: 'Menu, phone, number…', 'aria-label': 'Search the map' });
    const list = h('div', { class: 'group mt' });
    let ctrl;
    const draw = () => {
      const t = q.value.trim().toLowerCase();
      clear(list);
      const hits = all.filter((n) => !t || `${n.title} ${n.sub || ''} ${n.edge || ''}`.toLowerCase().includes(t)).slice(0, 30);
      for (const n of hits) list.append(h('button', { class: 'group-row link', type: 'button', onclick: () => { ctrl.close(null); focusNode(n.uid); } },
        h('span', { class: 'disc sm t-' + (n.missing ? 'red' : n.color) }, icon(n.ic)), h('div', { class: 'gt' }, h('div', { class: 't' }, n.title), h('div', { class: 'muted small-text' }, [n.edge, n.sub].filter(Boolean).join(' · ')))));
      if (!hits.length) list.append(h('div', { class: 'empty' }, 'Nothing matches'));
    };
    q.oninput = draw; draw();
    await modal('Find', h('div', {}, q, list), { init: (c2) => { ctrl = c2; } });
  }

  async function addSheet() {
    let ctrl;
    const item = (ic, color, t, sub, fn) => h('button', { class: 'group-row link', type: 'button', onclick: async () => { ctrl.close(null); await fn(); } },
      tile(ic, color), h('div', { class: 'gt' }, h('div', { class: 't' }, t), h('div', { class: 'muted small-text' }, sub)), h('span', { class: 'go' }, icon('chevron')));
    await modal('Add', h('div', { class: 'group' },
      item('phone', 'green', 'Phone number', 'Where calls to one of your numbers go', newNumber),
      item('tree', 'indigo', 'Call menu', '“Press 1 for…”, with submenus', async () => { const m = await editMenu(null); if (m) { toast('Menu created — connect it from a number or key'); route(); } }),
      item('clock', 'teal', 'Schedule', 'Open hours vs. after hours, holidays', async () => { const t = await editRule(null); if (t) { toast('Schedule created'); route(); } })), { init: (c2) => { ctrl = c2; } });
  }

  // ---------- list (accessible alternative to the map) ----------
  function drawList(host) {
    host.append(h('div', { class: 'row flow-tools' },
      h('button', { class: 'btn small', type: 'button', onclick: () => { localStorage.setItem('flowView', 'map'); route(); } }, icon('tree'), 'Show as a map'),
      h('button', { class: 'btn small', type: 'button', onclick: addSheet }, icon('plus'), 'Add'),
      h('span', { class: 'muted small-text' }, `Server time ${F.server_time}`)));
    const item = (n) => {
      const color = n.missing ? 'red' : n.color;
      const li = h('li', { class: 'br' },
        n.edge ? h('div', { class: 'edge' + (n.live ? ' live' : '') }, h('span', { class: 'edge-label' }, n.digit ? h('kbd', { class: 'key' }, n.digit) : null, n.edge)) : null,
        h('button', { class: 'node lnode' + (n.ref ? ' ref' : ''), type: 'button', onclick: () => (n.ref ? null : inspect(n)) },
          h('div', { class: 'node-main' }, tile(n.missing ? 'hangup' : n.ic, color), h('div', { class: 'node-text' }, h('div', { class: 'node-title' }, n.title), n.sub ? h('div', { class: 'node-sub' }, n.sub) : null),
            n.ref ? null : h('span', { class: 'go' }, icon('chevron')))));
      if (n.kids.length) li.append(h('ul', { class: 'kids' }, n.kids.map(item)));
      return li;
    };
    host.append(h('div', { class: 'flow' }, roots.map((r) => h('div', { class: 'flow-root' },
      h('button', { class: 'node root lnode', type: 'button', onclick: () => inspect(r) }, h('div', { class: 'node-main' }, tile(r.ic, r.color),
        h('div', { class: 'node-text' }, h('div', { class: 'node-title mono-title' }, r.title), h('div', { class: 'node-sub' }, r.sub)))),
      h('ul', { class: 'kids' }, r.kids.map(item))))));
  }

  // ---------- page ----------
  c.append(h('div', { class: 'page-head flow-head' }, h('div', { class: 'titles' }, h('h1', {}, 'Call flow'),
    h('p', { class: 'lede' }, 'Where every call goes. Tap anything to see it or send its calls somewhere else.'))));
  if (!roots.length) {
    c.append(h('div', { class: 'card flow-intro' }, tile('tree', 'indigo', true),
      h('div', {}, h('b', {}, 'Map out your calls'), h('p', { class: 'muted' }, 'Add your phone number, then send it to a schedule (open vs. after hours) or a call menu (“press 1 for…”). Menus can lead to more menus.'),
        h('button', { class: 'btn primary mt', type: 'button', onclick: addSheet }, icon('plus'), 'Add'))));
    return;
  }
  if (localStorage.getItem('flowView') === 'list') drawList(c); else drawMap(c);
}
