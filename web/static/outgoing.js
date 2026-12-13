// Calls going out: what people dial → which line carries it → what number the
// other person sees. Shown as the "Going out" side of Where calls go.
import { h, clear, api, toast, modal, confirmBox, form, icon, tile, busy, rowMenu, drawer, prettyNumber } from './ui.js';

// Dial patterns in plain words. A rule is any mix of these; anything else is
// kept as a custom pattern under Advanced.
export const CALL_SETS = [
  { id: 'sos', label: 'Emergency (911)', hint: '911, and 933 to test your address', patterns: ['911', '933'] },
  { id: 'us', label: 'US and Canada', hint: '10-digit numbers, with or without the 1', patterns: ['NXXNXXXXXX', '1NXXNXXXXXX', '+1NXXNXXXXXX'] },
  { id: 'short', label: 'Short service numbers', hint: '988, 211, 311, 411, 511, 711 and 811', patterns: ['988', '211', '311', '411', '511', '711', '811'] },
  { id: 'intl', label: 'Other countries', hint: 'Numbers starting 011. These can be expensive', patterns: ['011.'] },
];

// splitPatterns sorts a rule's patterns into whole sets and leftovers.
export function splitPatterns(patterns) {
  const left = new Set(patterns);
  const sets = [];
  for (const s of CALL_SETS) {
    // The main pattern is enough: the others are just other ways to dial the same thing.
    if (s.id === 'short' ? s.patterns.every((p) => left.has(p)) : left.has(s.patterns[0])) { sets.push(s.id); s.patterns.forEach((p) => left.delete(p)); }
  }
  return { sets, custom: [...left] };
}
const isPlain = (p) => /^[+0-9*#]+$/.test(p);
export function dialWords(patterns) {
  const { sets, custom } = splitPatterns(patterns);
  return [...sets.map((id) => CALL_SETS.find((s) => s.id === id).label), ...custom.map((p) => (isPlain(p) ? p : `numbers like ${p}`))].join(', ');
}

export function outgoingView(c, F, { route }) {
  const line = (id) => F.lines.find((l) => l.id === id);
  const usable = F.lines.filter((l) => l.enabled && (l.kind === 'telnyx' || l.kind === 'generic'));
  const done = (msg) => { toast(msg); route(); };

  async function edit(r) {
    const { sets, custom } = splitPatterns(r ? r.patterns : CALL_SETS[1].patterns);
    const boxes = CALL_SETS.map((s) => [s, h('input', { type: 'checkbox', value: s.id, checked: sets.includes(s.id) })]);
    const f = form([
      { key: 'trunks', label: 'Use this line', type: 'order', options: F.lines.map((l) => [l.id, l.name]), hint: 'If the first line is down, the next one is tried.' },
      { key: 'name', label: 'Name for this rule', placeholder: 'Made for you if left blank', advanced: true },
      { key: 'custom', label: 'Other dialing patterns', type: 'list', advanced: true, hint: 'X is any digit, N is 2–9, Z is 1–9, and a dot means “anything after this”.' },
      { key: 'strip', label: 'Remove digits from the front', type: 'number', min: 0, max: 10, half: true, advanced: true },
      { key: 'prepend', label: 'Then add', placeholder: 'e.g. +1', half: true, advanced: true },
    ], r ? { ...r, custom } : { trunks: usable[0] ? [usable[0].id] : [], custom: [], strip: 0, prepend: '' });
    const body = h('div', {}, h('div', { class: 'field' }, h('label', {}, 'When someone dials'),
      h('div', { class: 'choice-list' }, boxes.map(([s, cb]) => h('label', { class: 'choice' }, cb, h('div', { class: 'grow' }, h('b', {}, s.label), h('div', { class: 'muted small-text' }, s.hint)))))), h('div', { class: 'mt' }, f.el));
    const ok = await modal(r ? 'Change outgoing rule' : 'New outgoing rule', body, { onSave: () => {
      const v = f.values();
      const on = boxes.filter(([, cb]) => cb.checked).map(([s]) => s);
      const patterns = [...new Set([...on.flatMap((s) => s.patterns), ...v.custom])];
      if (!patterns.length) throw new Error('Choose what people can dial.');
      if (!v.trunks.length) throw new Error('Choose a line to use.');
      const b = { name: v.name.trim() || on.map((s) => s.label.replace(/[()]/g, '')).join(', ').slice(0, 40) || 'Custom numbers', patterns, strip: v.strip || 0, prepend: v.prepend || '', trunks: v.trunks };
      return r ? api('PUT', '/outbound/' + r.id, b) : api('POST', '/outbound', b);
    } });
    if (ok) done('Saved — press Apply changes');
  }
  const remove = async (r) => {
    if (!await confirmBox(`Phones won’t be able to dial: ${dialWords(r.patterns)}.`, 'Remove')) return;
    try { await api('DELETE', '/outbound/' + r.id); done('Removed — press Apply changes'); } catch (e) { toast(e.message, true); }
  };
  const addSets = (ids) => (e) => busy(e.currentTarget, async () => {
    try {
      for (const id of ids) {
        const s = CALL_SETS.find((x) => x.id === id);
        await api('POST', '/outbound', { name: s.label.replace(/[()]/g, ''), patterns: s.patterns, strip: 0, prepend: '', trunks: [usable[0].id] });
      }
      done('Saved — press Apply changes');
    } catch (ex) { toast(ex.message, true); }
  });

  c.append(h('div', { class: 'explain' }, icon('forward'), h('p', {}, 'You don’t enter numbers here. Pick up any phone and dial; SipDeck looks at what was dialed and sends it out on your ', h('a', { href: '#/trunks' }, 'phone line'), ' (the “trunk”).')));

  if (!usable.length) {
    c.append(h('div', { class: 'card flow-intro' }, tile('cloud', true), h('div', {}, h('b', {}, 'No phone line yet'),
      h('p', { class: 'muted' }, 'Phones in the house can call each other, but not the outside world. Connect a line and this fills in.'),
      h('a', { class: 'btn primary mt', href: '#/trunks' }, 'Connect a phone line'))));
    if (!F.outbound.length) return;
  } else if (!F.outbound.length) {
    c.append(h('div', { class: 'card flow-intro' }, tile('forward', true), h('div', {}, h('b', {}, 'Calls can’t go out yet'),
      h('p', { class: 'muted' }, `“${usable[0].name}” is connected, but nothing is set to use it for outgoing calls.`),
      h('button', { class: 'btn primary mt', type: 'button', id: 'out-allow', onclick: addSets(['sos', 'us']) }, 'Allow 911, US and Canada'),
      h('button', { class: 'btn mt', type: 'button', onclick: () => edit(null) }, 'Choose myself'))));
    return;
  }
  if (!F.emergency && usable.length) {
    c.append(h('div', { class: 'note warn mb row' }, h('div', { class: 'grow' }, h('b', {}, '911 won’t work. '), 'No rule lets phones dial it.'), h('button', { class: 'btn small primary', type: 'button', id: 'out-911', onclick: addSets(['sos']) }, 'Allow 911')));
  }

  const arrow = () => h('span', { class: 'out-arrow', 'aria-hidden': 'true' }, icon('chevron'));
  const cell = (label, main, sub) => h('div', { class: 'out-cell' }, h('div', { class: 'out-label' }, label), h('div', { class: 'out-main' }, main), sub ? h('div', { class: 'muted small-text' }, sub) : null);
  c.append(h('div', { class: 'out-rules' }, F.outbound.map((r) => {
    const ls = r.trunks.map(line).filter(Boolean);
    const first = ls.find((l) => l.enabled);
    const rest = ls.filter((l) => l !== first && l.enabled);
    return h('div', { class: 'card out-rule' },
      cell('Someone dials', dialWords(r.patterns)), arrow(),
      cell('Goes out on', first ? first.name : 'No working line', first ? (rest.length ? `Then ${rest.map((l) => l.name).join(', ')} if it’s down` : null) : 'These calls fail'), arrow(),
      cell('They see', first?.caller_id ? prettyNumber(first.caller_id) : 'Whatever your provider sends', first ? null : ''),
      h('div', { class: 'out-act' }, h('button', { class: 'btn small', type: 'button', onclick: () => edit(r) }, 'Change'), rowMenu(r.name, [['Remove', () => remove(r), true]])));
  })));
  c.append(h('div', { class: 'row mt-xs' }, h('button', { class: 'btn small', type: 'button', onclick: () => edit(null) }, icon('plus'), 'Add a rule')));

  // Try it: ask the server what would happen. Never places a call.
  const num = h('input', { type: 'tel', id: 'try-num', placeholder: 'e.g. 555 234 5678', autocomplete: 'off' });
  const from = h('select', { id: 'try-from' }, F.extensions.map((e) => h('option', { value: e.id }, e.name)));
  const out = h('div', { id: 'try-out', 'aria-live': 'polite' });
  const go = h('button', { class: 'btn primary', type: 'submit' }, 'Check');
  c.append(h('div', { class: 'card mt' }, h('h3', {}, 'What happens if I dial…'), h('p', { class: 'muted small-text' }, 'This only checks. It doesn’t place a call.'),
    h('form', { class: 'try-row', onsubmit: (e) => { e.preventDefault(); busy(go, async () => {
      clear(out);
      try { const r = await api('GET', `/flow/try?number=${encodeURIComponent(num.value)}&from=${encodeURIComponent(from.value)}`); out.append(explain(r.number, r.result, from.selectedOptions[0]?.text || 'A phone')); } catch (ex) { out.append(h('div', { class: 'note warn' }, ex.message)); }
    }); } }, h('div', { class: 'field' }, h('label', { for: 'try-num' }, 'Number'), num), F.extensions.length ? h('div', { class: 'field' }, h('label', { for: 'try-from' }, 'From'), from) : null, go), out));

  const inside = F.extensions.filter((e) => F.inside_only.includes(e.id));
  c.append(drawer('Who can call out?', inside.length ? `Everyone except ${inside.map((e) => e.name).join(', ')}` : 'Everyone',
    h('p', {}, 'To stop a phone calling outside, open it under ', h('a', { href: '#/extensions' }, 'People & rooms'), ' and turn off “Can call outside numbers”. That phone can’t dial 911 either.'),
    h('p', {}, 'To show a different number for one person, set “Show this number when calling out” in the same place.')));
}

function explain(number, r, who) {
  const say = (cls, ...t) => h('div', { class: 'note ' + cls }, t);
  switch (r.kind) {
    case 'outside': return say('ok', h('b', {}, `Goes out on ${r.lines[0]}. `), `${prettyNumber(r.sends)} rings`, r.caller_id ? ` and sees ${prettyNumber(r.caller_id)}.` : '.', r.lines.length > 1 ? ` If that line is down, ${r.lines.slice(1).join(', ')} is tried.` : '');
    case 'blocked': return say('warn', h('b', {}, 'Blocked. '), `${who} isn’t allowed to call outside numbers.`);
    case 'noline': return say('warn', h('b', {}, 'The call fails. '), `“${r.name}” matches, but its phone line is turned off.`);
    case 'extension': return say('ok', h('b', {}, `Rings ${r.name}. `), 'It stays inside the house.');
    case 'group': return say('ok', h('b', {}, `Rings the group ${r.name}. `), 'It stays inside the house.');
    case 'mailbox': return say('ok', h('b', {}, `Opens the shared mailbox ${r.name}. `), 'It asks for the PIN.');
    case 'page': return say('ok', h('b', {}, `Announces on ${r.name}.`));
    case 'intercom': return say('ok', h('b', {}, `Opens the intercom on ${r.name}.`));
    case 'menu': return say('ok', h('b', {}, `Opens the menu ${r.name}.`));
    case 'door': return say('ok', h('b', {}, `Connects to ${r.name}.`));
    case 'code': return say('ok', h('b', {}, `Star code: ${r.name}.`));
    default: return say('warn', h('b', {}, 'Nothing happens. '), `No phone in the house is ${number}, and no outgoing rule covers it.`);
  }
}
