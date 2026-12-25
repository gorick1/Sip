// The house panel: one key per person or room with a lamp, like the line keys
// on a desk phone, and a short list of what needs somebody's attention.
import { h, clear, api, icon, busy, fmtTime, prettyNumber } from './ui.js';
import { playButton } from './voice.js';
import { blockCaller } from './people.js';
import { isNew, markSeen, wasSeen, callerName } from './voicemail.js';

const clock = (s) => (s >= 3600 ? `${Math.floor(s / 3600)}:${String(Math.floor(s / 60) % 60).padStart(2, '0')}:${String(s % 60).padStart(2, '0')}` : `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`);

// The numbers with at least one phone or app signed in.
export const connected = (s) => new Set((s.contacts || []).filter((x) => /^(avail|reachable|unknown|created)/i.test(x.status)).map((x) => x.endpoint));

function otherEnd(call, me) {
  const named = me.connected_label || me.connected_name || prettyNumber(me.connected);
  if (named) return named;
  const o = call.channels.find((x) => x !== me && x.number && x.number !== me.number);
  if (o) return (!o.endpoint?.startsWith('trunk-') && o.label) || o.name || prettyNumber(o.number);
  return call.direction === 'out' && /\d{3}/.test(me.exten || '') ? prettyNumber(me.exten) : '';
}

// What one person or room is doing: {lamp: busy|ringing|ready|off, text, since}
export function roomState(e, s, live) {
  if (!s.asterisk) return { lamp: 'off', text: 'Phone system is off' };
  const mine = [];
  for (const call of live?.calls || []) for (const ch of call.channels) if (ch.endpoint === e.number) mine.push([call, ch]);
  // Someone on one call while a second one rings is, first of all, on a call.
  mine.sort((a, b) => /^ring/i.test(a[1].state) - /^ring/i.test(b[1].state));
  if (mine.length) {
    const [call, me] = mine[0];
    const other = otherEnd(call, me);
    if (/^ringing$/i.test(me.state)) return { lamp: 'ringing', text: other ? `Ringing, ${other}` : 'Ringing', call: call.id };
    if (/^ring$/i.test(me.state) || (!me.bridged && /^(app)?dial$/i.test(me.app || ''))) return { lamp: 'busy', text: other ? `Calling ${other}` : 'Calling', call: call.id };
    if (!me.bridged && /voicemail/i.test(me.app || '')) return { lamp: 'busy', text: 'In voicemail', call: call.id };
    return { lamp: 'busy', text: other ? `Talking to ${other}` : 'On a call', call: call.id, since: Date.now() - me.seconds * 1000 };
  }
  return connected(s).has(e.number) ? { lamp: 'ready', text: 'Ready' } : { lamp: 'off', text: 'Not connected' };
}

const stateText = (st) => st.text + (st.since ? `, ${clock(Math.max(0, Math.round((Date.now() - st.since) / 1000)))}` : '');

// A key that is updated in place, so focus and taps survive a refresh.
export function roomKey(e, { link = true } = {}) {
  const text = h('span', { class: 'key-state' });
  const el = h(link ? 'a' : 'div', { class: 'linekey', href: link ? '#/person/' + e.id : null, 'data-ext': e.number },
    h('span', { class: 'lamp', 'aria-hidden': 'true' }), h('span', { class: 'key-text' }, h(link ? 'span' : 'h1', { class: 'key-name' }, e.name), text), h('span', { class: 'ext', 'aria-label': `Number ${e.number}` }, e.number));
  let now = null;
  const tick = () => { if (now) { const t = stateText(now); if (text.textContent !== t) text.textContent = t; } };
  return { el, tick, set: (st) => { now = st; el.dataset.lamp = st.lamp; tick(); } };
}

// Redraws clocks once a second for as long as the page is on screen.
export function everySecond(el, fn) {
  let shown = false;
  const t = setInterval(() => { if (el.isConnected) { shown = true; fn(); } else if (shown) clearInterval(t); }, 1000);
}

export function headline(exts, states, s) {
  if (!exts.length) return 'Add your first person or room';
  if (!s.asterisk) return 'The phone system is off';
  const on = exts.filter((e) => states.get(e.number).lamp === 'busy');
  const ring = exts.filter((e) => states.get(e.number).lamp === 'ringing');
  if (on.length === 1) return `${on[0].name} is on a call`;
  if (on.length === 2) return states.get(on[0].number).call === states.get(on[1].number).call ? `${on[0].name} and ${on[1].name} are talking` : `${on[0].name} and ${on[1].name} are on calls`;
  if (on.length) return `${on.length} phones are on calls`;
  if (ring.length) return ring.length === 1 ? `${ring[0].name} is ringing` : `${ring.length} phones are ringing`;
  return 'Nobody is on the phone';
}

