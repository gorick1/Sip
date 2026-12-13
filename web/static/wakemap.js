// Wake-up call menus drawn as a map, like Call flow: the wake-up code at the
// top, the starting menu, its keys, and what each key leads to. Tap anything
// to change it. The list view (the old table) is still one tap away.
import { h, api, modal, form, toast, attempt, confirmBox, icon, tile, clear } from './ui.js';
import { playButton, ttsSheet } from './voice.js';
import { createMap } from './mapview.js';

const KEYS = '1234567890*#'.split('');
const SPOKEN = { '*': 'star', '#': 'pound' };
export const MENU_ACTIONS = [['character', 'Choose character'], ['menu', 'Go to menu'], ['review', 'Hear my calls'], ['cancel_all', 'Cancel my calls'], ['hangup', 'Hang up']];

// The greeting "Write from choices" drafts from a menu's keys.
export function wakeMenuDraft(m, L) {
  const opts = [...(m.options || [])].sort((a, b) => KEYS.indexOf(a.digit) - KEYS.indexOf(b.digit));
  if (!opts.length) return '';
  const say = opts.map((o) => {
    const k = SPOKEN[o.digit] || o.digit;
    switch (o.action) {
      case 'character': return `Press ${k} for ${L.characters.find((c) => c.id === o.target)?.name || 'a wake-up voice'}.`;
      case 'menu': return `Press ${k} for ${L.menus.find((x) => x.id === o.target)?.name || 'more choices'}.`;
      case 'review': return `Press ${k} to hear your wake-up calls.`;
      case 'cancel_all': return `Press ${k} to cancel your wake-up calls.`;
      default: return `Press ${k} to hang up.`;
    }
  });
  return ['Welcome to wake-up calls.', ...say].join(' ');
}

// True when the greeting was written from the keys and the keys changed since.
export const wakeGreetingStale = (m, L) => !!(m.greeting_from && m.greeting && L.media.find((x) => x.id === m.greeting)?.text && m.greeting_from !== wakeMenuDraft(m, L));

// The menu editor's fields, shared by the map and the list.
export function wakeMenuFields(obj, { L, mediaSelect, charOpts }) {
  const live = { rows: obj.options || [] };
  return [{ key: 'name', label: 'Name', placeholder: 'Main menu' },
    mediaSelect('Greeting (lists the options)', 'greeting', 'prompt', 'Write from choices drafts it from the keys below; you can change the wording before saving.',
      () => ({ name: obj.name || 'Wake-up menu', draft: () => wakeMenuDraft({ ...obj, options: live.rows }, L), onDraft: (t) => { obj.greeting_from = t; } })),
    { key: 'options', label: 'Options', type: 'custom', render: (v) => {
      const rows = (v || []).map((o) => ({ ...o })); live.rows = rows;
      const box = h('div');
      const draw = () => {
        clear(box);
        rows.forEach((o, i) => {
          const d = h('select', { 'aria-label': 'Key', onchange: () => { o.digit = d.value; } }, KEYS.map((x) => h('option', { value: x }, x))); d.value = o.digit;
          const tgt = h('select', { 'aria-label': 'Which', onchange: () => { o.target = tgt.value; } });
          const act = h('select', { 'aria-label': 'Does', onchange: () => { o.action = act.value; o.target = ''; fill(); } }, MENU_ACTIONS.map(([a, b]) => h('option', { value: a }, b))); act.value = o.action;
          const fill = () => {
            clear(tgt);
            const opts = o.action === 'character' ? charOpts() : o.action === 'menu' ? L.menus.filter((m) => m.id !== obj.id).map((m) => [m.id, m.name]) : null;
            tgt.hidden = !opts;
            (opts || []).forEach(([a, b]) => tgt.append(h('option', { value: a }, b)));
            if (opts) { if (!opts.some((x) => x[0] === o.target)) o.target = opts[0]?.[0] || ''; tgt.value = o.target; } else o.target = '';
          };
          fill();
          box.append(h('div', { class: 'row ordrow' }, 'Press', d, act, tgt, h('button', { class: 'btn small danger', type: 'button', 'aria-label': 'Remove this key', onclick: () => { rows.splice(i, 1); draw(); } }, '✕')));
        });
        const free = KEYS.find((k) => !rows.some((r) => r.digit === k)) || '1';
        box.append(h('button', { class: 'btn small', type: 'button', onclick: () => { rows.push({ digit: free, action: 'character', target: '' }); draw(); } }, icon('plus'), 'Add a key'));
      };
      draw();
      return { el: h('div', { class: 'field' }, h('label', {}, 'Keys'), box), get: () => rows };
    } }];
}

