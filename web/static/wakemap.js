// The wake-up call path, drawn and edited as a map like Call flow: the
// wake-up code, then every step a caller goes through (greeting, menus,
// entering the time, AM/PM, confirm, who calls back, ring or speaker,
// goodbye). Tap a step to change it, add the step after it, or remove it.
import { h, api, modal, form, toast, attempt, confirmBox, icon, tile, clear } from './ui.js';
import { playButton, ttsSheet } from './voice.js';
import { createMap } from './mapview.js';

const KEYS = '1234567890*#'.split('');
const SPOKEN = { '*': 'star', '#': 'pound' };

// kind: [label, icon, default name, what it does]
export const KINDS = {
  play: ['Play a recording', 'wave', 'Greeting', 'Plays a recording, then goes on'],
  menu: ['Menu', 'tree', 'Menu', 'Keys lead to different steps'],
  time: ['Enter the time', 'clock', 'Enter the time', 'Four digits, like 0730'],
  ampm: ['AM or PM?', 'clock', 'AM or PM?', '1 = AM, 2 = PM'],
  repeat: ['Repeat?', 'refresh', 'Repeat?', '1 once, 2 daily, 3 weekdays'],
  confirm: ['Confirm', 'check', 'Confirm', 'Saves the call and reads the time back'],
  sound: ['Who calls back?', 'star', 'Who calls back?', 'Keys choose a character or music'],
  delivery: ['Ring or speaker?', 'speaker', 'Ring or speaker?', 'Keys choose ring or speaker'],
  review: ['Hear my calls', 'list', 'Hear my calls', 'Reads back the calls set'],
  cancel: ['Cancel my calls', 'x', 'Cancel my calls', 'Cancels this phone’s calls'],
  goodbye: ['Goodbye', 'hangup', 'Goodbye', 'Plays goodbye and hangs up'],
};
const hasKeys = (k) => k === 'menu' || k === 'sound' || k === 'delivery';
const newID = () => [...crypto.getRandomValues(new Uint8Array(8))].map((b) => b.toString(16).padStart(2, '0')).join('');
const newStep = (kind) => ({ id: newID(), kind, name: KINDS[kind][2], next: '',
  options: kind === 'delivery' ? [{ digit: '1', delivery: 'ring' }, { digit: '2', delivery: 'speaker' }] : kind === 'menu' || kind === 'sound' ? [] : undefined });

// What a step with keys says, drafted from its keys.
export function stepDraft(st, flow, L) {
  const opts = [...(st.options || [])].sort((a, b) => KEYS.indexOf(a.digit) - KEYS.indexOf(b.digit));
  const byId = (id) => flow.steps.find((x) => x.id === id);
  return opts.map((o) => {
    const k = SPOKEN[o.digit] || o.digit;
    if (st.kind === 'sound') {
      if (o.music) return `Press ${k} to wake up to ${L.moh.find((m) => m.id === o.music)?.name || 'music'}.`;
      return `Press ${k} for ${L.characters.find((c) => c.id === o.character)?.name || 'a wake-up voice'}.`;
    }
    if (st.kind === 'delivery') return o.delivery === 'speaker' ? `Press ${k} to have it come on over the speaker.` : `Press ${k} to ring your phone.`;
    const t = byId(o.next);
    const say = { time: 'to set a wake-up call', ampm: 'to set a wake-up call', review: 'to hear your wake-up calls', cancel: 'to cancel your wake-up calls', goodbye: 'to hang up' }[t?.kind];
    return `Press ${k} ${say || 'for ' + (t?.name || 'more choices')}.`;
  }).join(' ');
}
const stale = (st, flow, L) => !!(hasKeys(st.kind) && st.greeting_from && st.prompt && st.greeting_from !== stepDraft(st, flow, L));

