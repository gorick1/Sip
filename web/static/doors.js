// Video doorbells bridged to the phones (Reolink PoE and other RTSP/ONVIF doorbells).
import { h, clear, api, toast, attempt, modal, confirmBox, pill, table, icon, tile, busy, fmtTime, fmtSecs, form } from './ui.js';

// attempt() shows the error toast and re-throws; buttons just stop there.
const quiet = (pr) => pr.catch(() => null);
const copy = (text, what = 'Copied') => navigator.clipboard.writeText(text).then(() => toast(what), () => toast('Copy failed — select the text and copy it yourself', true));

export async function doorsPage(c, { header, route }) {
  const [doors, exts, groups, pages, settings] = await Promise.all([api('GET', '/doorbells'), api('GET', '/extensions'), api('GET', '/ringgroups'), api('GET', '/pagegroups'), api('GET', '/settings')]);
  const targets = [
    ...pages.map((g) => [`page:${g.id}`, `Page group: ${g.name} (${g.number}) — speakers answer at once`]),
    ...groups.map((g) => [`ringgroup:${g.id}`, `Ring group: ${g.name} (${g.number})`]),
    ...exts.map((e) => [`extension:${e.id}`, `Phone: ${e.name} (${e.number})`]),
  ];
  const targetName = (d) => (targets.find((t) => t[0] === `${d.ring.type}:${d.ring.target}`) || [0, 'nothing (was it deleted?)'])[1];
  header(c, 'Doorbells', 'Press the doorbell and your phones ring as “Front Door”. Pick up to talk through it.',
    h('button', { class: 'btn primary', onclick: () => edit() }, icon('plus'), 'Add doorbell'));
  c.append(h('div', { class: 'grid mb' },
    h('div', { class: 'card how' }, tile('doorbell', 'orange'), h('h3', {}, 'How it works'),
      h('p', {}, 'SipDeck connects to the doorbell over RTSP (the same stream Home Assistant and NVRs use). When someone picks up, you hear the doorbell’s microphone, and your voice plays on its speaker through ONVIF two-way audio. No cloud.')),
    h('div', { class: 'card how' }, tile('bolt', 'teal'), h('h3', {}, 'What makes it ring'),
      h('p', {}, 'Pick the doorbell’s “visitor” sensor from Home Assistant (Reolink integration) and SipDeck rings within a second of the press. Or point any automation at the doorbell’s webhook address.')),
    h('div', { class: 'card how' }, tile('lock', 'green'), h('h3', {}, 'Open the door'),
      h('p', {}, 'Choose a lock, switch or script and a phone key (# by default). Press it during the call and you hear two rising beeps when the door opens.'))));

  if (!settings.ha_token) c.append(h('div', { class: 'note warn mb' }, 'Add your Home Assistant address and access token (Home Assistant page) so SipDeck can see the doorbell button and open locks. Without it, use the webhook address.'));

  c.append(table([
    { label: 'Doorbell', get: (d) => [h('b', {}, d.name), h('div', { class: 'muted mono' }, `${d.host} · dial ${d.number} to talk`)] },
    { label: 'Rings', get: (d) => targetName(d) },
    { label: 'Pressed by', get: (d) => d.visitor_entity ? h('span', { class: 'mono' }, d.visitor_entity) : h('span', { class: 'muted' }, 'Webhook only') },
    { label: 'Last press', get: (d) => [d.last_ring ? fmtTime(d.last_ring) : h('span', { class: 'muted' }, 'Never'),
      d.last_error ? h('div', { class: 'note warn' }, d.last_error) : null] },
    { label: '', class: 'actions', get: (d) => [
      h('button', { class: 'btn small', onclick: () => watch(d) }, 'Watch'), ' ',
      h('button', { class: 'btn small', onclick: () => test(d) }, 'Test'), ' ',
      h('button', { class: 'btn small', onclick: (e) => quiet(busy(e.currentTarget, () => attempt(() => api('POST', `/doorbells/${d.id}/ring`), 'Ringing the phones…'))) }, 'Ring now'), ' ',
      h('button', { class: 'btn small', onclick: () => edit(d) }, 'Edit'), ' ',
      h('button', { class: 'btn small danger', 'aria-label': `Delete ${d.name}`, onclick: async () => {
        if (await confirmBox(`Delete ${d.name}?`) && await quiet(attempt(() => api('DELETE', '/doorbells/' + d.id), 'Deleted — press Apply changes').then(() => true))) route();
      } }, 'Delete')] },
  ], doors, 'No doorbells yet. Add one: you need its IP address and the username and password you use in the Reolink app.'));

  if (doors.length) visitLog(c, doors);

  async function edit(d) {
    const used = new Set([...exts.map((e) => e.number), ...groups.map((g) => g.number), ...pages.map((g) => g.number), ...doors.map((x) => x.number)]);
    let free = '199'; for (let n = 199; n > 150 && used.has(String(n)); n--) free = String(n - 1);
    const v = d ? { ...d, ring_to: `${d.ring.type}:${d.ring.target}` } : { name: 'Front Door', number: free, rtsp_port: 554, username: 'admin', password: '', stream_path: 'h264Preview_01_sub',
      talk: true, transcribe: true, ring_seconds: 30, unlock_key: '#', visitor_entity: '', unlock_entity: '', ring_to: targets[0]?.[0] || '' };
    let entities = [];
    if (settings.ha_token) { try { entities = await api('GET', '/ha/entities'); } catch { /* free text still works */ } }
    const visitors = entities.filter((e) => /^binary_sensor\..*(visitor|doorbell|press|ring)/.test(e.id));
    const locks = entities.filter((e) => /^(lock|switch|script|button|input_boolean)\./.test(e.id));
    const f = form([
      { key: 'name', label: 'Name (shown on the phones)', placeholder: 'Front Door', half: true },
      { key: 'number', label: 'Dial to talk at the door', half: true, hint: 'An internal number, like an extension.' },
      { key: 'host', label: 'Doorbell IP address', placeholder: '192.168.1.60', half: true, hint: 'Reserve it in your router so it doesn’t change.' },
      { key: 'rtsp_port', label: 'RTSP port', type: 'number', min: 1, max: 65535, half: true },
      { key: 'username', label: 'Username', half: true },
      { key: 'password', label: 'Password', type: 'secret', half: true, hint: 'Stored on this box only; never sent to phones or the browser.' },
      { key: 'ring_to', label: 'When pressed, ring', type: 'select', options: targets.length ? targets : [['', 'Add a phone first']] },
      { key: 'ring_seconds', label: 'Ring for (seconds)', type: 'number', min: 5, max: 120, half: true },
      { key: 'talk', label: 'Talk through the doorbell speaker', type: 'checkbox', half: true, hint: 'Off = listen only.' },
      { key: 'transcribe', label: 'Write down what’s said', type: 'checkbox', half: true, hint: 'Uses the Whisper server on the Voices page. Text only — no audio is kept.' },
      { key: 'visitor_entity', label: 'Home Assistant doorbell sensor', type: 'custom', render: (val) => {
        const i = h('input', { type: 'text', value: val || '', list: 'dl-vis', placeholder: 'binary_sensor.front_door_visitor', 'aria-label': 'Home Assistant doorbell sensor' });
        return { el: h('div', { class: 'field' }, h('label', {}, 'Home Assistant doorbell sensor'), i,
          h('datalist', { id: 'dl-vis' }, (visitors.length ? visitors : entities.filter((e) => e.id.startsWith('binary_sensor.'))).map((e) => h('option', { value: e.id }, e.name))),
          h('div', { class: 'hint' }, 'Reolink shows it as “… Visitor”. Leave empty to use only the webhook.')), get: () => i.value.trim() };
      } },
      { key: 'unlock_entity', label: 'Open the door with', type: 'custom', render: (val) => {
        const i = h('input', { type: 'text', value: val || '', list: 'dl-lock', placeholder: 'lock.front_door (optional)', 'aria-label': 'Open the door with' });
        return { el: h('div', { class: 'field' }, h('label', {}, 'Open the door with'), i,
          h('datalist', { id: 'dl-lock' }, locks.map((e) => h('option', { value: e.id }, e.name))),
          h('div', { class: 'hint' }, 'A lock, switch, script or button in Home Assistant. Optional.')), get: () => i.value.trim() };
      } },
      { key: 'unlock_key', label: 'Phone key that opens it', type: 'select', options: ['#', '*', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9'].map((k) => [k, k]), half: true },
      { key: 'stream_path', label: 'Stream path (advanced)', half: true, hint: 'Reolink: h264Preview_01_sub. Other brands: see their RTSP docs.' },
    ], v);
    const saved = await modal(d ? `Edit ${d.name}` : 'Add a doorbell', f.el, { wide: true, onSave: () => {
      const x = f.values();
      const [type, target] = (x.ring_to || ':').split(':');
      delete x.ring_to;
      const body = { ...(d || {}), ...x, ring: { type, target, number: '' } };
      delete body.id; delete body.hook_key; delete body.last_ring; delete body.last_error;
      return d ? api('PUT', '/doorbells/' + d.id, body) : api('POST', '/doorbells', body);
    } });
    if (saved) {
      toast('Saved — press Apply changes, then Test');
      route();
    }
  }

  // Live camera view. The stream stops when the sheet closes.
  async function watch(d) {
    const img = h('img', { class: 'doorpic', alt: `Live view from ${d.name}` });
    const status = h('p', { class: 'muted small' }, 'Connecting to the camera…');
    img.addEventListener('load', () => status.classList.add('hidden'), { once: true });
    img.addEventListener('error', () => { status.textContent = 'Couldn’t get video from the doorbell. Run Test to see why.'; status.classList.remove('hidden'); });
    img.src = `/api/doorbells/${d.id}/live?t=${Date.now()}`;
    await modal(`${d.name} — live`, h('div', {}, status, img), { saveLabel: 'Done', cancelLabel: 'Close', onSave: () => true });
    img.removeAttribute('src');
    img.src = 'data:,';
  }

  async function test(d) {
    const out = h('div', {}, h('p', { class: 'muted' }, 'Connecting to the doorbell…'));
    const img = h('img', { alt: `Picture from ${d.name}`, class: 'doorpic hidden' });
    const hook = h('div');
    modal(`Test ${d.name}`, h('div', {}, out, img, hook), { saveLabel: 'Done', cancelLabel: 'Close', onSave: () => true });
    const rows = (r) => {
      const line = (ok, text, bad) => h('li', { class: ok ? 'ok' : 'bad' }, icon(ok ? 'check' : 'x'), ' ', ok ? text : bad);
      return h('ul', { class: 'doorcheck' },
        line(r.ok, 'Connected and signed in', r.error || 'Couldn’t connect'),
        r.ok ? line(r.mic_usable, `You’ll hear the door (${r.mic_codec})`, r.mic_codec ? `The doorbell sends ${r.mic_codec} audio, which SipDeck can’t play (is ffmpeg installed?)` : 'The stream has no audio — turn on “Record audio” in the doorbell settings') : null,
        r.ok ? line(r.talk_usable, `You can talk through it (${r.talk_codec}, ONVIF two-way audio)`,
          r.backchannel ? `The doorbell offers ${r.talk_codec || 'no'} talk-back audio SipDeck can’t send yet` : 'The doorbell didn’t offer two-way audio over RTSP — update its firmware and make sure ONVIF is on (Settings → Network → Advanced → Server settings)') : null);
    };
    try {
      const r = await api('POST', `/doorbells/${d.id}/test`);
      clear(out).append(rows(r));
      if (r.ok) {
        try {
          const res = await fetch(`/api/doorbells/${d.id}/snapshot`);
          if (res.ok) { img.src = URL.createObjectURL(await res.blob()); img.classList.remove('hidden'); }
        } catch { /* no picture: audio may still work */ }
      }
    } catch (e) { clear(out).append(h('div', { class: 'note warn' }, e.message)); }
    try {
      const k = await api('GET', `/doorbells/${d.id}/hook`);
      const pre = h('pre', { class: 'config' }, k.rest_command);
      hook.append(h('details', { class: 'mt' }, h('summary', {}, 'Webhook address (for other automations)'),
        h('p', {}, 'POST to this address to ring the phones. Anyone on your network who has it can ring them, so keep it private.'),
        h('div', { class: 'row' }, h('code', { class: 'mono wrap' }, k.url), ' ', h('button', { class: 'btn small', type: 'button', onclick: () => copy(k.url, 'Address copied') }, 'Copy')),
        h('p', { class: 'mt' }, 'In Home Assistant’s configuration.yaml, then call ', h('code', {}, k.service), ' from an automation:'), pre,
        h('button', { class: 'btn small', type: 'button', onclick: () => copy(k.rest_command, 'Copied') }, 'Copy YAML'), ' ',
        h('button', { class: 'btn small danger', type: 'button', onclick: async () => {
          if (!await confirmBox('Make a new webhook address? The old one stops working.', 'Make new address')) return;
          const n = await quiet(attempt(() => api('POST', `/doorbells/${d.id}/newkey`), 'New address made'));
          if (n) { hook.querySelector('code').textContent = n.url; pre.textContent = n.rest_command; }
        } }, 'New address')));
    } catch { /* PBX address not set */ }
  }
}

// The visit log: every press, with a snapshot, who answered and what was
// said. While a visit is live it refreshes every two seconds.
function visitLog(c, doors) {
  const list = h('div', { class: 'visits' });
  const clearBtn = h('button', { class: 'btn small danger', onclick: async () => {
    if (!await confirmBox('Delete every finished visit, with its pictures and transcripts?', 'Delete all')) return;
    if (await quiet(attempt(() => api('DELETE', '/visits'), 'Visit log cleared'))) refresh();
  } }, 'Delete all');
  c.append(h('div', { class: 'section-head mt' }, h('h2', {}, 'Visits'), clearBtn), list);
  const many = doors.length > 1;
  let last = '', timer = 0;

  async function refresh() {
    clearTimeout(timer);
    if (!list.isConnected && last) return;
    let vs;
    try { vs = await api('GET', '/visits?limit=50'); } catch { vs = null; }
    if (vs) {
      const key = JSON.stringify(vs);
      if (key !== last) { last = key; draw(vs); }
    }
    const busyNow = vs && vs.some((v) => v.status === 'live' || v.status === 'ringing' || v.pending > 0);
    timer = setTimeout(() => { if (list.isConnected) refresh(); }, busyNow ? 2000 : 15000);
  }

  function status(v) {
    const secs = v.answered && v.ended ? (new Date(v.ended) - new Date(v.answered)) / 1000 : 0;
    switch (v.status) {
      case 'ringing': return [pill('Ringing', 'accent')];
      case 'live': return [pill('Live', 'ok'), v.answered_by ? ` ${v.answered_by}` : ''];
      case 'missed': return [pill('Missed', 'warn')];
      default: return [pill(v.kind === 'call' ? 'You called the door' : `Answered${v.answered_by ? ' by ' + v.answered_by : ''}`), ' ', h('span', { class: 'muted' }, fmtSecs(secs))];
    }
  }

  function draw(vs) {
    clear(list);
    clearBtn.disabled = !vs.length;
    if (!vs.length) { list.append(h('p', { class: 'muted' }, 'No visits yet. Each press shows up here with a picture and, if you turn it on, what was said.')); return; }
    for (const v of vs) {
      const pic = v.snapshot ? h('img', { class: 'visitpic', alt: `${v.door_name} at ${fmtTime(v.time)}`, src: `/api/visits/${v.id}/snapshot`, loading: 'lazy' })
        : h('div', { class: 'visitpic none' }, icon('doorbell'));
      const lines = v.lines.length ? h('ol', { class: 'chat' }, v.lines.map((l) => h('li', { class: l.who === 'you' ? 'you' : 'visitor' },
        h('span', { class: 'who' }, l.who === 'you' ? 'You' : 'Visitor', ' · ', fmtSecs(l.at)), h('span', { class: 'said' }, l.text)))) : null;
      list.append(h('div', { class: 'card visit' + (v.status === 'live' || v.status === 'ringing' ? ' now' : '') }, pic,
        h('div', { class: 'visitbody' },
          h('div', { class: 'row between' },
            h('div', {}, h('b', {}, many ? `${v.door_name} · ` : '', fmtTime(v.time)), ' ', ...status(v), v.unlocked ? [' ', pill('Door opened', 'ok')] : null),
            h('button', { class: 'btn small ghost', 'aria-label': 'Delete this visit', title: 'Delete', onclick: async () => {
              if (await quiet(attempt(() => api('DELETE', '/visits/' + v.id), 'Visit deleted').then(() => true))) refresh();
            } }, icon('x'))),
          h('div', { class: 'muted small' }, v.via),
          lines,
          v.pending > 0 ? h('p', { class: 'muted small' }, 'Writing down what was said…') : null,
          !lines && !v.pending && v.transcribe && v.ended ? h('p', { class: 'muted small' }, 'Nothing was said.') : null,
          v.note ? h('div', { class: 'note warn small' }, v.note) : null)));
    }
  }
  refresh();
}