export async function wakeMenusMap(c, ctx) {
  const { L, route } = ctx;
  const w = await api('GET', '/wakeup/settings');
  const byId = (list, id) => L[list].find((x) => x.id === id);

  const editMenu = async (item) => {
    const obj = item ? structuredClone(item) : { name: '', greeting: '', options: [{ digit: '1', action: 'character', target: '' }] };
    const f = form(wakeMenuFields(obj, ctx), obj);
    const saved = await modal(item ? `Edit ${item.name}` : 'New menu', f.el, { onSave: () => {
      const body = { ...obj, ...f.values() }; delete body.id;
      return item ? api('PUT', `/menus/${item.id}`, body) : api('POST', '/menus', body);
    } });
    if (saved) { toast('Saved'); route(); }
    return saved;
  };
  const setRoot = (id) => attempt(() => api('PUT', '/wakeup/settings', { ...w, root_menu: id }), id ? 'Starting menu set' : 'Callers now go straight to entering a time').then(() => route());

  // What a character plays, e.g. "Recording + Morning mix".
  const charSub = (ch) => {
    if (!ch) return 'Character';
    const music = ch.music ? byId('moh', ch.music)?.name : '';
    const what = [ch.wake ? 'Recording' : 'Reads the time', music].filter(Boolean).join(' + ');
    return (w.intercom ? 'On speaker · ' : '') + what;
  };
  // ---------- nodes ----------
  let uid = 0;
  const nodesByKey = new Map();
  const ever = new Set();
  const make = (o) => ({ uid: 'w' + (uid++), kids: [], ...o });
  function menuNode(m, drawn, edge, digit) {
    const key = 'menu:' + m.id;
    if (drawn.has(key)) return make({ ref: key, ic: 'back', title: m.name, sub: 'Shown above', edge, digit });
    drawn.add(key); ever.add(m.id);
    const n = make({ key, menu: m, ic: 'tree', title: m.name, sub: `Menu · ${m.options.length} key${m.options.length === 1 ? '' : 's'}`, edge, digit, status: wakeGreetingStale(m, L) ? 'warn' : '' });
    if (!nodesByKey.has(key)) nodesByKey.set(key, n);
    const opts = [...m.options].sort((a, b) => KEYS.indexOf(a.digit) - KEYS.indexOf(b.digit));
    n.kids = opts.map((o) => {
      const label = MENU_ACTIONS.find((a) => a[0] === o.action)?.[1] || o.action;
      switch (o.action) {
        case 'character': { const ch = byId('characters', o.target); return make({ ch, ic: w.intercom ? 'speaker' : 'star', title: ch?.name || 'Missing character', sub: charSub(ch), missing: !ch, edge: label, digit: o.digit }); }
        case 'menu': { const sub = byId('menus', o.target); return sub ? menuNode(sub, drawn, label, o.digit) : make({ ic: 'tree', title: 'Missing menu', missing: true, edge: label, digit: o.digit }); }
        case 'review': return make({ ic: 'list', title: 'Hear my calls', sub: 'Reads back what’s set', edge: label, digit: o.digit });
        case 'cancel_all': return make({ ic: 'x', title: 'Cancel my calls', sub: 'Cancels them all', edge: label, digit: o.digit });
        default: return make({ ic: 'hangup', title: 'Hang up', edge: label, digit: o.digit });
      }
    });
    return n;
  }
  const roots = [];
  const rootMenu = byId('menus', w.root_menu);
  roots.push(make({ root: true, isStart: true, ic: 'hash', title: 'Wake-up code', sub: 'Callers start here',
    kids: [rootMenu ? menuNode(rootMenu, new Set(), '') : make({ ic: 'clock', title: 'Enter a time', sub: 'No menu: straight to the time' })] }));
  for (const m of L.menus.filter((x) => !ever.has(x.id))) roots.push(make({ root: true, loose: true, ic: 'link', title: 'Not used yet', sub: m.name, kids: [menuNode(m, new Set(), '')] }));

  // ---------- detail sheets ----------
  const row = (left, title, sub, ...right) => h('div', { class: 'group-row' }, left, h('div', { class: 'gt' }, h('div', { class: 't' }, title), sub ? h('div', { class: 'muted small-text' }, sub) : null), ...right);
  const btn = (label, fn, cls = '') => h('button', { class: 'btn small ' + cls, type: 'button', onclick: fn }, label);
  async function updateGreeting(m) {
    const cur = byId('media', m.greeting);
    const text = wakeMenuDraft(m, L);
    const md = await ttsSheet({ title: 'Update the greeting', text, voice: cur?.voice, style: cur?.style, name: cur?.name || `${m.name} — Greeting`,
      fixedCategory: 'prompt', replace: cur?.id || '', replaceName: cur?.name || '' });
    if (!md) return;
    const body = structuredClone(m); delete body.id; body.greeting = md.id; body.greeting_from = text;
    await attempt(() => api('PUT', `/menus/${m.id}`, body), 'Greeting updated');
    route();
  }
  async function open(n) {
    if (n.ref) { const t = nodesByKey.get(n.ref); if (t) map.focusNode(t.uid); return; }
    let ctrl;
    const after = (fn) => async () => { ctrl.close(null); await fn(); };
    if (n.isStart) {
      const sel = h('select', { 'aria-label': 'Starting menu' }, h('option', { value: '' }, 'None: go straight to entering a time'), L.menus.map((m) => h('option', { value: m.id }, m.name)));
      sel.value = w.root_menu || '';
      const ok = await modal('Where callers start', h('div', { class: 'field' }, h('label', {}, 'Starting menu'), sel,
        h('div', { class: 'hint' }, 'Callers dial the wake-up code (default *62) from any phone in the house.')), { onSave: async () => true });
      if (ok && sel.value !== (w.root_menu || '')) setRoot(sel.value);
      return;
    }
    if (n.menu) {
      const m = n.menu;
      const greet = m.greeting ? byId('media', m.greeting) : null;
      const body = h('div', {},
        h('div', { class: 'group' },
          row(tile('wave'), greet ? `Greeting: ${greet.name}` : 'No greeting yet', greet ? 'Callers hear this first' : 'Callers hear a beep, then press a key', greet ? playButton(() => `/api/media/${greet.id}/audio`) : null),
          wakeGreetingStale(m, L) ? row(tile('refresh'), 'Greeting may be out of date', 'The keys changed since it was written', btn('Update', after(() => updateGreeting(m)))) : null),
        h('div', { class: 'group-label' }, 'Keys'),
        h('div', { class: 'group' }, m.options.length ? n.kids.map((k) => row(h('kbd', { class: 'key' }, k.digit), k.title, k.edge)) : row(tile('plus'), 'No keys yet', 'Edit the menu to add one')),
        h('div', { class: 'row mt' }, btn('Edit menu', after(() => editMenu(m))),
          w.root_menu === m.id ? null : btn('Make it the starting menu', after(() => setRoot(m.id))),
          btn('Delete menu', after(async () => {
            if (!await confirmBox(`Delete the menu “${m.name}”?`)) return;
            await attempt(() => api('DELETE', `/menus/${m.id}`), 'Deleted'); route();
          }), 'danger')));
      await modal(m.name, body, { init: (x) => { ctrl = x; } });
      return;
    }
    if (n.ch) {
      const ch = n.ch, rec = ch.wake ? byId('media', ch.wake) : null, music = ch.music ? byId('moh', ch.music) : null;
      await modal(ch.name, h('div', {}, h('div', { class: 'group' },
          row(tile('wave'), rec ? rec.name : 'No recording', rec ? 'Plays when the call is answered' : 'Reads out the time instead', rec ? playButton(() => `/api/media/${rec.id}/audio`) : null),
          row(tile('music'), music ? `Then ${music.name}` : 'No music after it', music ? `For ${ch.music_minutes || 5} minutes; 1 = I’m up, 2 = snooze` : ''),
          row(tile(w.intercom ? 'speaker' : 'bolt'), w.intercom ? 'Comes on by itself on the speaker' : 'Rings the phone', 'Change it under Settings & prompts')),
        h('div', { class: 'row mt' }, btn('Edit in Characters', after(() => { sessionStorage.setItem('wakeTab', 'characters'); route(); })))), { init: (x) => { ctrl = x; } });
    }
  }

  // ---------- page ----------
  c.append(h('div', { class: 'toolbar' },
    h('p', { class: 'muted grow' }, 'Follow the lines down to see what a caller hears. Tap anything to change it.'),
    h('button', { class: 'btn', type: 'button', onclick: () => { localStorage.setItem('wakeView', 'list'); route(); } }, icon('list'), 'List'),
    h('button', { class: 'btn primary', type: 'button', onclick: async () => { const m = await editMenu(null); if (m && !w.root_menu) setRoot(m.id); } }, icon('plus'), 'New menu')));
  const map = createMap({ roots, key: 'wake', onOpen: open, findLabel: 'Find a menu or character', findPlaceholder: 'Menu or character…',
    onList: () => { localStorage.setItem('wakeView', 'list'); route(); } });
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