export async function wakePathMap(c, ctx) {
  const { L, route, mediaSelect } = ctx;
  const got = await api('GET', '/wakeup/flow');
  const flow = { start: got.start, steps: got.steps.map((s) => ({ ...s, options: s.options || [] })) };
  const step = (id) => flow.steps.find((s) => s.id === id);
  const byId = (list, id) => L[list].find((x) => x.id === id);
  const save = async (f, msg) => {
    const out = await attempt(() => api('PUT', '/wakeup/flow', { start: f.start, steps: f.steps }), msg);
    if (out) route();
    return out;
  };
  const copy = () => structuredClone(flow);

  // ---------- nodes ----------
  let uid = 0;
  const nodesByKey = new Map();
  const seen = new Set();
  const make = (o) => ({ uid: 'w' + (uid++), kids: [], ...o });
  const sub = (st) => {
    const [, , , what] = KINDS[st.kind] || [];
    if (hasKeys(st.kind)) return `${KINDS[st.kind][0] === st.name ? '' : KINDS[st.kind][0] + ' · '}${st.options.length} key${st.options.length === 1 ? '' : 's'}`;
    return what;
  };
  const end = (digit) => make({ ic: 'hangup', title: 'Hang up', sub: 'The call ends', digit, endNode: true });
  function stepNode(id, digit, edge) {
    const st = step(id);
    if (!st) return end(digit);
    const key = 'step:' + id;
    if (seen.has(key)) return make({ ref: key, ic: 'back', title: `Back to ${st.name || KINDS[st.kind][0]}`, sub: 'Shown above', digit, edge });
    seen.add(key);
    const n = make({ key, st, ic: KINDS[st.kind]?.[1] || 'tree', title: st.name || KINDS[st.kind]?.[0] || st.kind, sub: sub(st), digit, edge, status: stale(st, flow, L) ? 'warn' : '' });
    nodesByKey.set(key, n);
    if (st.kind === 'menu') {
      n.kids = [...st.options].sort((a, b) => KEYS.indexOf(a.digit) - KEYS.indexOf(b.digit)).map((o) => stepNode(o.next, o.digit));
    } else if (st.kind === 'sound' || st.kind === 'delivery') {
      n.kids = [...st.options].sort((a, b) => KEYS.indexOf(a.digit) - KEYS.indexOf(b.digit)).map((o) => {
        if (st.kind === 'delivery') return make({ opt: o, parent: st, ic: o.delivery === 'speaker' ? 'speaker' : 'bolt', title: o.delivery === 'speaker' ? 'On the speaker' : 'Ring the phone', sub: 'Comes on by itself', digit: o.digit });
        const ch = o.character ? byId('characters', o.character) : null, m = o.music ? byId('moh', o.music) : null;
        return make({ opt: o, parent: st, ic: m ? 'music' : 'star', title: ch?.name || (m ? m.name : 'Missing'), sub: m ? 'Music only' : 'Calls back', missing: !ch && !m, digit: o.digit });
      });
      if (n.kids[0] && st.kind === 'delivery') n.kids.forEach((k) => { k.sub = k.opt.delivery === 'speaker' ? 'Comes on by itself' : 'You answer it'; });
      // The step after the choices hangs below all of them.
      n.join = st.next ? stepNode(st.next) : end();
      n.join.edge = 'then';
      if (!n.kids.length) { n.kids = [n.join]; n.join = null; }
    } else if (st.kind !== 'goodbye') {
      n.kids = [st.next ? stepNode(st.next) : end()];
    }
    return n;
  }
  const roots = [make({ root: true, isStart: true, ic: 'hash', title: 'Wake-up code', sub: 'Callers start here', kids: [stepNode(flow.start)] })];
  for (const st of flow.steps) if (!seen.has('step:' + st.id)) roots.push(make({ root: true, loose: true, ic: 'link', title: 'Not used yet', sub: st.name, kids: [stepNode(st.id)] }));

  // ---------- editing ----------
  // Where a step can go: another step, hang up, or a new step of some kind.
  const goOptions = (exclude) => [['', 'Hang up'], ...flow.steps.filter((s) => s.id !== exclude).map((s) => [s.id, s.name || KINDS[s.kind][0]]),
    ...Object.entries(KINDS).map(([k, v]) => ['new:' + k, `New step: ${v[0]}`])];
  const goSelect = (value, exclude, label) => {
    const sel = h('select', { 'aria-label': label }, goOptions(exclude).map(([v, t]) => h('option', { value: v }, t)));
    sel.value = value || '';
    return sel;
  };
  // Resolve "new:<kind>" choices into real steps added to f.
  const resolve = (f, v) => {
    if (!v.startsWith('new:')) return v;
    const ns = newStep(v.slice(4));
    f.steps.push(ns);
    return ns.id;
  };

  async function editStep(st0) {
    const f = copy();
    const st = f.steps.find((s) => s.id === st0.id);
    const obj = { name: st.name, prompt: st.prompt || '' };
    const keyRows = st.options.map((o) => ({ ...o }));
    const keysBox = h('div');
    const drawKeys = () => {
      clear(keysBox);
      keyRows.forEach((o, i) => {
        const d = h('select', { 'aria-label': 'Key', onchange: () => { o.digit = d.value; } }, KEYS.map((x) => h('option', { value: x }, x))); d.value = o.digit;
        let what;
        if (st.kind === 'menu') {
          what = goSelect(o.next, st.id, 'Goes to'); what.onchange = () => { o.next = what.value; };
        } else if (st.kind === 'sound') {
          what = h('select', { 'aria-label': 'Plays' }, L.characters.map((x) => h('option', { value: 'c:' + x.id }, x.name)), L.moh.map((m) => h('option', { value: 'm:' + m.id }, `Music: ${m.name}`)));
          what.value = o.music ? 'm:' + o.music : 'c:' + (o.character || L.characters[0]?.id || '');
          const set = () => { const [t, id] = what.value.split(':'); o.character = t === 'c' ? id : ''; o.music = t === 'm' ? id : ''; };
          what.onchange = set; set();
        } else {
          what = h('select', { 'aria-label': 'Does' }, h('option', { value: 'ring' }, 'Ring the phone'), h('option', { value: 'speaker' }, 'Come on by itself on the speaker'));
          what.value = o.delivery || 'ring'; what.onchange = () => { o.delivery = what.value; };
          o.delivery = what.value;
        }
        keysBox.append(h('div', { class: 'row ordrow' }, 'Press', d, what, h('button', { class: 'btn small danger', type: 'button', 'aria-label': 'Remove this key', onclick: () => { keyRows.splice(i, 1); drawKeys(); } }, '✕')));
      });
      const free = KEYS.find((k) => !keyRows.some((r) => r.digit === k));
      if (free) keysBox.append(h('button', { class: 'btn small', type: 'button', onclick: () => { keyRows.push({ digit: free, next: st.kind === 'menu' ? 'new:play' : '' }); drawKeys(); } }, icon('plus'), 'Add a key'));
    };
    drawKeys();
    const then = goSelect(st.next, st.id, 'Then');
    const specs = [{ key: 'name', label: 'Name', placeholder: KINDS[st.kind][2] },
      mediaSelect(hasKeys(st.kind) ? 'Recording (lists the keys)' : 'Recording', 'prompt', 'prompt',
        hasKeys(st.kind) ? 'Write from choices drafts it from the keys below.' : 'Blank uses the standard recording for this step.',
        () => ({ name: st.name || KINDS[st.kind][2], draft: hasKeys(st.kind) ? () => stepDraft({ ...st, options: keyRows.map((o) => ({ ...o, next: o.next?.startsWith('new:') ? '' : o.next })) }, f, L) : null, onDraft: (t) => { st.greeting_from = t; } }))];
    const fm = form(specs, obj);
    const body = h('div', {}, h('p', { class: 'muted' }, KINDS[st.kind][3] + '.'), fm.el,
      hasKeys(st.kind) ? h('div', { class: 'field' }, h('label', {}, 'Keys'), keysBox) : null,
      st.kind === 'menu' || st.kind === 'goodbye' ? null : h('div', { class: 'field' }, h('label', {}, 'Then'), then,
        st.kind === 'sound' || st.kind === 'delivery' ? h('div', { class: 'hint' }, 'Where every key goes next.') : null));
    await modal(`Edit ${st.name || KINDS[st.kind][0]}`, body, { wide: hasKeys(st.kind), onSave: async () => {
      const v = fm.values();
      st.name = v.name || KINDS[st.kind][2]; st.prompt = v.prompt || '';
      if (hasKeys(st.kind)) {
        if (st.kind === 'menu' && keyRows.some((o) => !o.next)) throw new Error('Choose where each key goes. To end the call, add a Goodbye step.');
        st.options = keyRows.map((o) => ({ digit: o.digit, ...(st.kind === 'menu' ? { next: resolve(f, o.next) } : {}),
          ...(o.character ? { character: o.character } : {}), ...(o.music ? { music: o.music } : {}), ...(st.kind === 'delivery' ? { delivery: o.delivery } : {}) }));
      }
      if (st.kind !== 'menu' && st.kind !== 'goodbye') st.next = resolve(f, then.value);
      if (!st.prompt) delete st.greeting_from;
      return save(f, 'Saved');
    } });
  }

  async function addAfter(st0) {
    let ctrl;
    const pick = (kind) => async () => {
      ctrl.close(null);
      const f = copy();
      const st = f.steps.find((s) => s.id === st0.id);
      const ns = newStep(kind);
      ns.next = st.next || '';
      st.next = ns.id;
      f.steps.push(ns);
      sessionStorage.setItem('wakeOpen', ns.id); // open it once the map is drawn again
      if (!await save(f, `${KINDS[kind][0]} added`)) sessionStorage.removeItem('wakeOpen');
    };
    await modal('Add the next step', h('div', { class: 'group' }, Object.entries(KINDS).map(([k, [label, ic, , what]]) =>
      h('button', { class: 'group-row link', type: 'button', onclick: pick(k) }, tile(ic), h('div', { class: 'gt' }, h('div', { class: 't' }, label), h('div', { class: 'muted small-text' }, what))))),
    { init: (x) => { ctrl = x; } });
  }

  async function removeStep(st) {
    if (flow.steps.length === 1) { toast('The path needs at least one step.', true); return; }
    if (!await confirmBox(`Remove “${st.name || KINDS[st.kind][0]}”? Whatever led here goes on to the step after it instead.`, 'Remove')) return;
    const f = copy();
    const bridge = st.next || '';
    f.steps = f.steps.filter((s) => s.id !== st.id);
    if (f.start === st.id) f.start = bridge || f.steps[0].id;
    for (const s of f.steps) {
      if (s.next === st.id) s.next = bridge;
      s.options = (s.options || []).map((o) => (o.next === st.id ? { ...o, next: bridge } : o)).filter((o) => s.kind !== 'menu' || o.next);
    }
    save(f, 'Removed');
  }

  async function updateGreeting(st) {
    const cur = byId('media', st.prompt);
    const text = stepDraft(st, flow, L);
    const md = await ttsSheet({ title: 'Update the recording', text, voice: cur?.voice, style: cur?.style, name: cur?.name || st.name, fixedCategory: 'prompt', replace: cur?.id || '', replaceName: cur?.name || '' });
    if (!md) return;
    const f = copy();
    Object.assign(f.steps.find((s) => s.id === st.id), { prompt: md.id, greeting_from: text });
    save(f, 'Recording updated');
  }

  // ---------- detail sheet ----------
  const row = (left, title, s2, ...right) => h('div', { class: 'group-row' }, left, h('div', { class: 'gt' }, h('div', { class: 't' }, title), s2 ? h('div', { class: 'muted small-text' }, s2) : null), ...right);
  const btn = (label, fn, cls = '') => h('button', { class: 'btn small ' + cls, type: 'button', onclick: fn }, label);
  async function open(n) {
    if (n.ref) { const t = nodesByKey.get(n.ref); if (t) map.focusNode(t.uid); return; }
    let ctrl;
    const after = (fn) => async () => { ctrl.close(null); await fn(); };
    if (n.isStart) {
      const sel = h('select', { 'aria-label': 'First step' }, flow.steps.map((s) => h('option', { value: s.id }, s.name || KINDS[s.kind][0])));
      sel.value = flow.start;
      const ok = await modal('Where callers start', h('div', { class: 'field' }, h('label', {}, 'First step'), sel,
        h('div', { class: 'hint' }, 'Callers dial the wake-up code (default *62) from any phone in the house.')), { onSave: async () => true });
      if (ok && sel.value !== flow.start) { const f = copy(); f.start = sel.value; save(f, 'First step changed'); }
      return;
    }
    if (n.opt || n.endNode) { const p = n.parent; if (p) return open(nodesByKey.get('step:' + p.id)); return; }
    const st = n.st;
    const rec = st.prompt ? byId('media', st.prompt) : null;
    const body = h('div', {},
      h('div', { class: 'group' },
        row(tile(KINDS[st.kind][1]), KINDS[st.kind][0], KINDS[st.kind][3]),
        row(tile('wave'), rec ? rec.name : 'Standard recording', rec ? 'Plays at this step' : 'Uses the general prompt or a built-in sound', rec ? playButton(() => `/api/media/${rec.id}/audio`) : null),
        stale(st, flow, L) ? row(tile('refresh'), 'Recording may be out of date', 'The keys changed since it was written', btn('Update', after(() => updateGreeting(st)))) : null),
      h('div', { class: 'row mt' }, btn('Edit', after(() => editStep(st)), 'primary'),
        hasKeys(st.kind) || st.kind === 'goodbye' ? null : btn('Add the next step', after(() => addAfter(st))),
        flow.start === st.id ? null : btn('Make it the first step', after(() => { const f = copy(); f.start = st.id; return save(f, 'First step changed'); })),
        btn('Remove', after(() => removeStep(st)), 'danger')));
    await modal(st.name || KINDS[st.kind][0], body, { init: (x) => { ctrl = x; } });
  }

  // ---------- page ----------
  c.append(h('div', { class: 'toolbar' },
    h('p', { class: 'muted grow' }, got.saved ? 'Follow the lines down to see every step a caller goes through. Tap a step to change it or add the next one.'
      : 'This is your wake-up setup laid out as steps. Change anything and it’s saved this way from then on.')));
  const map = createMap({ roots, key: 'wake', onOpen: open, findLabel: 'Find a step', findPlaceholder: 'Step name…',
    afterDraw: () => {
      const id = sessionStorage.getItem('wakeOpen');
      if (id) { sessionStorage.removeItem('wakeOpen'); const nd = nodesByKey.get('step:' + id); if (nd) setTimeout(() => open(nd), 50); }
    } });
  map.draw(c);
}

