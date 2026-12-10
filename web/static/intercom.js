// Intercom & paging, and Home Assistant phone buttons.
import { h, clear, api, toast, attempt, modal, confirmBox, pill, table, icon, tile, busy, fmtTime, form } from './ui.js';

const copy = (text, what = 'Copied') => navigator.clipboard.writeText(text).then(() => toast(what), () => toast('Copy failed — select the text and copy it yourself', true));

// phonePicker: tick phones; returns their ids.
function phonePicker(phones, extName, checked = () => false) {
  const rows = phones.map((p) => {
    const cb = h('input', { type: 'checkbox', checked: checked(p) });
    return [p, cb, h('label', { class: 'group-row' }, cb, h('div', { class: 'gt' }, h('div', { class: 't' }, p.name || `${p.vendor} ${p.model || ''}`),
      h('div', { class: 'muted small-text' }, extName(p.extension_id))))];
  });
  const all = h('button', { class: 'btn small', type: 'button', onclick: () => { const on = !rows.every((r) => r[1].checked); rows.forEach((r) => { r[1].checked = on; }); } }, 'All / none');
  return { el: h('div', {}, h('div', { class: 'row mb' }, all), rows.length ? h('div', { class: 'group pick-list' }, rows.map((r) => r[2])) : h('p', { class: 'muted' }, 'No phones adopted yet.')),
    get: () => rows.filter((r) => r[1].checked).map((r) => r[0].id) };
}

// putOnPhones programs one key on the chosen phones.
async function putOnPhones(title, key, ctx) {
  const phones = (await api('GET', '/phones')) || [];
  const pos = h('input', { type: 'number', min: 1, max: 64, value: localStorage.getItem('lastKeyPos') || '1', 'aria-label': 'Which key' });
  const picker = phonePicker(phones.filter((p) => p.vendor !== 'generic'), ctx.extName);
  const rs = h('input', { type: 'checkbox', checked: true });
  const r = await modal(title, h('div', { class: 'form' },
    h('div', { class: 'field' }, h('label', {}, 'Which key'), pos, h('div', { class: 'hint' }, 'Key 1 is the top-left line key. It replaces whatever that key did on these phones.')),
    h('div', { class: 'field' }, h('label', {}, 'Phones'), picker.el), h('label', { class: 'check' }, rs, 'Send to the phones now')), { saveLabel: 'Program key', onSave: async () => {
    const ids = picker.get();
    if (!ids.length) throw new Error('Tick at least one phone.');
    localStorage.setItem('lastKeyPos', pos.value);
    return api('POST', '/phones/bulk', { ids, set_keys: { [String(pos.value)]: key }, resync: rs.checked });
  } });
  if (r) toast(`Key ${pos.value} set on ${r.updated} phone${r.updated === 1 ? '' : 's'}` + (rs.checked ? ` · re-sync sent to ${r.resynced}` : ''));
}

// ---------------- intercom & paging ----------------

