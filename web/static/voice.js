// Text-to-speech: voice picker, composer, "Write it" sheet, Voice studio.
import { h, clear, api, toast, attempt, modal, busy, icon, tile, form, pill, fmtSecs, confirmBox } from './ui.js';

const MAX = 1500;
const PROVIDER = { piper: 'Piper · Home Assistant', openai: 'OpenAI', elevenlabs: 'ElevenLabs' };
export const CATEGORIES = [['prompt', 'Menu prompt'], ['wakeup', 'Wake-up recording'], ['greeting', 'Greeting'], ['moh', 'Hold music']];

// ---------- voices (cached for a minute) ----------
let voiceCache = null; let voiceAt = 0;
export async function loadVoices(force) {
  if (!force && voiceCache && Date.now() - voiceAt < 60000) return voiceCache;
  voiceCache = await api('GET', '/speech/voices');
  voiceAt = Date.now();
  return voiceCache;
}
export const forgetVoices = () => { voiceCache = null; };
// en_US-lessac-high -> "Lessac · English (US) · high"
const LANGS = { en: 'English', es: 'Spanish', fr: 'French', de: 'German', it: 'Italian', pt: 'Portuguese', nl: 'Dutch', ru: 'Russian', zh: 'Chinese', ja: 'Japanese', pl: 'Polish', sv: 'Swedish', no: 'Norwegian', da: 'Danish', fi: 'Finnish', uk: 'Ukrainian', tr: 'Turkish', ar: 'Arabic', hi: 'Hindi' };
export function prettyVoice(name) {
  const m = /^([a-z]{2,3})_([A-Z]{2})-(.+?)(?:-(x_low|low|medium|high))?$/.exec(name || '');
  if (!m) return name;
  const who = m[3].replace(/[_-]+/g, ' ').replace(/\b\w/g, (c) => c.toUpperCase());
  return [who, `${LANGS[m[1]] || m[1]} (${m[2]})`, m[4] ? m[4].replace('x_', 'extra ') + ' quality' : ''].filter(Boolean).join(' · ');
}

export function voiceLabel(id, voices) {
  if (!id) return 'Default voice';
  const [base, spk] = id.split('#');
  const v = (voices || voiceCache?.voices || []).find((x) => x.id === base);
  return prettyVoice(v ? v.name : base.replace(/^[a-z]+:/, '')) + (spk ? ` · ${spk}` : '');
}

// ---------- shared audio player (one sound at a time) ----------
const player = new Audio();
let playingBtn = null;
function resetBtn() { if (playingBtn) { playingBtn.replaceChildren(icon('play', 'fill')); playingBtn.setAttribute('aria-label', playingBtn.title || 'Play'); } playingBtn = null; }
player.addEventListener('ended', resetBtn);
player.addEventListener('pause', resetBtn);
export function playButton(srcFn, label = 'Play') {
  const b = h('button', { class: 'btn icon small', type: 'button', 'aria-label': label, title: label });
  b.append(icon('play', 'fill'));
  b.onclick = () => {
    if (playingBtn === b) { player.pause(); return; }
    const src = srcFn();
    if (!src) { toast('Nothing to play yet'); return; }
    player.pause();
    player.src = src;
    player.play().then(() => { playingBtn = b; b.replaceChildren(icon('stop', 'fill')); b.setAttribute('aria-label', 'Stop'); })
      .catch(() => toast('Could not play that file', true));
  };
  return b;
}

