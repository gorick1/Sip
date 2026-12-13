// AI assistants: extensions that an AI answers. This file has the list shown
// under People & rooms, the Add AI assistant sheet, and the ThunderPhone
// connection card.
import { h, api, toast, attempt, modal, confirmBox, pill, field, icon, rowMenu, busy, fmtTime } from './ui.js';

const PROVIDER = { thunderphone: 'AI · ThunderPhone', sip: 'AI' };
const copy = (text) => navigator.clipboard.writeText(text).then(() => toast('Copied'), () => toast('Copy failed. Select the text and copy it yourself', true));

// ---- who it can reach, and what happens if it can't answer ----

// The places a caller can be sent when the AI can't answer: "type:target".
function thenOptions(L, extra) {
  const o = [['hangup', 'Hang up']];
  for (const e of L.extensions) o.push([`extension:${e.id}`, `Ring ${e.name} · ${e.number}`]);
  for (const g of L.ringgroups) o.push([`ringgroup:${g.id}`, `Ring group ${g.name} · ${g.number}`]);
  for (const m of L.mailboxes) o.push([`voicemail:${m.id}`, `Voicemail ${m.name} · ${m.number}`]);
  for (const m of L.ivrs) o.push([`ivr:${m.id}`, `Menu ${m.name}`]);
  for (const r of L.timerules) o.push([`timerule:${r.id}`, `Schedule ${r.name}`]);
  for (const a of L.assistants || []) o.push([`assistant:${a.id}`, `AI assistant ${a.name} · ${a.number}`]);
  return extra && !o.some((x) => x[0] === extra[0]) ? [...o, extra] : o;
}
const encodeDest = (d) => (d && d.type && d.type !== 'hangup' ? `${d.type}:${d.target || ''}` : 'hangup');
const decodeDest = (v) => {
  if (!v || v === 'hangup') return null;
  const i = v.indexOf(':');
  return { type: v.slice(0, i), target: v.slice(i + 1), number: '' };
};

// Where callers go when the AI can't answer, to start with: the first incoming
// rule's step if the sheet offers it, else the first ring group, else the first
// person. Never Hang up: an outside caller's call-back after 911 must reach someone.
function defaultThen(L, inbound) {
  const d = inbound?.[0]?.dest;
  const offered = thenOptions(L).some((o) => o[0] === encodeDest(d));
  if (d && d.type !== 'hangup' && offered) return d;
  if (L.ringgroups[0]) return { type: 'ringgroup', target: L.ringgroups[0].id, number: '' };
  if (L.extensions[0]) return { type: 'extension', target: L.extensions[0].id, number: '' };
  return null;
}

// The next free number from 301 up.
function nextNumber(L) {
  const used = new Set([...L.extensions, ...L.ringgroups, ...L.mailboxes, ...L.ivrs, ...L.pagegroups, ...(L.assistants || [])].map((x) => x.number).filter(Boolean));
  let n = 301;
  while (used.has(String(n))) n++;
  return String(n);
}

// ---- tools: what the AI may do in the house ----

const TOOLS = [
  ['text_person', 'Text a person'],
  ['send_alert', 'Send an alert'],
  ['ring_room', 'Ring a room and speak'],
  ['recent_calls', 'Read recent calls'],
  ['recent_texts', 'Read recent texts'],
];