export async function intercomPage(c, ctx) {
  const { header, route, L, extOpts, extName } = ctx;
  const [groups, codes, media] = await Promise.all([api('GET', '/pagegroups'), api('GET', '/featurecodes'), api('GET', '/media')]);
  const ic = (codes || []).find((f) => f.builtin && f.action === 'intercom');
  const icCode = ic && ic.enabled ? ic.code : '';
  header(c, 'Intercom & paging', 'Talk through another phone’s speaker, or announce to a group of phones at once. Phones answer by themselves — nobody has to pick up.',
    h('button', { class: 'btn primary', onclick: () => edit(null) }, icon('plus'), 'New page group'));

  const ex = L.extensions[0]?.number || '101';
  c.append(h('div', { class: 'grid' },
    h('div', { class: 'card how' }, tile('person', 'blue'), h('h3', {}, 'Intercom one phone'),
      icCode ? h('p', {}, 'Dial ', h('b', { class: 'mono' }, icCode), ' then the extension — e.g. ', h('b', { class: 'mono' }, icCode + ex), '. It answers on speaker and you can both talk.')
        : h('p', {}, 'The intercom code is turned off. ', h('a', { href: '#/featurecodes' }, 'Turn it on in Feature codes'), '.')),
    h('div', { class: 'card how' }, tile('users', 'orange'), h('h3', {}, 'Page a group'),
      h('p', {}, 'Dial the group’s number. Your voice comes out of every phone in the group. Two-way groups let everyone talk back.')),
    h('div', { class: 'card how' }, tile('keys', 'indigo'), h('h3', {}, 'One-touch buttons'),
      h('p', {}, 'Put intercom and page keys on phones: use the key buttons below, or Intercom / Page key types in ', h('a', { href: '#/keyprofiles' }, 'Key layouts'), '.'))));

  if (icCode && L.extensions.length) {
    c.append(h('div', { class: 'card mt' }, h('h2', { class: 'mb' }, 'Intercom keys'),
      h('p', { class: 'muted' }, 'Program a key that intercoms one extension:'),
      h('div', { class: 'chips' }, L.extensions.map((e) => h('button', { class: 'btn small', onclick: () => putOnPhones(`Intercom key for ${e.name}`, { type: 'intercom', value: e.number, label: `Intercom ${e.name}`.slice(0, 24) }, ctx) }, `${e.number} · ${e.name}`)))));
  }

  c.append(h('h2', { class: 'mt' }, 'Page groups'));
  c.append(table([
    { label: 'Group', get: (g) => [h('b', {}, g.name), h('div', { class: 'muted mono' }, g.number)] },
    { label: 'Phones', get: (g) => h('div', { class: 'chips' }, g.members.map((m) => pill(extName(m)))) },
    { label: 'Type', get: (g) => [g.duplex ? pill('Two-way', 'ok') : pill('Announce'), g.beep ? ' ' : null, g.beep ? pill('beep') : null] },
    { label: '', class: 'actions', get: (g) => [
      h('button', { class: 'btn small', onclick: () => pageNow(g) }, icon('play'), 'Play a recording…'), ' ',
      h('button', { class: 'btn small', onclick: () => putOnPhones(`Page key for ${g.name}`, { type: 'page', value: g.number, label: g.name.slice(0, 24) }, ctx) }, 'Add key…'), ' ',
      h('button', { class: 'btn small', onclick: () => edit(g) }, 'Edit'), ' ',
      h('button', { class: 'btn small danger', onclick: async () => { if (await confirmBox(`Delete page group “${g.name}”?`)) { await attempt(() => api('DELETE', '/pagegroups/' + g.id), 'Deleted — press Apply changes'); route(); } } }, 'Delete')] },
  ], groups || [], 'No page groups yet. Make one for the whole house, upstairs, the kids’ rooms…'));

  async function edit(g) {
    const f = form([
      { key: 'name', label: 'Name', placeholder: 'Whole house', half: true },
      { key: 'number', label: 'Number to dial', placeholder: '800', half: true },
      { key: 'members', label: 'Phones in the group', type: 'multi', options: extOpts },
      { key: 'duplex', label: 'Two-way', type: 'checkbox', hint: 'Everyone can talk back, like an intercom. Off = announcement only.' },
      { key: 'beep', label: 'Beep first', type: 'checkbox', hint: 'Play a short tone so people know an announcement is coming.' },
      { key: 'skip_busy', label: 'Skip phones on a call', type: 'checkbox', hint: 'Otherwise phones that support it break into the call.' },
    ], g || { beep: true, members: L.extensions.map((e) => e.id) });
    const ok = await modal(g ? 'Edit page group' : 'New page group', f.el, { onSave: () => {
      const body = f.values();
      return g ? api('PUT', '/pagegroups/' + g.id, body) : api('POST', '/pagegroups', body);
    } });
    if (ok) { toast('Saved — press Apply changes'); route(); }
  }

  async function pageNow(g) {
    const sel = h('select', { 'aria-label': 'Recording' }, (media || []).map((m) => h('option', { value: m.id }, m.name)));
    const ok = await modal(`Play on “${g.name}”`, h('div', { class: 'form' },
      (media || []).length ? h('div', { class: 'field' }, h('label', {}, 'Recording'), sel,
        h('div', { class: 'hint' }, 'Make an announcement in ', h('a', { href: '#/voice' }, 'Voice studio'), ' (e.g. “Dinner’s ready!”), then play it here.'))
        : h('p', {}, 'No recordings yet. Make one in ', h('a', { href: '#/voice' }, 'Voice studio'), ' first.')),
    { saveLabel: 'Play now', onSave: () => api('POST', `/pagegroups/${g.id}/page`, { media: sel.value }) });
    if (ok) toast(`Playing on ${g.name}`);
  }
}

