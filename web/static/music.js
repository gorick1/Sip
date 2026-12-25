// Music Assistant: phones as speakers, playlists as hold music, songs as
// ringtones.
import { h, clear, api, toast, attempt, pill, form, busy, modal, confirmBox, icon, table, fmtSecs } from './ui.js';
import { playButton } from './voice.js';

const quiet = (pr) => pr.catch(() => null);
const STATE = { playing: ['Playing', 'ok'], paused: ['Paused', ''], idle: ['Ready', ''] };

// statusEl is a player's status pill, updated in place by the refresh.
function statusEl(kind, ref, p) {
  return h('span', { class: 'mst', 'data-player': kind + ':' + ref }, p && p.on_hold ? pill(`${p.on_hold} on hold`, 'ok') : statusPill(p));
}

function statusPill(p) {
  if (!p) return pill('Off');
  if (!p.connected) return pill('Not connected', 'warn');
  const [t, k] = STATE[p.state] || STATE.idle;
  return pill(t, k);
}

// pickMedia lets someone choose a playlist ('playlists') or a song
// ('tracks') from Music Assistant. Resolves to {uri, name} or null.
export function pickMedia(kind, title) {
  return new Promise((resolve) => {
    let chosen = null;
    const q = h('input', { type: 'search', id: 'ma-search', placeholder: kind === 'tracks' ? 'Search for a song or artist' : 'Filter playlists', autocomplete: 'off' });
    const list = h('div', { class: 'group pick-list', id: 'ma-results', role: 'listbox' });
    const note = h('div', { class: 'muted small-text' });
    let timer; let seq = 0; let saveBtn;
    const load = async () => {
      const my = ++seq;
      const term = q.value.trim();
      if (kind === 'tracks' && !term) { clear(list); note.textContent = 'Type to search your Music Assistant library.'; return; }
      note.textContent = 'Searching…';
      try {
        const items = await api('GET', `/music/${kind}?q=${encodeURIComponent(term)}`);
        if (my !== seq) return;
        clear(list);
        note.textContent = items.length ? '' : (kind === 'tracks' ? 'No songs found.' : 'No playlists found.');
        for (const it of items) {
          const row = h('button', { class: 'group-row link', type: 'button', role: 'option', 'data-uri': it.uri },
            h('span', { class: 'ic-cell' }, icon('music')),
            h('div', { class: 'gt' }, h('div', { class: 't' }, it.name), h('div', { class: 'muted small-text' }, kind === 'tracks' ? [it.artist, it.duration ? ' · ' + fmtSecs(it.duration) : ''] : it.provider || '')),
            icon('check', 'tick'));
          row.onclick = () => {
            chosen = { uri: it.uri, name: it.name, artist: it.artist, duration: it.duration };
            list.querySelectorAll('.sel').forEach((x) => x.classList.remove('sel'));
            row.classList.add('sel');
          };
          row.ondblclick = () => { row.onclick(); saveBtn?.click(); };
          list.append(row);
        }
      } catch (e) { if (my === seq) { clear(list); note.textContent = e.message; } }
    };
    q.oninput = () => { clearTimeout(timer); timer = setTimeout(load, 300); };
    load();
    modal(title, h('div', {}, q, h('div', { class: 'mt' }), note, list), {
      saveLabel: 'Choose',
      init: ({ save }) => { saveBtn = save; q.focus(); },
      onSave: () => { if (!chosen) throw new Error(kind === 'tracks' ? 'Pick a song.' : 'Pick a playlist.'); return chosen; },
    }).then((r) => resolve(r || null));
  });
}