// The Tools section of the assistant sheet. Only a saved assistant has one:
// its token and its ThunderPhone tools belong to it.
function toolsSection(item, { tunnelOn, hasKey }) {
  if (!item) return { el: h('div', { class: 'muted small-text', id: 'ai-tools-later' }, 'Save the assistant first. Then edit it to let it act in the house.'), get: () => [] };
  const ticks = {};
  const checks = TOOLS.map(([name, label]) => {
    const cb = h('input', { type: 'checkbox', id: 'ai-tool-' + name, checked: (item.tools || []).includes(name), disabled: !tunnelOn });
    ticks[name] = cb;
    return h('label', { class: 'check' }, cb, label);
  });
  const ticked = () => TOOLS.map((t) => t[0]).filter((n) => ticks[n].checked);

  const tokenBox = h('div', { id: 'ai-tool-token-box' });
  let made = item.has_tool_token ? item.tool_token_at : null;
  const drawToken = (token) => {
    tokenBox.replaceChildren();
    if (token) {
      tokenBox.append(h('div', { class: 'row' }, h('code', { id: 'ai-tool-token', class: 'mono' }, token), h('button', { class: 'btn small', type: 'button', onclick: () => copy(token) }, 'Copy')),
        h('div', { class: 'hint' }, 'Paste this into each tool’s X-SipDeck-Token header in ThunderPhone. It won’t be shown again.'));
    } else if (made) {
      tokenBox.append(h('div', { class: 'muted small-text', id: 'ai-tool-token-made' }, `Made ${fmtTime(made)}`));
    }
  };
  drawToken(null);
  const makeToken = async () => {
    if (made && !(await confirmBox('The old token stops working. Anything using it needs the new one.', 'Make a new token'))) return null;
    const r = await api('POST', `/assistants/${item.id}/tool-token`);
    made = r.made_at; item.has_tool_token = true; item.tool_token_at = r.made_at;
    drawToken(r.token);
    if (r.warning) toast(r.warning, true);
    return r.token;
  };
  const tokenBtn = h('button', { class: 'btn small', type: 'button', id: 'ai-tool-token-btn', onclick: (e) => busy(e.currentTarget, async () => {
    try { await makeToken(); tokenBtn.textContent = 'Make a new token'; } catch (x) { toast(x.message, true); }
  }) }, made ? 'Make a new token' : 'Make a token');

  const parts = [
    h('div', { class: 'field' }, h('label', {}, 'Let this assistant act in the house'), h('div', { class: 'checks', id: 'ai-tools-ticks' }, checks),
      tunnelOn ? null : h('div', { class: 'hint', id: 'ai-tools-tunnel' }, 'Tools need Reach from the internet. Set it up under Connections.'),
      item.phones_only ? null : h('div', { class: 'hint', id: 'ai-tools-read-note' }, 'Only answered for calls from house phones or saved cell numbers. Caller ID can be faked, so leave these off if that worries you.'),
      h('div', { class: 'hint' }, 'At most 20 texts and 20 alerts an hour. Every use shows in the activity log.')),
    h('div', { class: 'field' }, h('div', { class: 'row' }, tokenBtn), tokenBox),
  ];

  // With a ThunderPhone key, SipDeck adds the tools to the agent, after asking.
  if (item.provider === 'thunderphone' && hasKey) {
    const add = h('button', { class: 'btn small', type: 'button', id: 'ai-tools-add', disabled: !tunnelOn, onclick: async () => {
      const n = ticked().length;
      await modal('Add tools in ThunderPhone', h('p', { id: 'ai-tools-confirm' }, `SipDeck will add ${n} ${n === 1 ? 'tool' : 'tools'} to ${item.name} in ThunderPhone and publish the agent. Tools you turned off are removed from it.`), {
        saveLabel: 'Add tools',
        onSave: async () => {
          // Save the ticks, make a fresh token (so SipDeck never keeps one), then send it all.
          const b = { ...item, tools: ticked() };
          for (const k of ['id', 'sync', 'addresses', 'has_tool_token', 'tool_token_at']) delete b[k];
          await api('PUT', '/assistants/' + item.id, b);
          item.tools = ticked();
          let token = '';
          if (item.tools.length) token = (await api('POST', `/assistants/${item.id}/tool-token`)).token;
          const r = await api('POST', `/assistants/${item.id}/tools-to-thunderphone`, { token });
          if (item.tools.length) { made = new Date().toISOString(); item.has_tool_token = true; drawToken(null); }
          toast(r.warning || (r.added.length ? `Added: ${r.added.join(', ')}` : 'Tools removed from the agent'), !!r.warning);
          return true;
        } });
    } }, 'Add these tools in ThunderPhone');
    parts.push(h('div', { class: 'field' }, h('div', { class: 'row' }, add)));
  } else {
    // No key (or another kind of AI): the URLs and schemas to paste in by hand.
    const panel = h('div', { class: 'field', id: 'ai-tools-diy' }, h('label', {}, 'Set them up yourself'));
    api('GET', `/assistants/${item.id}/tool-setup`).then((r) => {
      if (!r.tools.length) { panel.append(h('div', { class: 'muted small-text' }, 'Tick a tool and save to see how to set it up.')); return; }
      if (r.reason) panel.append(h('div', { class: 'hint' }, r.reason));
      for (const t of r.tools) {
        const schema = JSON.stringify(t.schema, null, 2);
        panel.append(h('div', { class: 'card mt', 'data-tool': t.name }, h('b', {}, t.label),
          t.url ? h('div', { class: 'row' }, h('code', { class: 'mono ai-tool-url' }, t.url), h('button', { class: 'btn small', type: 'button', onclick: () => copy(t.url) }, 'Copy URL')) : null,
          h('div', { class: 'small-text muted' }, `Method POST. Header ${r.header}.`),
          h('pre', { class: 'mono small-text' }, schema), h('button', { class: 'btn small', type: 'button', onclick: () => copy(schema) }, 'Copy schema')));
      }
    }, (e) => panel.append(h('div', { class: 'muted small-text' }, e.message)));
    parts.push(panel);
  }
  return { el: h('div', { class: 'form', id: 'ai-tools' }, h('h3', {}, 'Tools'), parts), get: ticked };
}