// ---------- voice picker ----------
export function voicePicker(value, { allowDefault = true, onChange } = {}) {
  const sel = h('select', { 'aria-label': 'Voice' }, h('option', { value: '' }, 'Loading voices…'));
  const spk = h('select', { 'aria-label': 'Speaker', hidden: true });
  const note = h('div', { class: 'hint', hidden: true });
  let voices = [];
  const [base0, spk0] = (value || '').split('#');
  const fillSpeakers = (want) => {
    const v = voices.find((x) => x.id === sel.value);
    clear(spk);
    spk.hidden = !v?.speakers?.length;
    (v?.speakers || []).forEach((s) => spk.append(h('option', { value: s }, s)));
    if (want && v?.speakers?.includes(want)) spk.value = want;
  };
  const changed = () => { fillSpeakers(); onChange?.(); };
  sel.onchange = changed; spk.onchange = () => onChange?.();
  const ready = loadVoices().then((res) => {
    voices = res.voices || [];
    clear(sel);
    if (allowDefault) sel.append(h('option', { value: '' }, res.default ? `Default — ${voiceLabel(res.default, voices)}` : 'Default voice (not set)'));
    const groups = {};
    for (const v of voices) (groups[v.provider] ||= []).push(v);
    for (const [p, list] of Object.entries(groups)) {
      sel.append(h('optgroup', { label: PROVIDER[p] || p }, list.map((v) => h('option', { value: v.id }, v.provider === 'piper' ? prettyVoice(v.name) : v.name))));
    }
    if (base0 && !voices.some((v) => v.id === base0)) sel.append(h('option', { value: base0 }, voiceLabel(base0) + ' (unavailable)'));
    sel.value = base0 || (allowDefault ? '' : res.default?.split('#')[0] || voices[0]?.id || '');
    fillSpeakers(spk0);
    const errs = Object.entries(res.errors || {});
    if (!voices.length) {
      note.hidden = false;
      note.replaceChildren(errs.length ? `Voice server problem: ${errs.map(([k, m]) => `${PROVIDER[k] || k}: ${m}`).join('; ')}. ` : 'No voices yet. ',
        h('a', { href: '#/voice', onclick: () => { sessionStorage.setItem('voiceTab', 'servers'); if (location.hash === '#/voice') window.dispatchEvent(new HashChangeEvent('hashchange')); } }, 'Connect a voice server →'));
    } else if (errs.length) {
      note.hidden = false;
      note.replaceChildren(errs.map(([k, m]) => `${PROVIDER[k] || k}: ${m}`).join('; '));
    }
    onChange?.();
  }).catch((e) => { clear(sel); sel.append(h('option', { value: '' }, 'Voices unavailable')); note.hidden = false; note.textContent = e.message; });
  return {
    el: h('div', {}, h('div', { class: 'inline-field' }, sel, spk), note),
    get: () => (sel.value ? sel.value + (spk.hidden || !spk.value ? '' : '#' + spk.value) : ''),
    provider: () => (sel.value ? sel.value.split(':')[0] : (voiceCache?.default || '').split(':')[0]),
    ready,
  };
}

// ---------- composer ----------
const STARTERS = [
  'Good morning! It’s time to rise and shine.',
  'Please enter your wake-up time as four digits. For example, zero seven three zero.',
  'Press 1 for AM, or 2 for PM.',
  'Press 1 if you’re awake, or 2 to snooze for ten more minutes.',
  'You’re all set. Sweet dreams!',
  'Ahoy, matey! The sun be up and so should ye!',
];

export function composer({ text = '', voice = '', style = '', starters = true } = {}) {
  let preview = null; // {id, seconds, key}
  const ta = h('textarea', { placeholder: 'Type what it should say…', maxlength: MAX * 2, 'aria-label': 'Text to speak' });
  ta.value = text;
  const count = h('span');
  const styleIn = h('input', { type: 'text', value: style, maxlength: 500, placeholder: 'e.g. a cheerful pirate, slow and warm, whispering' });
  const styleField = h('div', { class: 'field' }, h('label', {}, 'Style directions'), styleIn, h('div', { class: 'hint' }, 'OpenAI voices follow these. Piper voices ignore them — pick a different voice instead.'));
  const vp = voicePicker(voice, { onChange: () => { styleField.hidden = vp.provider() !== 'openai'; stale(); } });
  const audio = h('audio', { controls: true, preload: 'auto', hidden: true });
  const ph = h('span', { class: 'ph' }, 'Press Generate to hear it.');
  const wave = h('span', { class: 'wave', hidden: true }, h('i'), h('i'), h('i'), h('i'), h('i'));
  const secs = h('span', { class: 'muted small-text' });
  const gen = h('button', { class: 'btn primary', type: 'button' }, icon('sparkle'), 'Generate');
  const key = () => JSON.stringify([ta.value.trim(), vp.get(), styleField.hidden ? '' : styleIn.value.trim()]);
  const stale = () => {
    const n = [...ta.value].length;
    count.textContent = `${n} / ${MAX}`;
    count.className = n > MAX ? 'over' : '';
    if (preview && preview.key !== key()) { gen.textContent = ''; gen.append(icon('refresh'), 'Regenerate'); }
  };
  ta.oninput = stale; styleIn.oninput = stale;
  const generate = async () => {
    const k = key();
    const [t, v, st] = JSON.parse(k);
    if (!t) { ta.focus(); throw new Error('Type something to say first'); }
    wave.hidden = false; ph.hidden = true; audio.hidden = true; secs.textContent = 'Generating…';
    try {
      const r = await busy(gen, () => api('POST', '/tts/preview', { text: t, voice: v, style: st }));
      preview = { ...r, key: k };
      audio.src = `/api/tts/preview/${r.id}`;
      audio.hidden = false;
      secs.textContent = fmtSecs(r.seconds);
      gen.textContent = ''; gen.append(icon('sparkle'), 'Generate');
      audio.play().catch(() => {});
      return preview;
    } catch (e) { ph.hidden = false; secs.textContent = ''; throw e; } finally { wave.hidden = true; }
  };
  gen.onclick = () => generate().catch((e) => toast(e.message, true));
  ta.onkeydown = (e) => { if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) { e.preventDefault(); gen.click(); } };
  const chips = starters ? h('div', { class: 'suggest' }, STARTERS.map((s) => h('button', { class: 'btn small', type: 'button', onclick: () => {
    ta.value = ta.value.trim() ? ta.value.trimEnd() + ' ' + s : s; stale(); ta.focus();
  } }, s.length > 38 ? s.slice(0, 36) + '…' : s))) : null;
  stale();
  const el = h('div', { class: 'composer' },
    h('div', { class: 'field' }, h('label', {}, 'Voice'), vp.el),
    styleField,
    h('div', { class: 'field' }, h('label', {}, 'Script'), ta,
      h('div', { class: 'meta' }, h('span', {}, 'Tip: commas and periods add pauses. Write numbers the way they should be said. ⌘↩ to generate.'), count)),
    chips,
    h('div', { class: 'player' }, gen, wave, ph, audio, secs));
  styleField.hidden = true;
  return {
    el,
    // Ensure a preview exists for the current text/voice/style.
    current: async () => (preview && preview.key === key() ? preview : generate()),
    text: () => ta.value.trim(),
    focus: () => ta.focus(),
  };
}

