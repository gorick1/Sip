// Call flow: a tree of where every call goes — phone numbers, schedules,
// call menus and their submenus — that you can edit in place.
import { h, clear, api, toast, attempt, modal, confirmBox, pill, form, icon, tile, prettyNumber } from './ui.js';
import { playButton, ttsSheet } from './voice.js';
import { outgoingView } from './outgoing.js';
import { createMap } from './mapview.js';

const DAYS = [['mon', 'M', 'Monday'], ['tue', 'T', 'Tuesday'], ['wed', 'W', 'Wednesday'], ['thu', 'T', 'Thursday'], ['fri', 'F', 'Friday'], ['sat', 'S', 'Saturday'], ['sun', 'S', 'Sunday']];
const KEYS = '1234567890*#'.split('');

// What each kind of destination looks like in the tree and the picker.
export const DEST_TYPES = [
  ['extension', 'Ring a phone', 'person'],
  ['ringgroup', 'Ring a group', 'users'],
  ['ivr', 'Call menu', 'tree'],
  ['timerule', 'Schedule', 'clock'],
  ['voicemail', 'Voicemail', 'voicemail'],
  ['page', 'Page / intercom group', 'megaphone'],
  ['assistant', 'AI assistant', 'sparkle'],
  ['trunk', 'Another line, AI agent or Home Assistant', 'cloud'],
  ['playback', 'Play a recording', 'play'],
  ['moh', 'Hold music', 'music'],
  ['feature', 'Dial a star code', 'hash'],
  ['hangup', 'Hang up', 'hangup'],
];
const META = Object.fromEntries(DEST_TYPES.map(([t, label, ic]) => [t, { label, ic }]));
META.wakeup = { label: 'Wake-up call menu', ic: 'alarm' };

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
  // A call from call history whose path to light up ("Show path").
  let callTrace = null;
  try { callTrace = JSON.parse(sessionStorage.getItem('flowCall') || 'null'); } catch { /* ignore */ }
  if (!Array.isArray(callTrace?.path) || !callTrace.path.length) callTrace = null;
  const byId = (list, id) => F[list].find((x) => x.id === id);
  const ext = (id) => byId('extensions', id);
  const mbox = (id) => byId('mailboxes', id);
  // The shared box a person's voicemail really goes to, if they use one.
  const boxOf = (e) => (e?.box ? mbox(e.box) : null);
  const vmLabel = (id) => { const m = mbox(id) || boxOf(ext(id)); return m ? `${m.name} · ${m.number}` : extLabel(id); };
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
      voicemail: [...F.mailboxes.map((m) => [m.id, `${m.name} · ${m.number}`]), ...F.extensions.filter((e) => e.extra).map((e) => [e.id, `${e.name} · ${e.number}`])],
      ringgroup: F.ringgroups.map((g) => [g.id, `${g.name} · ${g.number}`]),
      page: (F.pagegroups || []).map((g) => [g.id, `${g.name} · ${g.number}`]),
      ivr: F.ivrs.map((m) => [m.id, m.name]),
      timerule: F.timerules.map((r) => [r.id, r.name]),
      assistant: (F.assistants || []).map((a) => [a.id, `${a.name} · ${a.number}`]),
      trunk: F.trunks.filter((t) => t.extra).map((t) => [t.id, t.name]),
      playback: F.media.map((m) => [m.id, m.name]),
      moh: F.moh.map((m) => [m.id, m.name]),
      feature: (F.starcodes || []).map((f) => [f.id, `${f.number} · ${f.name}${f.extra ? '' : ' (off)'}`]),
    }[t]);
    const draw = () => {
      clear(list);
      const rows = allowNone ? [['', noneLabel, 'hangup', 'gray'], ...DEST_TYPES.filter((d) => d[0] !== 'hangup')] : DEST_TYPES;
      for (const [t, label, ic] of rows) {
        list.append(h('button', { type: 'button', class: 'group-row link pick' + (t === type ? ' sel' : ''), 'aria-pressed': t === type ? 'true' : 'false', onclick: () => { type = t; target = ''; draw(); } },
          tile(ic), h('div', { class: 'gt' }, h('div', { class: 't' }, label)), t === type ? icon('check', 'tick') : null));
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
  // The greeting "Write from choices" drafts from a menu's keys.
  const SPOKEN = { '*': 'star', '#': 'pound' };
  function menuDraft(m) {
    const opts = [...(m.options || [])].sort((a, b) => KEYS.indexOf(a.digit) - KEYS.indexOf(b.digit));
    if (!opts.length) return '';
    const say = opts.map((o) => `Press ${SPOKEN[o.digit] || o.digit} for ${(o.label || shortName(o.dest) || 'the next option').trim()}.`);
    const out = ['Thanks for calling.', ...say];
    if (m.direct_dial) out.push('If you know the extension you want, you can dial it at any time.');
    if (m.fallback && m.fallback.type !== 'hangup') out.push('Or stay on the line.');
    return out.join(' ');
  }
  // True when the greeting was written from the keys and the keys have changed since.
  const greetingStale = (m) => !!(m.greeting_from && m.greeting && byId('media', m.greeting)?.text && m.greeting_from !== menuDraft(m));

  // Re-write a menu's greeting from its keys, replacing the old one in place.
  async function updateGreeting(m) {
    const cur = byId('media', m.greeting);
    const text = menuDraft(m);
    const md = await ttsSheet({ title: 'Update the greeting', text, voice: cur?.voice, style: cur?.style, name: cur?.name || `${m.name} — Greeting`,
      fixedCategory: 'prompt', replace: cur?.id || '', replaceName: cur?.name || '' });
    if (!md) return;
    const mm = structuredClone(m); mm.greeting = md.id; mm.greeting_from = text;
    save(() => putIVR(mm));
  }

  async function editMenu(m) {
    const obj = m ? structuredClone(m) : { name: '', number: '', greeting: '', timeout: 5, repeats: 2, direct_dial: false, options: [] };
    const f = form([
      { key: 'name', label: 'Name', placeholder: 'Main menu' },
      mediaSelect('Greeting', 'greeting', 'prompt', obj.options.length ? 'Write from choices drafts it from the menu’s keys; you can change the wording before saving.' : 'Say the choices, e.g. “Press 1 for the kitchen, 2 for the office, or stay on the line.”',
        () => ({ name: obj.name || 'Menu', draft: obj.options.length ? () => menuDraft({ ...obj, ...f.values() }) : null, onDraft: (t) => { obj.greeting_from = t; } })),
      { key: 'timeout', label: 'Wait for a key (seconds)', type: 'number', min: 1, max: 30, half: true },
      { key: 'repeats', label: 'Play greeting up to (times)', type: 'number', min: 1, max: 5, half: true },
      { key: 'direct_dial', label: 'Callers can dial a person’s number', type: 'checkbox', hint: 'Lets callers type 101 to reach the Kitchen. Keys that start someone’s number wait 3 seconds for more digits.' },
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

  // "Every call" is the simple case: one line, one number, no typing it in.
  function numberForm(r) {
    const taken = F.inbound.some((x) => x.did === 'any' && x.id !== r?.id);
    const any = h('input', { type: 'radio', name: 'which', value: 'any', checked: r ? r.did === 'any' : !taken, disabled: taken });
    const one = h('input', { type: 'radio', name: 'which', value: 'one', checked: r ? r.did !== 'any' : taken });
    const did = h('input', { type: 'tel', 'aria-label': 'Phone number', placeholder: '+15551234567', value: r && r.did !== 'any' ? r.did : '', onfocus: () => { one.checked = true; } });
    const name = h('input', { type: 'text', id: 'num-name', placeholder: 'Main line', maxlength: 40, value: r?.name || '' });
    const screen = h('input', { type: 'checkbox', class: 'switch', role: 'switch', id: 'num-screen', checked: !r?.skip_screening });
    const el = h('div', { class: 'form' }, h('div', { class: 'choice-list' },
      h('label', { class: 'choice' }, any, h('div', { class: 'grow' }, h('b', {}, r || !F.inbound.length ? 'Every incoming call' : 'Any other number'), h('div', { class: 'muted small-text' }, taken ? 'Already set up' : 'Best if you have one phone number. No need to type it.'))),
      h('label', { class: 'choice' }, one, h('div', { class: 'grow' }, h('b', {}, 'Only calls to one number'), h('div', { class: 'muted small-text' }, 'If you have several and want them to ring different places.'), did))),
    h('div', { class: 'field' }, h('label', { for: 'num-name' }, 'Name'), name),
    h('div', { class: 'field' }, h('div', { class: 'switchrow' }, h('label', { for: 'num-screen' }, h('div', { class: 'lbl' }, 'Check for spam callers'), h('div', { class: 'hint' }, 'Also shows names from your contacts.')), screen)));
    return { el, values: () => {
      const v = any.checked ? 'any' : did.value.replace(/[\s().-]/g, '');
      if (!v) throw new Error('Type the phone number, or choose the first option.');
      return { name: name.value.trim() || (v === 'any' ? 'Main line' : v), did: v, skip_screening: !screen.checked };
    } };
  }
  async function newNumber() {
    const f = numberForm(null);
    const ok = await modal('When someone calls you', f.el, { saveLabel: 'Next', onSave: async () => f.values() });
    if (!ok) return;
    const d = await pickDest(ok.did === 'any' ? 'Incoming calls go to…' : `Calls to ${prettyNumber(ok.did)} go to…`, F.ringgroups.length ? { type: 'ringgroup', target: F.ringgroups[0].id } : { type: 'extension', target: '' });
    if (!d || d.none) return;
    save(() => api('POST', '/inbound', { ...ok, dest: d }));
  }
  async function editNumber(r) {
    const f = numberForm(r);
    const ok = await modal('Edit number', f.el, { onSave: async () => f.values() });
    if (ok) save(() => api('PUT', `/inbound/${r.id}`, { ...strip(r), ...ok }));
  }

  // ---------- text ----------
  function shortName(d) {
    if (!d) return '';
    const n = { extension: () => ext(d.target)?.name, voicemail: () => 'Voicemail', ringgroup: () => byId('ringgroups', d.target)?.name, ivr: () => byId('ivrs', d.target)?.name,
      timerule: () => byId('timerules', d.target)?.name, page: () => byId('pagegroups', d.target)?.name, assistant: () => byId('assistants', d.target)?.name, trunk: () => byId('trunks', d.target)?.name, feature: () => byId('starcodes', d.target)?.name, playback: () => 'Recording', moh: () => 'Hold music', hangup: () => 'Hang up' }[d.type];
    return ((n && n()) || META[d.type]?.label || '').slice(0, 24);
  }
  function destText(d) {
    if (!d) return 'Hang up';
    switch (d.type) {
      case 'extension': return `Ring ${extLabel(d.target)}`;
      case 'voicemail': return `Voicemail for ${vmLabel(d.target)}`;
      case 'ringgroup': { const g = byId('ringgroups', d.target); return g ? `Ring group ${g.name} · ${g.number}` : 'Missing ring group'; }
      case 'ivr': return `Menu: ${byId('ivrs', d.target)?.name || 'missing'}`;
      case 'timerule': return `Schedule: ${byId('timerules', d.target)?.name || 'missing'}`;
      case 'assistant': { const a = byId('assistants', d.target); return a ? `AI assistant ${a.name} · ${a.number}` : 'Missing AI assistant'; }
      case 'page': return `Page ${byId('pagegroups', d.target)?.name || 'missing group'}`;
      case 'trunk': return `${byId('trunks', d.target)?.name || 'Phone line'} → ${prettyNumber(d.number)}`;
      case 'playback': return `Play “${byId('media', d.target)?.name || 'missing'}”`;
      case 'moh': return `Hold music: ${byId('moh', d.target)?.name || 'missing'}`;
      case 'feature': { const f = byId('starcodes', d.target); return f ? `Dial ${f.number} · ${f.name}` : 'Missing star code'; }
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
    n.ic = m.ic;
    if (!d) { n.type = 'hangup'; n.title = 'Hang up'; n.sub = 'Call ends'; return n; }
    const key = d.type + ':' + d.target;
    const big = d.type === 'ivr' || d.type === 'timerule' || d.type === 'ringgroup';
    if (big && drawnInTree.has(key)) {
      n.ref = key; n.ic = 'back';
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
        return Object.assign(n, { title: e.name, sub: `${e.number}${e.extra ? (boxOf(e) ? ` · then ${boxOf(e).name} voicemail` : ' · then voicemail') : ''}` });
      }
      case 'voicemail': {
        const e = ext(d.target), m = mbox(d.target) || boxOf(e);
        if (m) return Object.assign(n, { title: `${m.name} voicemail`, sub: `Shared box ${m.number}` });
        return Object.assign(n, { title: e ? `${e.name} voicemail` : 'Missing mailbox', sub: e ? `Box ${e.number}` : '', missing: !e });
      }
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
      case 'assistant': {
        const a = byId('assistants', d.target);
        if (!a) return Object.assign(n, { title: 'Missing AI assistant', missing: true });
        Object.assign(n, { title: a.name, sub: `AI assistant ${a.number}${a.phones_only ? ' · house phones only' : ''}` });
        n.kids = [make(a.then || null, "Can't answer", () => { location.hash = '#/extensions'; }, p)];
        return n;
      }
      case 'trunk': { const t = byId('trunks', d.target); return Object.assign(n, { title: t ? t.name : 'Missing phone line', sub: `→ ${prettyNumber(d.number)}${t && !t.extra ? ' · off' : ''}`, missing: !t }); }
      case 'playback': { const md = byId('media', d.target); return Object.assign(n, { title: md ? md.name : 'Missing recording', sub: 'Plays, then hangs up', missing: !md }); }
      case 'moh': return Object.assign(n, { title: byId('moh', d.target)?.name || 'Hold music', sub: 'Hold music' });
      case 'wakeup': return Object.assign(n, { title: 'Wake-up menu', sub: 'Schedule a call' });
      case 'feature': {
        const f = byId('starcodes', d.target);
        if (!f) return Object.assign(n, { title: 'Missing star code', missing: true });
        return Object.assign(n, { ic: f.kind === 'wakeup' ? 'alarm' : 'hash', title: f.name, sub: `Dials ${f.number}${f.extra ? '' : ' · off'}`, status: f.extra ? undefined : 'warn' });
      }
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
  const side = callTrace ? (callTrace.path[0].startsWith('in:') ? 'in' : 'house') : { out: 'out', house: 'house' }[sessionStorage.getItem('flowSide')] || 'in';
  let roots = [];
  const root = (o, d, change) => {
    drawnInTree = new Set();
    const r = { uid: 'n' + (uid++), root: true, type: 'root', ...o, kids: [make(d, '', change, new Set())] };
    roots.push(r);
    return r;
  };
  const anyRoute = F.inbound.find((r) => r.did === 'any');
  for (const r of [...F.inbound.filter((x) => x.did !== 'any'), ...(anyRoute ? [anyRoute] : [])]) {
    root({ ic: 'phone', side: 'in', title: r.did !== 'any' ? prettyNumber(r.did) : F.inbound.length > 1 ? 'Any other number' : 'Someone calls', sub: r.name, inbound: r }, r.dest, async () => {
      const nd = await pickDest(r.did === 'any' ? 'Incoming calls go to…' : `Calls to ${r.did} go to…`, r.dest);
      if (nd && !nd.none) save(() => api('PUT', `/inbound/${r.id}`, { ...strip(r), dest: nd }));
    });
  }
  for (const m of F.ivrs.filter((x) => x.number)) root({ ic: 'hash', side: 'house', title: `Dial ${m.number}`, sub: 'From any phone' }, { type: 'ivr', target: m.id, number: '' }, null);
  for (const f of F.features) {
    root({ ic: 'hash', side: 'house', title: `Dial ${f.code}`, sub: f.name }, f.dest, async () => {
      const nd = await pickDest(`Dialling ${f.code} goes to…`, f.dest);
      if (nd && !nd.none) save(() => api('PUT', `/featurecodes/${f.id}`, { code: f.code, name: f.name, enabled: true, dest: nd }));
    });
  }
  for (const m of F.ivrs.filter((x) => !everDrawn.has('ivr:' + x.id))) root({ ic: 'link', side: 'in', title: 'Not used yet', sub: m.name, loose: true }, { type: 'ivr', target: m.id, number: '' }, null);
  for (const t of F.timerules.filter((x) => !everDrawn.has('timerule:' + x.id))) root({ ic: 'link', side: 'in', title: 'Not used yet', sub: t.name, loose: true }, { type: 'timerule', target: t.id, number: '' }, null);

  // Numbered menus only count as "used" on the side being looked at.
  const houseCount = roots.filter((r) => r.side === 'house').length;
  roots = roots.filter((r) => r.side === side);

  // ---------- a call's path (from call history) ----------
  // lit: node uid -> the step numbers it was at (a menu can be met twice).
  const lit = new Map();
  let traceEnd = '';
  const STEP_TYPE = { tr: 'timerule', ivr: 'ivr', rg: 'ringgroup', asst: 'assistant', ext: 'extension', vm: 'voicemail', trunk: 'trunk', play: 'playback', moh: 'moh', page: 'page', hangup: 'hangup', wakeup: 'wakeup' };
  function traceCall() {
    const path = callTrace.path;
    let k = 0;
    const mark = (n) => { k++; lit.set(n.uid, [...(lit.get(n.uid) || []), k]); };
    let i = 0, cur = null;
    if (path[0].startsWith('in:')) {
      const r = roots.find((x) => x.inbound?.id === path[0].slice(3));
      if (!r) { traceEnd = 'That number’s rule has since been removed.'; return; }
      mark(r); cur = r.kids[0]; i = 1;
    } else {
      const want = path[0].split(':');
      const r = roots.find((x) => x.kids[0]?.d?.type === STEP_TYPE[want[0]] && x.kids[0]?.d?.target === want[1]);
      if (r) { mark(r); cur = r.kids[0]; }
    }
    while (cur && i < path.length) {
      if (cur.ref) { mark(cur); cur = nodesByKey.get(cur.ref); continue; }
      const [kind, id, extra] = path[i].split(':');
      const want = STEP_TYPE[kind];
      if (!want) { i++; continue; }
      if (cur.type !== want || (id && cur.d?.target !== id)) { traceEnd = 'The call flow has changed since this call, so the rest isn’t shown on the map.'; return; }
      mark(cur); i++;
      if (want === 'timerule') { cur = cur.kids[extra === 'open' ? 0 : 1]; continue; }
      if (want === 'ivr') {
        while (path[i] === 'key:bad') i++;
        const key = path[i];
        if (!key?.startsWith('key:')) return;
        i++;
        const d = key.slice(4);
        cur = d === 'none' ? cur.kids[cur.kids.length - 1] : cur.kids.find((x) => x.digit === d);
        continue;
      }
      if ((want === 'ringgroup' || want === 'assistant') && path[i] === 'noanswer') { i++; cur = cur.kids[0]; continue; }
      return;
    }
  }
  // Plain words for one step, for the numbered list above the map.
  function stepText(s) {
    const [kind, id, extra] = s.split(':');
    const nm = (list, fallback) => byId(list, id)?.name || fallback;
    switch (kind) {
      case 'in': { const r = F.inbound.find((x) => x.id === id); return r ? `Came in on ${r.did === 'any' ? 'your line' : prettyNumber(r.did)}` : 'Came in'; }
      case 'tr': return `${nm('timerules', 'Schedule')}: ${extra === 'open' ? 'open hours' : 'closed'}`;
      case 'ivr': return `Menu: ${nm('ivrs', 'a menu')}`;
      case 'key': return id === 'none' ? 'No key pressed' : id === 'bad' ? 'Pressed a key that isn’t in the menu' : `Pressed ${id}`;
      case 'rg': return `Rang ${nm('ringgroups', 'a group')}`;
      case 'noanswer': return 'Nobody answered';
      case 'asst': return `AI assistant: ${nm('assistants', 'an assistant')}`;
      case 'ext': return `Rang ${ext(id)?.name || 'a phone'}`;
      case 'vm': return `Voicemail: ${mbox(id)?.name || boxOf(ext(id))?.name || ext(id)?.name || 'a mailbox'}`;
      case 'trunk': return `Sent out on ${nm('trunks', 'a line')}`;
      case 'play': return `Played ${nm('media', 'a recording')}`;
      case 'moh': return 'Hold music';
      case 'page': return `Paged ${nm('pagegroups', 'a group')}`;
      case 'wakeup': return 'Wake-up call menu';
      case 'hangup': return 'SipDeck hung up';
      default: return s;
    }
  }
  function traceBanner() {
    const t = callTrace;
    const res = { answered: t.answered_by ? `Answered by ${t.answered_by}` : 'Answered', voicemail: 'Left in voicemail', missed: 'Ended without anyone answering; the caller hung up or SipDeck did', busy: 'Busy', failed: 'The call failed' }[t.disposition] || '';
    const when = t.start ? new Date(t.start).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' }) : '';
    const close = () => { sessionStorage.removeItem('flowCall'); sessionStorage.removeItem('flowCam'); route(); };
    return h('div', { class: 'card trace mb' },
      h('div', { class: 'row' }, h('div', {}, h('b', {}, `Call from ${prettyNumber(t.from) || 'unknown'}`), h('div', { class: 'muted small-text' }, when)),
        h('div', { class: 'grow' }), h('a', { class: 'btn small', href: '#/calls' }, 'Back to call history'), h('button', { class: 'btn small', type: 'button', onclick: close }, 'Close path')),
      h('ol', { class: 'trace-steps' }, t.path.map((s) => h('li', {}, stepText(s)))),
      res ? h('p', { class: 'trace-end' }, res + '.') : null,
      traceEnd ? h('p', { class: 'note warn' }, traceEnd) : null);
  }

  // ---------- detail sheet ----------
  const row = (left, title, sub, ...right) => h('div', { class: 'group-row' }, left, h('div', { class: 'gt' }, h('div', { class: 't' }, title), sub ? h('div', { class: 'muted small-text' }, sub) : null), ...right);
  const btn = (label, fn, cls = '') => h('button', { class: 'btn small ' + cls, type: 'button', onclick: fn }, label);

  async function inspect(n) {
    if (n.ref) { const target = nodesByKey.get(n.ref); if (target) focusNode(target.uid); return; }
    let ctrl;
    const close = () => ctrl?.close(null);
    const after = (fn) => async () => { close(); currentInspect = n.key || null; try { await fn(); } finally { currentInspect = null; } };
    const body = h('div', { class: 'inspect' });
    const head = h('div', { class: 'inspect-head' }, h('span', { class: 'disc lg' + (n.missing ? ' is-bad' : '') }, icon(n.missing ? 'hangup' : n.ic)),
      h('div', {}, h('div', { class: 'inspect-title' }, n.title), n.sub ? h('div', { class: 'muted' }, n.sub) : null));
    body.append(head);
    const groups = [];
    if (n.root && n.inbound) {
      groups.push(h('div', { class: 'group' }, row(tile('route'), 'Goes to', destText(n.inbound.dest), btn('Change', after(n.kids[0].change)))));
      groups.push(h('div', { class: 'row mt' }, btn('Edit', after(() => editNumber(n.inbound))), btn('Remove', after(async () => { if (await confirmBox(n.inbound.did === 'any' ? 'Remove this? Calls to numbers that aren’t listed will be rejected.' : `Remove the number ${n.inbound.did}? Calls to it will be rejected${F.inbound.some((x) => x.did === 'any') ? ' unless “Any other number” catches them' : ''}.`, 'Remove')) save(() => api('DELETE', `/inbound/${n.inbound.id}`), 'Removed — press Apply changes'); }), 'danger')));
    } else if (n.type === 'ivr' && n.obj) {
      const m = n.obj;
      const greet = m.greeting ? byId('media', m.greeting) : null;
      groups.push(h('div', { class: 'group' },
        row(tile('wave'), greet ? `Greeting: ${greet.name}` : 'No greeting yet', 'Callers hear this first', greet ? playButton(() => `/api/media/${greet.id}/audio`) : null),
        greetingStale(m) ? row(tile('refresh'), 'Greeting may be out of date', 'The keys changed since it was written', btn('Update', after(() => updateGreeting(m)))) : null,
        row(tile('clock'), `Waits ${m.timeout}s for a key`, m.repeats > 1 ? `Repeats the greeting up to ${m.repeats} times` : 'Plays the greeting once'),
        m.direct_dial ? row(tile('person'), 'Callers can dial a person’s number', 'e.g. 101 rings that phone') : null,
        m.number ? row(tile('hash'), `Dial ${m.number} to try it`, 'From any phone in the house') : null));
      groups.push(h('div', { class: 'group-label' }, 'Keys'));
      groups.push(h('div', { class: 'group' },
        m.options.map((o, i) => row(h('kbd', { class: 'key big' }, o.digit), o.label || shortName(o.dest), destText(o.dest), btn('Change', after(() => editOption(m, i))))),
        row(tile('more'), 'No key, or a wrong key', destText(m.fallback), btn('Change', after(() => changeFallback(m)))),
        m.options.length < 12 ? h('button', { class: 'group-row link', type: 'button', onclick: after(() => editOption(m, null)) }, tile('plus'), h('div', { class: 'gt' }, h('div', { class: 't accent-text' }, 'Add a key'))) : null));
      groups.push(h('div', { class: 'row mt' }, btn('Edit menu', after(async () => { if (await editMenu(m)) { toast('Saved — press Apply changes'); route(); } })),
        btn('Delete menu', after(async () => { if (await confirmBox(`Delete the menu “${m.name}”? Anything that still sends calls here must be changed first.`)) save(() => api('DELETE', `/ivrs/${m.id}`), 'Deleted'); }), 'danger')));
    } else if (n.type === 'timerule' && n.obj) {
      const t = n.obj;
      const seg = h('div', { class: 'seg', role: 'group', 'aria-label': `${t.name} mode` }, [['', 'Follow hours'], ['open', 'Force open'], ['closed', 'Force closed']].map(([v, l]) =>
        h('button', { type: 'button', class: (t.override || '') === v ? 'active' : '', 'aria-pressed': (t.override || '') === v ? 'true' : 'false', onclick: after(() => setOverride(t, v)) }, l)));
      groups.push(h('div', { class: 'inspect-status' }, pill(F.open_now[t.id] ? 'Open now' : 'Closed now', F.open_now[t.id] ? 'ok' : 'warn'), h('span', { class: 'muted small-text' }, `Server time ${F.server_time}`)));
      groups.push(seg);
      groups.push(h('div', { class: 'group-label' }, 'Open hours'));
      groups.push(h('div', { class: 'group' }, t.ranges.length ? t.ranges.map((r) => row(tile('clock'), rangeLabel(r), null)) : row(tile('clock'), 'No open hours', 'Always uses the Closed branch unless forced open')));
      groups.push(h('div', { class: 'group-label' }, 'Where calls go'));
      groups.push(h('div', { class: 'group' },
        row(tile('check'), 'While open', destText(t.open), btn('Change', after(() => changeRule(t, 'open')))),
        row(tile('stop'), 'While closed', destText(t.closed), btn('Change', after(() => changeRule(t, 'closed'))))));
      groups.push(h('div', { class: 'row mt' }, btn('Edit hours', after(async () => { if (await editRule(t)) { toast('Saved — press Apply changes'); route(); } })),
        btn('Delete schedule', after(async () => { if (await confirmBox(`Delete the schedule “${t.name}”?`)) save(() => api('DELETE', `/timerules/${t.id}`), 'Deleted'); }), 'danger')));
    } else if (n.type === 'ringgroup' && n.obj) {
      const g = n.obj;
      groups.push(h('div', { class: 'group' }, g.members.map((id) => row(tile('person'), ext(id)?.name || 'Missing', ext(id) ? `Ext ${ext(id).number}` : '')),
        row(tile('clock'), `Rings for ${g.ring_seconds}s`, 'All phones ring at once'),
        row(tile('more'), 'If nobody answers', destText(g.failover), btn('Change', after(() => changeFailover(g))))));
      groups.push(h('div', { class: 'row mt' }, h('a', { class: 'btn small', href: '#/ringgroups' }, 'Edit ring group')));
    } else if (n.type === 'extension') {
      groups.push(h('div', { class: 'group' }, row(tile('clock'), `Rings for ${F.ring_seconds}s`, ext(n.d.target)?.extra ? (boxOf(ext(n.d.target)) ? `Then goes to ${boxOf(ext(n.d.target)).name} voicemail` : 'Then goes to voicemail') : 'Then hangs up')));
    } else if (n.type === 'playback') {
      groups.push(h('div', { class: 'group' }, row(tile('play'), 'Listen', null, playButton(() => `/api/media/${n.d.target}/audio`))));
    }
    if (n.change && !n.root) {
      groups.unshift(h('div', { class: 'group' }, row(tile('route'), n.edge ? `Branch: ${n.digit ? 'key ' + n.digit + ' · ' : ''}${n.edge}` : 'Calls arrive here', 'Send them somewhere else instead', btn('Change', after(n.change)))));
    }
    body.append(...groups);
    await modal(n.title, body, { cls: 'inspect-sheet', init: (c2) => { ctrl = c2; } });
  }

  // ---------- map ----------
  let map = null;
  const drawMap = (host) => {
    map = createMap({ roots, key: 'flow', lit, forceOpen: !!callTrace, onOpen: inspect, findLabel: 'Find a menu, phone or number', findPlaceholder: 'Menu, phone, number…',
      onList: () => { localStorage.setItem('flowView', 'list'); route(); },
      afterDraw: () => {
        const reopen = sessionStorage.getItem('flowReopen');
        if (reopen) { sessionStorage.removeItem('flowReopen'); const n = nodesByKey.get(reopen); if (n) setTimeout(() => inspect(n), 50); }
      } });
    map.draw(host);
  };
  const focusNode = (id) => map?.focusNode(id);

  async function addSheet() {
    let ctrl;
    const item = (ic, t, sub, fn) => h('button', { class: 'group-row link', type: 'button', onclick: async () => { ctrl.close(null); await fn(); } },
      tile(ic), h('div', { class: 'gt' }, h('div', { class: 't' }, t), h('div', { class: 'muted small-text' }, sub)), h('span', { class: 'go' }, icon('chevron')));
    await modal('Add', h('div', { class: 'group' },
      item('phone', 'Phone number', 'Where calls to one of your numbers go', newNumber),
      item('tree', 'Call menu', '“Press 1 for…”, with submenus', async () => { const m = await editMenu(null); if (m) { toast('Menu created — connect it from a number or key'); route(); } }),
      item('clock', 'Schedule', 'Open hours vs. after hours, holidays', async () => { const t = await editRule(null); if (t) { toast('Schedule created'); route(); } })), { init: (c2) => { ctrl = c2; } });
  }

  // ---------- list (accessible alternative to the map) ----------
  function drawList(host) {
    host.append(h('div', { class: 'row flow-tools' },
      h('button', { class: 'btn small', type: 'button', onclick: () => { localStorage.setItem('flowView', 'map'); route(); } }, icon('tree'), 'Show as a map'),
      h('button', { class: 'btn small', type: 'button', onclick: addSheet }, icon('plus'), 'Add'),
      h('span', { class: 'muted small-text' }, `Server time ${F.server_time}`)));
    const item = (n) => {
      const li = h('li', { class: 'br' },
        n.edge ? h('div', { class: 'edge' + (n.live ? ' live' : '') }, h('span', { class: 'edge-label' }, n.digit ? h('kbd', { class: 'key' }, n.digit) : null, n.edge)) : null,
        h('button', { class: 'node lnode' + (n.ref ? ' ref' : ''), type: 'button', onclick: () => (n.ref ? null : inspect(n)) },
          h('div', { class: 'node-main' }, tile(n.missing ? 'hangup' : n.ic), h('div', { class: 'node-text' }, h('div', { class: 'node-title' }, n.title), n.sub ? h('div', { class: 'node-sub' }, n.sub) : null),
            n.ref ? null : h('span', { class: 'go' }, icon('chevron')))));
      if (n.kids.length) li.append(h('ul', { class: 'kids' }, n.kids.map(item)));
      return li;
    };
    host.append(h('div', { class: 'flow' }, roots.map((r) => h('div', { class: 'flow-root' },
      h('button', { class: 'node root lnode', type: 'button', onclick: () => inspect(r) }, h('div', { class: 'node-main' }, tile(r.ic),
        h('div', { class: 'node-text' }, h('div', { class: 'node-title mono-title' }, r.title), h('div', { class: 'node-sub' }, r.sub)))),
      h('ul', { class: 'kids' }, r.kids.map(item))))));
  }

  // ---------- simple setups read as a sentence ----------
  // story follows a destination while it's only "ring this, then that". A menu,
  // schedule or anything else needs the map, and gives null.
  function story(d, depth = 0) {
    if (!d || d.type === 'hangup') return { steps: [], end: 'hang up' };
    if (depth > 3) return null;
    const e = ext(d.target);
    if (d.type === 'voicemail') {
      const m = mbox(d.target) || boxOf(e);
      return m ? { steps: [], end: `go to the ${m.name} mailbox`, vm: true } : e ? { steps: [], end: `go to ${e.name}’s voicemail`, vm: true } : null;
    }
    if (d.type === 'extension') return e ? { steps: [[`ring ${e.name}`, `#/person/${e.id}`]], end: e.extra ? (boxOf(e) ? `go to the ${boxOf(e).name} mailbox` : `go to ${e.name}’s voicemail`) : 'hang up', vm: !!e.extra, add: e.extra ? null : () => voicemailFor(e) } : null;
    if (d.type !== 'ringgroup') return null;
    const g = byId('ringgroups', d.target);
    const next = g && story(g.failover, depth + 1);
    return next ? { ...next, steps: [[`ring ${g.name}`, '#/ringgroups', g.members.map((id) => ext(id)?.name).filter(Boolean)], ...next.steps], add: next.vm ? null : next.add || (() => voicemailAfter(g)) } : null;
  }
  async function voicemailFor(e) {
    const full = (await api('GET', '/extensions')).find((x) => x.id === e.id);
    save(() => api('PUT', '/extensions/' + e.id, { ...strip(full), voicemail: true }));
  }
  async function voicemailAfter(g) {
    const boxes = [...F.mailboxes.map((m) => ({ id: m.id, name: `${m.name} · ${m.number}` })), ...F.extensions.filter((e) => e.extra)];
    if (!boxes.length) { toast('Nobody has voicemail yet. Open someone in People & rooms and turn it on.', true); return; }
    const f = form([{ key: 'box', label: 'Whose voicemail should take the message?', type: 'select', options: boxes.map((e) => [e.id, e.name]) }], {});
    const ok = await modal('Add voicemail', f.el, { saveLabel: 'Add', onSave: async () => f.values() });
    if (ok) save(() => api('PUT', `/ringgroups/${g.id}`, { number: g.number, name: g.name, members: g.members, ring_seconds: g.ring_seconds, failover: { type: 'voicemail', target: ok.box, number: '' } }));
  }
  function drawSimple(host, stories) {
    for (const [r, st] of stories) {
      const who = r.inbound.did === 'any' ? (stories.length > 1 ? 'Calls to any other number ' : 'Calls ') : `Calls to ${prettyNumber(r.inbound.did)} `;
      const names = st.steps.flatMap((x) => x[2] || []);
      host.append(h('div', { class: 'card story' },
        h('p', { class: 'story-line' }, who, st.steps.map(([t, href], i) => [i ? ', then ' : '', h('a', { href }, t)]), st.steps.length ? ', then ' : '', st.end, '.'),
        names.length ? h('p', { class: 'muted' }, `That’s ${names.length > 1 ? names.slice(0, -1).join(', ') + ' and ' : ''}${names[names.length - 1]}.`) : null,
        h('div', { class: 'row' }, h('button', { class: 'btn', type: 'button', onclick: r.kids[0].change }, 'Change who rings'),
          st.add ? h('button', { class: 'btn', type: 'button', onclick: st.add }, icon('voicemail'), 'Add voicemail') : null,
          h('button', { class: 'btn plain', type: 'button', onclick: () => editNumber(r.inbound) }, 'Edit number'))));
    }
    host.append(h('p', { class: 'muted' }, 'Want open hours or a “press 1 for…” menu? Press Add. ', h('button', { class: 'linkbtn', type: 'button', onclick: () => { sessionStorage.setItem('flowShow', 'map'); route(); } }, 'Show this as a map')));
  }

  // ---------- page ----------
  const pickSide = (k) => { sessionStorage.setItem('flowSide', k); sessionStorage.removeItem('flowCam'); route(); };
  const addBtn = h('button', { class: 'btn primary', type: 'button', 'aria-label': 'Add a number, menu or schedule', onclick: addSheet }, icon('plus'), 'Add');
  header(c, 'Where calls go', null, ...(side === 'in' && roots.length ? [addBtn] : []));
  c.append(h('div', { class: 'tabs', role: 'group', 'aria-label': 'Which calls' }, [['in', 'Coming in'], ['out', 'Going out'], ...(houseCount || side === 'house' ? [['house', 'Star codes']] : [])].map(([k, l]) =>
    h('button', { type: 'button', class: k === side ? 'active' : '', 'aria-pressed': k === side ? 'true' : 'false', onclick: () => pickSide(k) }, l))));
  if (side === 'out') { outgoingView(c, F, { route }); return; }
  const stories = side === 'in' && roots.length && roots.length <= 3 && roots.every((r) => r.inbound) ? roots.map((r) => [r, story(r.inbound.dest)]) : [];
  const simple = stories.length > 0 && stories.every((x) => x[1]);
  const asMap = simple && sessionStorage.getItem('flowShow') === 'map';
  if (!simple || asMap) c.append(h('div', { class: 'explain' }, icon(side === 'in' ? 'phone' : 'hash'), h('p', {}, side === 'in'
    ? (roots.length ? 'Follow the lines down to see what a caller reaches. Tap anything to change it.' : 'When someone calls your number, the call arrives on your phone line. Choose what rings.')
    : ['Short numbers you dial from a phone in the house. Add more under ', h('a', { href: '#/featurecodes' }, 'Star codes'), '.'])));
  if (!roots.length) {
    if (side === 'house') { c.append(h('div', { class: 'card empty' }, 'None yet.')); return; }
    const hasLine = F.lines.some((l) => l.enabled);
    c.append(h('div', { class: 'card flow-intro' }, tile('phone', true),
      h('div', {}, h('b', {}, 'Incoming calls don’t ring anything yet'), h('p', { class: 'muted' }, hasLine ? 'Start simple: have every call ring one phone or a group. You can add open hours or a “press 1 for…” menu later.' : 'You’ll also need a phone line, which is what carries calls in and out.'),
        h('button', { class: 'btn primary mt', type: 'button', onclick: newNumber }, 'Choose what rings'), hasLine ? null : h('a', { class: 'btn mt', href: '#/trunks' }, 'Connect a phone line'))));
    return;
  }
  if (!F.lines.some((l) => l.enabled)) c.append(h('div', { class: 'note warn mb' }, h('b', {}, 'No phone line is connected, '), 'so nobody can call in yet. ', h('a', { href: '#/trunks' }, 'Connect one')));
  if (callTrace) {
    traceCall();
    c.append(traceBanner());
    drawMap(c);
    map.stage.classList.add('tracing');
    const first = [...lit.keys()].find((u) => !map.byUid.get(u)?.root) || [...lit.keys()][0];
    if (first) setTimeout(() => focusNode(first), 60);
    return;
  }
  if (simple && !asMap) { drawSimple(c, stories); return; }
  if (asMap) c.append(h('button', { class: 'linkbtn mb', type: 'button', onclick: () => { sessionStorage.removeItem('flowShow'); route(); } }, 'Back to the short version'));
  if (localStorage.getItem('flowView') === 'list') drawList(c); else drawMap(c);
}