// ---- the sheet ----

export async function editAssistant(ctx, item) {
  const { L, lookups } = ctx;
  await lookups('extensions', 'ringgroups', 'mailboxes', 'ivrs', 'timerules', 'pagegroups', 'assistants');
  const [tp, inbound] = await Promise.all([api('GET', '/thunderphone').catch(() => ({})), api('GET', '/inbound').catch(() => [])]);
  const hasKey = !!tp?.api_key;
  const tun = await api('GET', '/tunnel').catch(() => ({}));
  const obj = item ? structuredClone(item) : { provider: hasKey ? 'thunderphone' : 'sip', number: nextNumber(L), name: 'Receptionist', phones_only: false,
    reach: [...L.extensions.map((e) => e.id), ...L.ringgroups.map((g) => g.id)], then: defaultThen(L, inbound) };
  let provider = obj.provider;

  // Provider choice (only when adding).
  const radio = (v, title, sub) => {
    const r = h('input', { type: 'radio', name: 'ai-provider', value: v, checked: provider === v, onchange: () => { provider = v; sync(); } });
    return h('label', { class: 'choice' }, r, h('div', { class: 'grow' }, h('b', {}, title), h('div', { class: 'muted small-text' }, sub)));
  };
  const choice = item ? null : h('div', { class: 'field' }, h('label', {}, 'Where does the AI come from?'), h('div', { class: 'choice-list' },
    radio('thunderphone', 'ThunderPhone', 'Pick one of your ThunderPhone agents.'),
    radio('sip', 'Another AI', 'Any AI that can answer a phone call.')));

  // ThunderPhone: which agent.
  const agentSel = h('select', { id: 'ai-agent' });
  const tpHint = h('div', { class: 'hint' });
  const tpBox = h('div', { class: 'field' }, h('label', { for: 'ai-agent' }, 'ThunderPhone agent'), agentSel, tpHint);
  if (!item && hasKey) {
    tpHint.textContent = 'Looking up your agents…';
    api('GET', '/thunderphone/agents').then((list) => {
      for (const a of list || []) agentSel.append(h('option', { value: String(a.id) }, a.name));
      tpHint.textContent = (list || []).length ? '' : 'There are no agents on that ThunderPhone account yet.';
    }, (e) => { tpHint.textContent = e.message; });
  } else if (!item) {
    tpBox.replaceChildren(h('label', {}, 'ThunderPhone agent'), h('div', { class: 'muted' }, 'Connect ThunderPhone first. ', h('a', { href: '#/trunks' }, 'Connect ThunderPhone')));
  }

  // Another AI: where to reach it.
  const sip = field({ key: 'sip_uri', label: 'SIP address', placeholder: 'sip:agent-name@host.example.com', hint: 'The AI’s provider gives you this.' }, item?.sip_uri || '');
  const user = field({ key: 'username', label: 'User name', placeholder: 'Optional' }, item?.username || '');
  const pass = field({ key: 'password', label: 'Password', type: 'secret', placeholder: 'Optional' }, item?.password || '');
  const sipBox = h('div', { class: 'form' }, sip.el, h('div', { class: 'two' }, user.el, pass.el));

  const number = field({ key: 'number', label: 'Number', placeholder: '301', hint: 'Dial this from any phone to reach it.' }, obj.number);
  const name = field({ key: 'name', label: 'Name', placeholder: 'Receptionist' }, obj.name);
  const phonesOnly = field({ key: 'phones_only', label: 'Phones only', type: 'checkbox', hint: 'Only house phones can call it.' }, obj.phones_only);

  // Who it can put callers through to: people and groups, then other assistants.
  const reachOpts = [...L.extensions.map((e) => [e.id, `${e.name} · ${e.number}`]), ...L.ringgroups.map((g) => [g.id, `Group ${g.name} · ${g.number}`]),
    ...(L.assistants || []).filter((a) => !item || a.id !== item.id).map((a) => [a.id, `AI ${a.name} · ${a.number}`])];
  const reach = field({ key: 'reach', label: 'Who can it put callers through to?', type: 'multi', options: reachOpts, emptyText: 'Add people first, then they show up here.' }, obj.reach || []);

  // If it can't answer.
  const cur = obj.then ? [encodeDest(obj.then), `Ring ${obj.then.type}`] : null;
  const then = field({ key: 'then', label: 'If it can’t answer', type: 'select', options: thenOptions(L, cur) }, encodeDest(obj.then));

  const toolsUi = toolsSection(item, { tunnelOn: !!(tun?.enabled && tun?.hostname), hasKey });
  const bill = h('div', { class: 'muted small-text' }, 'ThunderPhone charges for the AI’s minutes on your ThunderPhone account, about 2 to 5 cents a minute. This replaces the password of any other SipDeck already using this agent.');
  const sync = () => { tpBox.hidden = provider !== 'thunderphone' || !!item; sipBox.hidden = provider !== 'sip'; bill.hidden = provider !== 'thunderphone'; };
  sync();

  const body = h('div', { class: 'form' }, choice, tpBox, sipBox, h('div', { class: 'two' }, number.el, name.el), phonesOnly.el, reach.el, then.el, toolsUi.el, bill);
  const ok = await modal(item ? `Edit ${item.name}` : 'Add AI assistant', body, { saveLabel: item ? 'Save' : 'Add assistant', onSave: async () => {
    const common = { number: number.get(), name: name.get(), phones_only: phonesOnly.get(), reach: reach.get(), then: then.get() === encodeDest(obj.then) && obj.then ? obj.then : decodeDest(then.get()) };
    if (!common.phones_only && !common.then) throw new Error(`${common.name} (${common.number}) needs somewhere to send callers when it can’t answer, so a call-back after 911 reaches someone. Pick a person, group or voicemail.`);
    if (item) {
      const b = { ...item, ...common };
      delete b.id; delete b.sync; delete b.addresses; delete b.has_tool_token; delete b.tool_token_at;
      b.tools = toolsUi.get();
      if (item.provider === 'sip') Object.assign(b, { sip_uri: sip.get(), username: user.get(), password: pass.get() });
      return api('PUT', '/assistants/' + item.id, b);
    }
    if (provider === 'thunderphone') {
      if (!hasKey) throw new Error('Connect ThunderPhone first.');
      if (!agentSel.value) throw new Error('Pick an agent.');
      return api('POST', '/assistants/thunderphone', { ...common, agent_id: Number(agentSel.value) });
    }
    return api('POST', '/assistants', { ...common, provider: 'sip', sip_uri: sip.get(), username: user.get(), password: pass.get() });
  } });
  if (ok) toast('Saved. Press Apply changes');
  return ok;
}