// ---------- "Write it" sheet ----------
// opts: {title, text, voice, style, name, category, fixedCategory, replace, replaceName}
// Resolves to the saved media item, or null.
export function ttsSheet(opts = {}) {
  const comp = composer({ text: opts.text, voice: opts.voice, style: opts.style, starters: !opts.text });
  const f = form([
    { key: 'name', label: 'Save as', placeholder: 'Name in your library (optional)', half: !opts.fixedCategory },
    opts.fixedCategory ? null : { key: 'category', label: 'Use for', type: 'select', options: CATEGORIES, half: true },
    opts.replace ? { key: 'replace', label: `Update “${opts.replaceName || 'this file'}” in place`, type: 'checkbox', hint: 'Keeps it everywhere it’s already used. Turn off to save a new copy.' } : null,
  ].filter(Boolean), { name: opts.name || '', category: opts.category || 'prompt', replace: !!opts.replace });
  return modal(opts.title || 'Write a prompt', h('div', { class: 'form' }, comp.el, f.el), {
    wide: true, saveLabel: 'Save',
    onSave: async () => {
      const p = await comp.current();
      const v = f.values();
      const m = await api('POST', '/tts/save', { id: p.id, name: v.name, category: opts.fixedCategory || v.category, replace: v.replace ? opts.replace : '' });
      toast(v.replace ? 'Updated' : 'Saved to your library');
      return m;
    },
  });
}