// mohSourceField is the hold-music editor's "Plays" choice: the class's own
// files, or a Music Assistant playlist (with the files as a fallback).
export function mohSourceField(obj) {
  return {
    key: 'source', label: 'Plays', type: 'custom', render: (v) => {
      let src = v || '';
      const files = h('button', { type: 'button', id: 'moh-src-files' }, 'Our own files');
      const ma = h('button', { type: 'button', id: 'moh-src-ma' }, 'Music Assistant playlist');
      const pl = h('div', { class: 'row mt' });
      const draw = () => {
        files.classList.toggle('active', src === ''); ma.classList.toggle('active', src === 'ma');
        files.setAttribute('aria-pressed', String(src === '')); ma.setAttribute('aria-pressed', String(src === 'ma'));
        clear(pl);
        if (src !== 'ma') { pl.hidden = true; return; }
        pl.hidden = false;
        pl.append(obj.playlist ? h('span', { id: 'moh-playlist' }, icon('music'), ' ', h('b', {}, obj.playlist_name || obj.playlist)) : h('span', { class: 'muted' }, 'No playlist chosen'),
          h('button', { class: 'btn small', type: 'button', id: 'moh-pick', onclick: async () => {
            const r = await pickMedia('playlists', 'Hold music playlist');
            if (r) { obj.playlist = r.uri; obj.playlist_name = r.name; draw(); }
          } }, obj.playlist ? 'Change' : 'Choose playlist'));
      };
      files.onclick = () => { src = ''; draw(); };
      ma.onclick = () => { src = 'ma'; draw(); };
      draw();
      return {
        el: h('div', { class: 'field' }, h('label', {}, 'Plays'), h('div', { class: 'seg', role: 'group' }, files, ma), pl,
          h('div', { class: 'hint' }, 'A Music Assistant playlist plays while someone is on hold and pauses after they leave. The files below play if Music Assistant can’t be reached.')),
        get: () => {
          if (src === 'ma' && !obj.playlist) throw new Error('Choose a Music Assistant playlist, or play our own files.');
          if (src !== 'ma') { obj.playlist = ''; obj.playlist_name = ''; }
          return src;
        },
      };
    },
  };
}

// mohPlaylistFields carry the chosen playlist into the saved class; they
// come after mohSourceField, which sets them.
export const mohPlaylistFields = (obj) => ['playlist', 'playlist_name'].map((key) => ({
  key, type: 'custom', render: () => ({ el: h('span', { hidden: true }), get: () => obj[key] || '' }),
}));