// ---- the list ----

function thenText(L, d) {
  if (!d) return 'Hang up';
  const by = (list, id) => list.find((x) => x.id === id);
  switch (d.type) {
    case 'extension': { const e = by(L.extensions, d.target); return e ? `Ring ${e.name}` : 'Ring a phone'; }
    case 'ringgroup': { const g = by(L.ringgroups, d.target); return g ? `Ring group ${g.name}` : 'Ring group'; }
    case 'voicemail': { const m = by(L.mailboxes, d.target) || by(L.extensions, d.target); return m ? `Voicemail ${m.name}` : 'Voicemail'; }
    case 'ivr': return `Menu ${by(L.ivrs, d.target)?.name || ''}`.trim();
    case 'timerule': return `Schedule ${by(L.timerules, d.target)?.name || ''}`.trim();
    case 'assistant': return `AI assistant ${by(L.assistants || [], d.target)?.name || ''}`.trim();
    default: return 'Hang up';
  }
}

async function ringCheck(a) {
  try {
    const r = await api('POST', `/assistants/${a.id}/check`);
    toast(r.answered ? `${a.name} answered.` : `${a.name} didn’t answer${r.reason ? ': ' + r.reason : '.'}`, !r.answered);
  } catch (e) { toast(e.message, true); }
}