// ---------- Settings & prompts: write the general prompts in one voice ----------
export const PROMPT_LINES = [
  ['enter_time', 'Enter the time', 'Please enter the time for your wake-up call as four digits. For example, 0 6 3 0 for six thirty.'],
  ['am_pm', 'AM or PM?', 'Press 1 for A M, or 2 for P M.', 'Turns on the AM or PM question.'],
  ['repeat', 'Repeat?', 'Press 1 for just once, 2 for every day, or 3 for weekdays only.', 'Turns on the repeat question.'],
  ['confirmed', 'Confirmed', 'Your wake-up call is set for', 'The time is read out right after this.'],
  ['wake_menu', 'Wake menu', 'Good morning! Press 1 if you are up, or 2 to snooze.'],
  ['invalid', 'Invalid entry', 'Sorry, that is not a valid choice.'],
  ['cancelled', 'All calls cancelled', 'Your wake-up calls have been cancelled.'],
  ['none_set', 'No calls scheduled', 'You do not have any wake-up calls set.'],
  ['goodbye', 'Goodbye', 'Goodbye.'],
];

// writeAllPrompts asks for one voice and the words for each prompt, makes
// the recordings, and returns the new prompts (or null when cancelled).
// Slots already set are left alone unless ticked.
export async function writeAllPrompts(prompts, { voicePicker }) {
  const voice = voicePicker('');
  const rows = PROMPT_LINES.map(([key, label, text, note]) => {
    const on = h('input', { type: 'checkbox', 'aria-label': `Write ${label}` });
    on.checked = !prompts[key] && !note?.startsWith('Turns on');
    const ta = h('textarea', { rows: 2, 'aria-label': label }, text);
    return { key, label, on, ta, el: h('div', { class: 'field' },
      h('label', { class: 'check' }, on, ` ${label}`, prompts[key] ? h('span', { class: 'muted' }, ' · has a recording') : null),
      ta, note ? h('div', { class: 'hint' }, note) : null) };
  });
  const status = h('p', { class: 'muted', role: 'status' });
  const out = await modal('Write the prompts in one voice', h('div', {},
    h('div', { class: 'field' }, h('label', {}, 'Voice'), voice.el, h('div', { class: 'hint' }, 'Piper voices run on this box; others need their service set up under Voice studio.')),
    h('p', { class: 'muted' }, 'Ticked lines are recorded and used. Change any words first.'), ...rows.map((r) => r.el), status), {
    wide: true, saveLabel: 'Make recordings',
    onSave: async () => {
      const pick = rows.filter((r) => r.on.checked && r.ta.value.trim());
      if (!pick.length) throw new Error('Tick at least one line.');
      const next = { ...prompts };
      let i = 0;
      for (const r of pick) {
        status.textContent = `Recording ${++i} of ${pick.length}: ${r.label}…`;
        const p = await api('POST', '/tts/preview', { text: r.ta.value.trim(), voice: voice.get() });
        const m = await api('POST', '/tts/save', { id: p.id, name: `Wake-up — ${r.label}`, category: 'prompt' });
        next[r.key] = m.id;
      }
      return next;
    } });
  return out || null;
}