export async function musicPage(c, { header }) {
  header(c, 'Music', 'Play Music Assistant through your phones’ speakers, use its playlists as hold music, and turn a favourite song into a ringtone.');
  const box = h('div', { id: 'music' });
  c.append(box);
  let poll;
  let v = await api('GET', '/music');
  const [groups, media] = (await Promise.all([api('GET', '/pagegroups'), api('GET', '/media')])).map((x) => x || []);

  const save = async (settings, msg = 'Saved') => {
    const r = await quiet(attempt(() => api('PUT', '/music', settings), msg));
    if (r) { v = r; draw(); }
    return r;
  };

  function draw() {
    clearTimeout(poll);
    clear(box);
    const s = v.settings;
    const byRef = Object.fromEntries(v.players.map((p) => [p.kind + ':' + p.ref, p]));

    // ---- connection
    const f = form([
      { key: 'enabled', label: 'Use Music Assistant', type: 'checkbox', hint: 'SipDeck shows up in Music Assistant as Squeezebox players.' },
      { key: 'url', label: 'Music Assistant address', placeholder: 'http://192.168.1.20:8095', half: true },
      { key: 'token', label: 'Token', type: 'secret', placeholder: 'long-lived token', half: true,
        hint: 'In Music Assistant: Settings → Profile → Long-lived tokens. Needed from Music Assistant 2.7.' },
      { key: 'server', label: 'Slimproto address (optional)', placeholder: 'same host, port 3483', half: true,
        hint: 'Only if Music Assistant’s Squeezebox port isn’t 3483 on the same host.' },
    ], s);
    const check = h('div', { id: 'music-check', class: 'mt', hidden: true });
    const checkBtn = h('button', { class: 'btn', type: 'button', id: 'music-check-btn', onclick: (e) => busy(e.currentTarget, async () => {
      check.hidden = false;
      clear(check).append(h('span', { class: 'muted' }, 'Checking…'));
      try {
        const r = await api('POST', '/music/check');
        const missing = r.players.filter((p) => !p.in_music_assistant);
        clear(check).append(h('div', { class: 'note ok' }, h('b', {}, `Connected to Music Assistant ${r.version}. `),
          r.players.length ? (missing.length ? `${missing.length} of SipDeck’s players aren’t in Music Assistant yet — check its Squeezebox (Slimproto) provider is on.` : 'All of SipDeck’s players are there.') : 'Add a speaker below to play music on your phones.'));
      } catch (ex) { clear(check).append(h('div', { class: 'note bad' }, ex.message)); }
    }) }, 'Check connection');
    box.append(h('div', { class: 'card', id: 'music-conn' }, h('h3', {}, 'Connection'), f.el,
      h('div', { class: 'row mt' }, h('button', { class: 'btn primary', type: 'button', id: 'music-save', onclick: (e) => busy(e.currentTarget, () => save({ ...s, ...f.values() })) }, 'Save'), checkBtn),
      check));

    if (!s.enabled) {
      box.append(h('div', { class: 'note mt', id: 'music-off' }, 'Turn on Music Assistant above to add speakers, hold music and ringtones.'));
      ringtones(true);
      return;
    }

    // ---- speakers
    const spkRows = s.speakers.map((sp) => ({ ...sp, p: byRef['speaker:' + sp.id], g: groups.find((x) => x.id === sp.page_group) }));
    const editSpeaker = async (sp) => {
      if (!groups.length) { toast('Make a page group first (Intercom & paging).', true); return; }
      const sf = form([{ key: 'name', label: 'Name in Music Assistant', placeholder: 'Kitchen phones' },
        { key: 'page_group', label: 'Plays through', type: 'select', options: groups.map((g) => [g.id, `${g.name} (${g.members.length} phone${g.members.length === 1 ? '' : 's'})`]),
          hint: 'Music plays on these phones’ speakers, like a page. Phones on a call are left alone if the group skips busy phones.' }], sp || {});
      await modal(sp ? 'Edit speaker' : 'New speaker', sf.el, { onSave: async () => {
        const vals = sf.values();
        const list = sp ? s.speakers.map((x) => (x.id === sp.id ? { ...x, ...vals } : x)) : [...s.speakers, { id: '', ...vals }];
        const r = await api('PUT', '/music', { ...s, speakers: list });
        v = r; draw(); toast('Saved');
        return r;
      } });
    };
    box.append(h('div', { class: 'card', id: 'music-speakers' },
      h('div', { class: 'row' }, h('h3', {}, 'Speakers'), h('span', { class: 'spacer' }),
        h('button', { class: 'btn small primary', type: 'button', id: 'speaker-add', onclick: () => editSpeaker(null) }, icon('plus'), 'Add speaker')),
      h('p', { class: 'muted small-text' }, 'Each speaker is a page group that appears in Music Assistant as a player. Play to it from Music Assistant, Home Assistant or here.'),
      table([
        { label: 'Speaker', get: (r) => h('div', {}, h('b', {}, r.name), h('div', { class: 'muted small-text' }, r.g ? r.g.name : 'page group missing')) },
        { label: 'Status', get: (r) => statusEl('speaker', r.id, r.p) },
        { label: '', class: 'actions', get: (r) => [
          h('button', { class: 'btn small', type: 'button', onclick: async () => {
            const pl = await pickMedia('playlists', `Play on ${r.name}`);
            if (pl) await quiet(attempt(() => api('POST', `/music/speakers/${r.id}/play`, { uri: pl.uri, shuffle: true }), `Playing ${pl.name}`));
            refresh();
          } }, icon('play', 'fill'), 'Play'),
          h('button', { class: 'btn small', type: 'button', onclick: async () => { await quiet(attempt(() => api('POST', `/music/speakers/${r.id}/stop`), 'Stopped')); refresh(); } }, icon('stop', 'fill'), 'Stop'),
          h('button', { class: 'btn small', type: 'button', onclick: () => editSpeaker(r) }, 'Edit'),
          h('button', { class: 'btn small danger', type: 'button', onclick: async () => {
            if (await confirmBox(`Remove “${r.name}” from Music Assistant?`, 'Remove')) save({ ...s, speakers: s.speakers.filter((x) => x.id !== r.id) }, 'Removed');
          } }, 'Remove')] }],
      spkRows, groups.length ? 'No speakers yet. Add one to play music on your phones.' : 'Make a page group first (Intercom & paging), then add it here as a speaker.', { icon: 'music' })));

    // ---- hold music
    const holds = v.hold_classes || [];
    box.append(h('div', { class: 'card', id: 'music-hold' }, h('h3', {}, 'Hold music'),
      holds.length ? h('div', { class: 'group' }, holds.map((hc) => {
        const p = byRef['hold:' + hc.id];
        return h('div', { class: 'group-row' }, h('span', { class: 'ic-cell' }, icon('music')),
          h('div', { class: 'gt' }, h('div', { class: 't' }, hc.name), h('div', { class: 'muted small-text' }, hc.playlist || 'no playlist')),
          hc.everyone ? pill('Everyone', 'ok') : hc.phones ? pill(`${hc.phones} phone${hc.phones === 1 ? '' : 's'}`) : pill('Not used yet', 'warn'),
          hc.everyone ? null : h('button', { class: 'btn small', type: 'button', 'data-hold-use': hc.id, onclick: (e) => busy(e.currentTarget, async () => {
            const ok = await quiet(attempt(async () => {
              await api('PUT', '/settings', { ...await api('GET', '/settings'), default_moh: hc.id });
              return true;
            }, 'Saved — press Apply changes'));
            if (ok) { hc.everyone = true; holds.forEach((x) => { if (x !== hc) x.everyone = false; }); draw(); }
          }) }, 'Use for everyone'),
          statusEl('hold', hc.id, p));
      })) : h('p', { class: 'muted' }, 'No hold music comes from Music Assistant yet.'),
      h('div', { class: 'row mt' }, h('a', { class: 'btn small', href: '#/media', id: 'hold-link' }, 'Set up in Media & hold music'),
        h('span', { class: 'muted small-text' }, 'Edit a hold-music playlist and choose “Music Assistant playlist”. Then press “Use for everyone” here, or pick it for one person in People & rooms.'))));

    ringtones(false);
    poll = setTimeout(refresh, 5000);
  }

  // ---- ringtones
  function ringtones(off) {
    const tones = media.filter((m) => m.category === 'ringtone');
    let song = null;
    const songLbl = h('span', { id: 'rt-song', class: 'muted' }, 'No song chosen');
    const start = h('input', { type: 'number', id: 'rt-start', min: 0, max: 3600, value: 30 });
    const name = h('input', { type: 'text', id: 'rt-name', placeholder: 'Ringtone name', maxlength: 60 });
    const make = h('button', { class: 'btn primary', type: 'button', id: 'rt-make', disabled: off, onclick: () => busy(make, async () => {
      if (!song) { toast('Choose a song first.', true); return; }
      make.textContent = `Recording ${v.ringtone_seconds} seconds…`;
      try {
        const m = await api('POST', '/music/ringtone', { uri: song.uri, name: name.value.trim() || song.name, start: Number(start.value) || 0 });
        media.push(m);
        toast(`Made ringtone “${m.name}”`);
        draw();
      } catch (ex) { toast(ex.message, true); } finally { make.textContent = 'Make ringtone'; }
    }) }, 'Make ringtone');
    box.append(h('div', { class: 'card', id: 'music-ringtones' }, h('h3', {}, 'Ringtones'),
      h('p', { class: 'muted small-text' }, `Records ${v.ringtone_seconds} seconds of a song, starting where you choose. Then pick it in Phone settings → Ring tone (Yealink phones).`),
      off ? null : h('div', { class: 'form' },
        h('div', { class: 'field' }, h('label', {}, 'Song'), h('div', { class: 'row' }, songLbl, h('button', { class: 'btn small', type: 'button', id: 'rt-pick', onclick: async () => {
          const r = await pickMedia('tracks', 'Song for a ringtone');
          if (r) { song = r; clear(songLbl).append(h('b', {}, r.name), r.artist ? ' · ' + r.artist : ''); songLbl.classList.remove('muted'); if (!name.value) name.value = r.name.slice(0, 60); }
        } }, 'Choose song'))),
        h('div', { class: 'two' }, h('div', { class: 'field' }, h('label', { for: 'rt-start' }, 'Start at (seconds)'), start, h('div', { class: 'hint' }, 'Skip the intro: most choruses start 30–60 seconds in.')),
          h('div', { class: 'field' }, h('label', { for: 'rt-name' }, 'Name'), name)),
        h('div', { class: 'row' }, make)),
      tones.length ? h('div', { class: 'mt' }, table([
        { label: '', get: (m) => playButton(() => `/api/media/${m.id}/audio`) },
        { label: 'Ringtone', get: (m) => h('b', {}, m.name) },
        { label: 'Length', get: (m) => fmtSecs(m.seconds) },
        { label: '', class: 'actions', get: (m) => h('button', { class: 'btn small danger', type: 'button', onclick: async () => {
          if (!await confirmBox(`Delete ringtone “${m.name}”? Phones using it go back to their own ring.`)) return;
          await quiet(attempt(() => api('DELETE', '/media/' + m.id), 'Deleted'));
          media.splice(media.indexOf(m), 1); draw();
        } }, 'Delete') }], tones)) : null));
  }

  async function refresh() {
    if (!box.isConnected) return;
    const n = await api('GET', '/music').catch(() => null);
    if (!box.isConnected) return;
    if (n) {
      v.players = n.players;
      const by = Object.fromEntries(n.players.map((p) => [p.kind + ':' + p.ref, p]));
      box.querySelectorAll('.mst').forEach((el) => {
        const p = by[el.dataset.player];
        el.replaceChildren(p && p.on_hold ? pill(`${p.on_hold} on hold`, 'ok') : statusPill(p));
      });
    }
    poll = setTimeout(refresh, 5000);
  }
  draw();
}