function card(ctx, a) {
  const { L, route } = ctx;
  const addresses = a.addresses || [];
  const body = [
    h('div', { class: 'row' }, h('b', {}, a.name), ' ', pill(PROVIDER[a.provider] || 'AI'), h('span', { class: 'spacer' }), h('span', { class: 'ext' }, a.number)),
    h('div', { class: 'muted small-text' }, `If it can’t answer: ${thenText(L, a.then)}`),
    a.phones_only ? h('div', { class: 'muted small-text' }, 'Only house phones can call it.') : null,
  ];
  if (a.provider === 'thunderphone') {
    const s = a.sync;
    const line = h('span', { class: 'small-text' });
    if (s) line.append(pill(s.ok ? 'Transfer list up to date' : 'Needs attention', s.ok ? 'ok' : 'warn'), s.ok ? '' : ` ${s.message}`);
    else line.append(pill('Not updated yet', ''));
    const upd = h('button', { class: 'btn small', type: 'button', onclick: (e) => busy(e.currentTarget, async () => {
      try { const r = await api('POST', `/assistants/${a.id}/sync`); toast(r.ok ? 'Transfer list up to date' : r.message, !r.ok); } catch (x) { toast(x.message, true); }
      route();
    }) }, 'Update');
    body.push(h('div', { class: 'row mt' }, line, h('span', { class: 'spacer' }), upd));
  } else if (addresses.length) {
    body.push(h('div', { class: 'mt' }, h('div', { class: 'small-text' }, 'Add these to your AI’s transfer numbers:'),
      h('ul', { class: 'plain' }, addresses.map((x) => h('li', { class: 'small-text' }, `${x.name} `, h('code', {}, x.address), ' ',
        h('button', { class: 'btn small plain', type: 'button', onclick: () => copy(x.address) }, 'Copy'))))));
    if (ctx.peopleChanged) body.push(h('div', { class: 'explain' }, icon('tree'), h('p', {}, 'People or groups changed. Update your AI’s transfer numbers to match, or callers put through to an old number will be cut off.')));
  }
  return h('div', { class: 'card mb' }, body, h('div', { class: 'row mt' },
    h('button', { class: 'btn small', type: 'button', onclick: async () => { if (await editAssistant(ctx, a)) route(); } }, 'Edit'),
    h('button', { class: 'btn small', type: 'button', onclick: (e) => busy(e.currentTarget, () => ringCheck(a)) }, 'Ring it to check'),
    rowMenu(a.name, [['Delete', async () => { if (await confirmBox(`Delete “${a.name}”? Calls to ${a.number} stop.`)) { await attempt(() => api('DELETE', '/assistants/' + a.id), 'Deleted'); route(); } }, true]])));
}