// ---------------- Home Assistant buttons ----------------

const SERVICES = ['light.toggle', 'light.turn_on', 'light.turn_off', 'switch.toggle', 'switch.turn_on', 'switch.turn_off', 'scene.turn_on', 'script.turn_on',
  'automation.trigger', 'lock.lock', 'lock.unlock', 'cover.toggle', 'cover.open_cover', 'cover.close_cover', 'fan.toggle', 'media_player.media_play_pause',
  'input_boolean.toggle', 'alarm_control_panel.alarm_arm_home', 'alarm_control_panel.alarm_disarm'];

export async function haPage(c, ctx) {
  const { header, route } = ctx;
  const [settings, buttons] = await Promise.all([api('GET', '/settings'), api('GET', '/haactions')]);
  header(c, 'Home Assistant', 'Turn phone keys into Home Assistant triggers. On Yealink phones the key opens the automation’s webhook URL directly; other phones dial a code and SipDeck calls the webhook for them.',
    settings.ha_token ? h('button', { class: 'btn', onclick: (e) => busy(e.currentTarget, importHA) }, 'Import from Home Assistant') : null,
    h('button', { class: 'btn primary', onclick: () => edit(null) }, icon('plus'), 'New button'));

  // Connection
  const url = h('input', { type: 'text', inputmode: 'url', value: settings.ha_url || '', placeholder: 'http://homeassistant.local:8123', 'aria-label': 'Home Assistant address' });
  const token = h('input', { type: 'password', value: settings.ha_token || '', placeholder: 'optional — lets SipDeck create the automations for you', autocomplete: 'off', 'aria-label': 'Access token' });
  const status = h('span', { class: 'muted small-text' });
  const save = async () => {
    const s = await api('GET', '/settings');
    await api('PUT', '/settings', { ...s, ha_url: url.value.trim(), ha_token: token.value.trim() });
  };
  c.append(h('div', { class: 'card' }, h('h2', { class: 'mb' }, 'Connection'),
    h('div', { class: 'two' },
      h('div', { class: 'field' }, h('label', {}, 'Home Assistant address'), url, h('div', { class: 'hint' }, 'The address you open Home Assistant at on your network.')),
      h('div', { class: 'field' }, h('label', {}, 'Long-lived access token'), token,
        h('div', { class: 'hint' }, 'In Home Assistant: your profile → Security → Long-lived access tokens → Create token. Without it, you copy and paste the automation yourself.'))),
    h('div', { class: 'row mt' },
      h('button', { class: 'btn primary', onclick: (e) => busy(e.currentTarget, async () => { await attempt(save, 'Saved'); route(); }) }, 'Save'),
      h('button', { class: 'btn', onclick: (e) => busy(e.currentTarget, async () => {
        await attempt(save);
        try { await api('POST', '/ha/check'); status.textContent = '✓ Connected'; status.className = 'ok-text small-text'; }
        catch (ex) { status.textContent = ex.message; status.className = 'bad-text small-text'; }
      }) }, 'Check connection'), status)));

  c.append(h('h2', { class: 'mt' }, 'Buttons'));
  c.append(table([
    { label: 'Button', get: (b) => [h('b', {}, b.name), h('div', { class: 'muted small-text' }, b.service ? `${b.service}${b.entity_id ? ' → ' + b.entity_id.split(',').join(', ') : ''}` : 'your automation decides')] },
    { label: 'Webhook', get: (b) => h('span', { class: 'mono small-text' }, b.webhook_id) },
    { label: 'Code', get: (b) => h('span', { class: 'mono' }, b.code) },
    { label: 'Last sent by SipDeck', get: (b) => b.last_error ? [pill('failed', 'bad'), h('div', { class: 'muted small-text clamp' }, b.last_error)] : b.last_fired ? fmtTime(b.last_fired) : h('span', { class: 'muted' }, '—') },
    { label: '', class: 'actions', get: (b) => [
      h('button', { class: 'btn small primary', onclick: () => setup(b) }, 'Set up in HA'), ' ',
      h('button', { class: 'btn small', onclick: (e) => busy(e.currentTarget, async () => { await attempt(() => api('POST', `/haactions/${b.id}/test`), 'Sent to Home Assistant'); route(); }) }, 'Test'), ' ',
      h('button', { class: 'btn small', onclick: () => putOnPhones(`Phone key: ${b.name}`, { type: 'ha', value: b.code, label: b.name.slice(0, 24) }, ctx) }, 'Add to phones…'), ' ',
      h('button', { class: 'btn small', onclick: () => edit(b) }, 'Edit'), ' ',
      h('button', { class: 'btn small danger', onclick: async () => { if (await confirmBox(`Delete “${b.name}”? Keys that dial ${b.code} will stop working.`)) { await attempt(() => api('DELETE', '/haactions/' + b.id), 'Deleted — press Apply changes'); route(); } } }, 'Delete')] },
  ], buttons || [], 'No buttons yet. Try “Goodnight” (turn everything off) or “Unlock front door”.'));

  c.append(h('div', { class: 'card mt note' }, h('h3', {}, 'How it works'),
    h('p', { class: 'muted' }, 'Yealink: the key is a URL key that opens ', h('span', { class: 'mono' }, 'http://<home assistant>/api/webhook/<id>?extension=101&phone=<mac>'),
      ' straight from the phone — no call is made. Your automation can read ', h('span', { class: 'mono' }, '{{ trigger.query.extension }}'), ' to know which phone pressed it. The webhook trigger must allow GET (open the trigger’s ⋮ menu in Home Assistant).'),
    h('p', { class: 'muted' }, 'Grandstream and Poly have no URL key, so their key dials the code instead; SipDeck then sends the webhook (POST, with ', h('span', { class: 'mono' }, 'trigger.json.extension'), ') and beeps.')));

  async function importHA() {
    let found;
    try { found = await api('GET', '/ha/webhooks'); } catch (e) { toast(e.message, true); return; }
    const have = new Set((buttons || []).map((b) => b.webhook_id));
    const fresh = found.filter((f) => !have.has(f.webhook_id));
    if (!fresh.length) { toast(found.length ? 'All your webhook automations are already here.' : 'No automations with a webhook trigger found.'); return; }
    const rows = fresh.map((f) => { const cb = h('input', { type: 'checkbox', checked: true }); return [f, cb, h('label', { class: 'group-row' }, cb, h('div', { class: 'gt' }, h('div', { class: 't' }, f.name || f.automation), h('div', { class: 'muted small-text mono' }, f.webhook_id)))]; });
    const ok = await modal('Import webhook automations', h('div', { class: 'form' }, h('p', { class: 'muted' }, 'These automations in Home Assistant start from a webhook. Pick the ones you want as phone keys:'),
      h('div', { class: 'group pick-list' }, rows.map((r) => r[2]))), { saveLabel: 'Import', onSave: async () => {
      let n = 0;
      for (const [f, cb] of rows) {
        if (!cb.checked) continue;
        const name = (f.name || f.webhook_id).replace(/[^A-Za-z0-9 ._'&-]/g, '').trim().slice(0, 40) || 'HA button';
        await api('POST', '/haactions', { name, code: '', webhook_id: f.webhook_id, service: '', entity_id: '' });
        n++;
      }
      return n;
    } });
    if (ok) { toast(`Imported ${ok} — now use “Add to phones…”, then Apply changes`); route(); }
  }

  async function edit(b) {
    let entities = [];
    if (settings.ha_token) { try { entities = await api('GET', '/ha/entities'); } catch { /* offline: free text still works */ } }
    const listId = 'ha-ent-' + Math.random().toString(36).slice(2);
    const name = h('input', { type: 'text', value: b?.name || '', maxlength: 40, placeholder: 'Goodnight', 'aria-label': 'Name' });
    const code = h('input', { type: 'text', value: b?.code || '', placeholder: 'automatic (*901, *902…)', 'aria-label': 'Code' });
    const wid = h('input', { type: 'text', value: b?.webhook_id || '', placeholder: 'leave blank to make a new one', autocomplete: 'off', 'aria-label': 'Webhook ID' });
    const svc = h('input', { type: 'text', value: b?.service || '', list: listId + 's', placeholder: 'e.g. light.turn_off', 'aria-label': 'Action' });
    const ent = h('input', { type: 'text', value: b?.entity_id || '', list: listId, placeholder: 'e.g. light.kitchen (comma for several)', 'aria-label': 'Entity' });
    const ok = await modal(b ? 'Edit button' : 'New button', h('div', { class: 'form' },
      h('div', { class: 'field' }, h('label', {}, 'Name'), name),
      h('div', { class: 'field' }, h('label', {}, 'Webhook ID'), wid,
        h('div', { class: 'hint' }, 'Already have an automation? Paste its webhook ID (or the whole webhook URL) from the automation’s webhook trigger.')),
      h('div', { class: 'field' }, h('label', {}, 'Code (for phones without a URL key)'), code),
      h('div', { class: 'group-label' }, 'For a new automation (optional)'),
      h('p', { class: 'muted small-text' }, 'Only used when SipDeck writes the automation for you. Skip it if the automation already exists in Home Assistant.'),
      h('div', { class: 'two' }, h('div', { class: 'field' }, h('label', {}, 'Action'), svc), h('div', { class: 'field' }, h('label', {}, 'Entity'), ent,
        entities.length ? null : h('div', { class: 'hint' }, settings.ha_token ? 'Couldn’t load entities from Home Assistant.' : 'Add an access token above to pick from your entities.'))),
      h('datalist', { id: listId + 's' }, SERVICES.map((s) => h('option', { value: s }))),
      h('datalist', { id: listId }, entities.map((e) => h('option', { value: e.id }, e.name)))), { onSave: () => {
      const body = { name: name.value.trim(), code: code.value.trim(), service: svc.value.trim(), entity_id: ent.value.trim(), webhook_id: wid.value.trim() };
      return b ? api('PUT', '/haactions/' + b.id, body) : api('POST', '/haactions', body);
    } });
    if (ok) {
      toast('Saved — press Apply changes so phones can dial it');
      if (!b) setup(ok); else route();
    }
  }

  async function setup(b) {
    const a = await api('GET', `/haactions/${b.id}/automation`);
    const pre = h('pre', { class: 'config' }, a.yaml);
    const pushBtn = a.can_push ? h('button', { class: 'btn primary', type: 'button', onclick: (e) => busy(e.currentTarget, async () => {
      await attempt(() => api('POST', `/haactions/${b.id}/push`), 'Automation created in Home Assistant');
    }) }, 'Create it in Home Assistant') : null;
    await modal(`Set up “${b.name}”`, h('div', { class: 'form' },
      h('div', { class: 'hasteps' },
        h('div', { class: 'hastep' }, h('b', {}, '1. The webhook'),
          a.webhook_url ? h('div', { class: 'row' }, h('code', { class: 'mono grow' }, a.webhook_url), h('button', { class: 'btn small', type: 'button', onclick: () => copy(a.webhook_url) }, 'Copy'))
            : h('p', { class: 'muted' }, 'Add your Home Assistant address on this page first.'),
          h('div', { class: 'muted small-text' }, 'Webhook ID: ', h('span', { class: 'mono' }, b.webhook_id),
            '. If the automation already exists in Home Assistant, you’re done here — just make sure its webhook trigger allows GET, then use “Add to phones…”.')),
        h('div', { class: 'hastep' }, h('b', {}, '2. New automation (skip if you have one)'),
          pushBtn ? h('div', { class: 'row' }, pushBtn, h('span', { class: 'muted small-text' }, 'or copy it below')) :
            h('p', { class: 'muted small-text' }, 'In Home Assistant: Settings → Automations & scenes → Create automation → ⋮ → Edit in YAML, then paste this:'),
          pre, h('div', { class: 'row' }, h('button', { class: 'btn small', type: 'button', onclick: () => copy(a.yaml, 'Automation copied') }, 'Copy automation'))),
        h('div', { class: 'hastep' }, h('b', {}, '3. Try it'),
          h('div', { class: 'row' }, h('button', { class: 'btn small', type: 'button', onclick: (e) => busy(e.currentTarget, () => attempt(() => api('POST', `/haactions/${b.id}/test`), 'Sent — check Home Assistant')) }, 'Send a test press'),
            h('span', { class: 'muted small-text' }, 'then press the key on a phone after it re-syncs.'))))), { wide: true });
    route();
  }
}

export { clear };