// ---------- Voice studio page ----------
export async function voicePage(c, { header, onMediaChange }) {
  header(c, 'Voice studio', 'Write prompts and hear them instantly in a natural voice — then use them in wake-up menus, characters and greetings.');
  const tab = sessionStorage.getItem('voiceTab') || 'write';
  c.append(h('div', { class: 'tabs' }, [['write', 'Write'], ['library', 'Spoken prompts'], ['servers', 'Voice servers']].map(([k, l]) =>
    h('button', { class: k === tab ? 'active' : '', onclick: () => { sessionStorage.setItem('voiceTab', k); voicePage(clear(c), { header, onMediaChange }); } }, l))));

  if (tab === 'write') {
    const comp = composer({});
    const f = form([{ key: 'name', label: 'Name', placeholder: 'e.g. Pirate — good morning', half: true },
      { key: 'category', label: 'Use for', type: 'select', options: CATEGORIES, half: true }], { category: sessionStorage.getItem('voiceCat') || 'wakeup' });
    const save = h('button', { class: 'btn primary', type: 'button' }, icon('check'), 'Save to library');
    save.onclick = () => busy(save, async () => {
      try {
        const p = await comp.current();
        const v = f.values();
        sessionStorage.setItem('voiceCat', v.category);
        await api('POST', '/tts/save', { id: p.id, ...v });
        toast('Saved — find it under Spoken prompts or in any sound picker');
        onMediaChange?.();
      } catch (e) { toast(e.message, true); }
    });
    c.append(h('div', { class: 'card' }, comp.el), h('div', { class: 'card' }, f.el, h('div', { class: 'row mt' }, h('span', { class: 'spacer' }), save)));
    setTimeout(() => comp.focus(), 50);
  } else if (tab === 'library') {
    const media = ((await api('GET', '/media')) || []).filter((m) => m.text);
    const voices = (await loadVoices().catch(() => ({ voices: [] }))).voices;
    if (!media.length) { c.append(h('div', { class: 'card empty' }, 'Nothing yet. Write a prompt and save it — it will show up here.')); return; }
    c.append(h('div', { class: 'table-wrap' }, h('table', {}, h('tbody', {}, media.map((m) => h('tr', {},
      h('td', {}, playButton(() => `/api/media/${m.id}/audio`)),
      h('td', {}, h('div', { class: 'namecell' }, h('div', {}, h('div', { class: 't' }, m.name), h('div', { class: 'muted clamp small-text' }, m.text)))),
      h('td', {}, pill(voiceLabel(m.voice, voices), 'accent')),
      h('td', { class: 'muted' }, fmtSecs(m.seconds)),
      h('td', { class: 'actions' },
        h('button', { class: 'btn small', onclick: async () => {
          const r = await ttsSheet({ title: 'Edit prompt', text: m.text, voice: m.voice, style: m.style, name: m.name, category: m.category, replace: m.id, replaceName: m.name });
          if (r) { onMediaChange?.(); voicePage(clear(c), { header, onMediaChange }); }
        } }, icon('pencil'), 'Edit'),
        h('button', { class: 'btn small danger', onclick: async () => {
          if (await confirmBox(`Delete “${m.name}”?`)) { await attempt(() => api('DELETE', '/media/' + m.id), 'Deleted'); voicePage(clear(c), { header, onMediaChange }); }
        } }, 'Delete'))))))));
  } else {
    const sp = await api('GET', '/speech');
    const f = form([
      { key: 'piper_host', label: 'Piper host (text-to-speech)', placeholder: 'e.g. 192.168.1.20 or homeassistant.local', half: true },
      { key: 'piper_port', label: 'Port', type: 'number', min: 1, max: 65535, half: true },
      { key: 'whisper_host', label: 'Whisper host (speech-to-text)', placeholder: 'usually the same box', half: true },
      { key: 'whisper_port', label: 'Port', type: 'number', min: 1, max: 65535, half: true },
      { key: 'language', label: 'Language', placeholder: 'en', half: true, hint: 'Filters Piper voices, e.g. en, en_US, es.' },
      { key: 'default_voice', label: 'Default voice', type: 'custom', half: true, render: (v) => { const p = voicePicker(v, { allowDefault: false }); return { el: h('div', { class: 'field' }, h('label', {}, 'Default voice'), p.el), get: p.get }; } },
      { key: 'transcribe', label: 'Transcribe voicemail with Whisper', type: 'checkbox', hint: 'New messages get a text transcript, shown on the Voicemail page and sent to your Home Assistant webhook.' },
      { key: 'openai_key', label: 'OpenAI API key (optional)', type: 'secret', placeholder: 'sk-…', hint: 'Adds OpenAI’s expressive voices that follow style directions. Text is sent to OpenAI when you generate.', half: true },
      { key: 'elevenlabs_key', label: 'ElevenLabs API key (optional)', type: 'secret', hint: 'Adds your ElevenLabs voices, including cloned ones.', half: true },
    ], sp);
    const status = h('div', { class: 'server-status' });
    const test = h('button', { class: 'btn', type: 'button' }, icon('radar'), 'Test connection');
    test.onclick = () => busy(test, async () => {
      try {
        const r = await api('POST', '/speech/test');
        status.replaceChildren(...['piper', 'whisper'].map((k) => pill(`${k === 'piper' ? 'Piper' : 'Whisper'}: ${r[k] === 'ok' ? 'connected' : r[k]}`, r[k] === 'ok' ? 'ok' : r[k] === 'not set' ? '' : 'bad')));
      } catch (e) { toast(e.message, true); }
    });
    const save = h('button', { class: 'btn primary', type: 'button' }, 'Save');
    save.onclick = () => busy(save, async () => {
      try { await api('PUT', '/speech', f.values()); forgetVoices(); toast('Saved'); test.click(); } catch (e) { toast(e.message, true); }
    });
    c.append(
      h('div', { class: 'card' }, h('div', { class: 'hero' }, tile('wave', true), h('div', {},
        h('h3', {}, 'Runs on your Home Assistant box'),
        h('div', { class: 'muted' }, 'In Home Assistant open Settings → Add-ons and install “Piper” and “Whisper”. Then enter that computer’s address here — Piper listens on port 10200 and Whisper on 10300. Nothing leaves your network unless you add a cloud key.')))),
      h('div', { class: 'card' }, f.el, h('div', { class: 'row mt' }, status, h('span', { class: 'spacer' }), test, save)));
  }
}