// The people-changed warning for another AI: its list is only as good as the
// last time somebody copied it. We compare what was shown last time.
function peopleChanged(list) {
  const key = 'ai-addresses';
  let before = {};
  try { before = JSON.parse(localStorage.getItem(key) || '{}'); } catch { before = {}; }
  const now = {};
  let changed = false;
  for (const a of list) {
    if (a.provider !== 'sip') continue;
    const sig = (a.addresses || []).map((x) => x.address).join(',');
    now[a.id] = sig;
    if (a.id in before && before[a.id] !== sig) changed = true;
  }
  return { changed, save: () => localStorage.setItem(key, JSON.stringify(now)) };
}

// Shown under the list of people and rooms.
export async function assistantsSection(c, ctx) {
  const { L, lookups, route } = ctx;
  await lookups('extensions', 'ringgroups', 'mailboxes', 'ivrs', 'timerules', 'assistants');
  const list = L.assistants || [];
  c.append(h('div', { class: 'page-head mt' }, h('div', { class: 'titles' }, h('h2', {}, 'AI assistants'),
    h('p', { class: 'lede' }, 'An AI that answers a number, like a receptionist. Dial it from any phone, or send incoming calls to it.')),
  h('div', { class: 'row mb' }, h('button', { class: 'btn primary', type: 'button', onclick: async () => { if (await editAssistant(ctx, null)) route(); } }, icon('plus'), 'Add AI assistant'))));
  if (!list.length) { c.append(h('div', { class: 'muted mb' }, 'None yet.')); return; }
  const pc = peopleChanged(list);
  const c2 = { ...ctx, peopleChanged: pc.changed };
  for (const a of list) c.append(card(c2, a));
  // Seeing the addresses on this page counts as having copied them, unless they just changed.
  if (!pc.changed) pc.save();
  else c.append(h('div', { class: 'row mb' }, h('button', { class: 'btn small', type: 'button', onclick: () => { pc.save(); route(); } }, 'I’ve updated it')));
}

// ---- ThunderPhone connection ----

export async function thunderPhoneCard(c, title = 'ThunderPhone') {
  const box = h('div');
  c.append(h('h2', { class: 'mt' }, title), box);
  const draw = async () => {
    const tp = await api('GET', '/thunderphone').catch(() => ({}));
    const key = field({ key: 'api_key', label: 'ThunderPhone key', type: 'secret', placeholder: 'Paste your key', hint: 'Lets SipDeck list your agents and keep their transfer numbers in step. Make a key in your ThunderPhone account.' }, tp.api_key || '');
    const save = h('button', { class: 'btn primary', type: 'button', onclick: (e) => busy(e.currentTarget, async () => {
      await attempt(() => api('PUT', '/thunderphone', { api_key: key.get() }), key.get() ? 'Saved' : 'Disconnected');
      draw();
    }) }, 'Save');
    box.replaceChildren(h('div', { class: 'card' }, key.el, h('div', { class: 'row mt' }, save, tp.api_key ? pill('Connected', 'ok') : null)));
  };
  await draw();
}