// "Your number, (555) 010-0100, is working. 5 calls today, 2 missed."
export function lineSentence(trunks, s) {
  const lines = trunks.filter((t) => t.enabled && (t.kind === 'telnyx' || t.kind === 'generic'));
  const out = [];
  const bad = lines.filter((t) => t.register && s.registrations?.['trunk-' + t.id] !== 'Registered');
  const fix = h('a', { href: '#/trunks' }, 'Check the line');
  if (!s.asterisk) out.push('Calls can’t be made or received until it’s back. ');
  else if (!lines.length) out.push('No outside number yet, so phones can only call each other. ', h('a', { href: '#/trunks' }, 'Connect a number'), '. ');
  else if (lines.length === 1) {
    const num = prettyNumber(lines[0].caller_id_num);
    const what = num ? `Your number, ${num},` : `Your line, ${lines[0].name},`;
    out.push(bad.length ? [`${what} isn’t connected. `, fix, '. '] : `${what} is ${lines[0].register ? 'working' : 'set up'}. `);
  } else out.push(bad.length ? [`${bad.length} of your ${lines.length} phone lines ${bad.length === 1 ? 'isn’t' : 'aren’t'} connected. `, fix, '. '] : `All ${lines.length} phone lines are ready. `);
  const t = s.today;
  if (t?.total) out.push(h('a', { href: '#/calls' }, `${t.total} ${t.total === 1 ? 'call' : 'calls'} today${t.missed ? `, ${t.missed} missed` : ''}`), '.');
  if (t?.ai_missed) out.push(` The AI couldn’t answer ${t.ai_missed} ${t.ai_missed === 1 ? 'call' : 'calls'} today. It went to its backup step.`);
  return out;
}

// ---------------- for you to look at ----------------

export function attention(box, { s, exts, phones, messages, missed, apply, route }) {
  clear(box);
  const rows = [];
  const row = (kind, ic, title, sub, ...acts) => {
    const el = h('li', { class: 'attn attn-' + kind }, h('span', { class: 'attn-ic' }, icon(ic)), h('div', { class: 'attn-text' }, h('div', { class: 't' }, title), sub ? h('div', { class: 'muted small-text' }, sub) : null), h('div', { class: 'attn-acts' }, acts));
    rows.push(el);
    return el;
  };
  const go = (href, label) => h('a', { class: 'btn small', href }, label);
  const hide = (key, what) => h('button', { class: 'btn small plain', type: 'button', 'aria-label': `Dismiss ${what}`, onclick: () => { markSeen(key); attention(box, { s, exts, phones, messages, missed, apply, route }); } }, 'Dismiss');

  if (s.dirty) row('info', 'check', 'Your changes aren’t live yet', 'Phones keep the old setup until you apply them.', h('button', { class: 'btn small primary', type: 'button', onclick: (e) => busy(e.currentTarget, apply).then(route) }, 'Apply now'));

  // Health speaks for everything except phones, which have a line of their own below.
  // While Asterisk is down, the checks that depend on it only repeat that.
  const items = (s.health?.items || []).filter((x) => !/^phone-/.test(x.id || '') && (s.asterisk || !/^Unknown while/.test(x.detail || '')));
  for (const x of items.slice(0, 3)) row(x.level, 'pulse', x.title, x.detail, go('#/health', 'See how to fix it')).classList.add('attn-health');
  if (items.length > 3) row('warn', 'pulse', `${items.length - 3} more on the Health page`, null, go('#/health', 'Open Health'));
  if (!items.length && !s.asterisk) row('bad', 'pulse', 'SipDeck can’t reach Asterisk', 'That’s the part that connects calls. Check that it’s running.', go('#/health', 'Open Health'));

  if (s.asterisk) {
    const on = connected(s);
    for (const e of exts.filter((x) => !on.has(x.number) && phones.some((p) => p.extension_id === x.id))) row('warn', 'phone', `${e.name}’s phone isn’t connected`, 'Check that it’s plugged in and on the network.', go('#/person/' + e.id, 'Fix'));
  }
  if (s.counts.discovered) row('info', 'radar', s.counts.discovered === 1 ? 'A new phone is on your network' : `${s.counts.discovered} new phones are on your network`, null, go('#/phones', 'Add it'));

  const fresh = messages.filter(isNew);
  for (const m of fresh.slice(0, 3)) {
    const who = callerName(m);
    row('info', 'voicemail', `${who} left ${m.box_name} a message`, m.transcript || fmtTime(m.time),
      playButton(() => { markSeen(m); return `/api/voicemail/${m.mailbox}/${m.folder}/${m.id}`; }, `Play the message from ${who}`), hide(m, `the message from ${who}`));
  }
  if (fresh.length > 3) row('info', 'voicemail', `${fresh.length - 3} more new ${fresh.length === 4 ? 'message' : 'messages'}`, null, go('#/voicemail', 'Open voicemail'));

  const seen = new Set();
  for (const r of missed) {
    const key = 'missed:' + r.id;
    if (seen.has(r.from) || wasSeen(key) || seen.size >= 3) continue;
    seen.add(r.from);
    const who = r.from_label || prettyNumber(r.from) || 'a hidden number';
    const times = missed.filter((x) => x.from === r.from && !wasSeen('missed:' + x.id));
    const all = () => times.forEach((x) => markSeen('missed:' + x.id));
    row('info', 'hangup', `Missed call from ${who}`, times.length > 1 ? `${times.length} times, last ${fmtTime(r.start).replace(/^(Today|Yesterday)/, (x) => x.toLowerCase())}` : fmtTime(r.start),
      !r.from_label && /\d{7}/.test(r.from) ? h('button', { class: 'btn small', type: 'button', 'aria-label': `Block ${who}`, onclick: async () => { if (await blockCaller(r.from)) { all(); route(); } } }, 'Block') : null,
      h('button', { class: 'btn small plain', type: 'button', 'aria-label': `Dismiss the missed call from ${who}`, onclick: () => { all(); attention(box, { s, exts, phones, messages, missed, apply, route }); } }, 'Dismiss'));
  }
  box.append(h('h2', {}, 'For you to look at'), rows.length ? h('ul', { class: 'attn-list' }, rows) : h('p', { class: 'muted' }, 'Nothing right now. New messages, missed calls and problems show up here.'));
}
