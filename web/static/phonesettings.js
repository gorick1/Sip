// Phone settings: pick one phone, several or all, and change them in a short
// form. Also pictures for their screens and saved sets (setting profiles).
import { forgetButton } from './phonesetup.js';
import { h, clear, api, toast, attempt, modal, confirmBox, pill, table, icon, busy, fmtTime, drawer, rowMenu } from './ui.js';

const BRAND = { yealink: 'Yealink', grandstream: 'Grandstream', poly: 'Poly', generic: 'Other' };

let defsCache = null;
export async function settingDefs() {
  if (!defsCache) defsCache = await api('GET', '/phone-settings');
  return defsCache;
}

// valueLabel shows "1 minute" instead of "60".
export function valueLabel(def, v) {
  if (v === undefined || v === '') return '';
  if (def.kind === 'secret') return '••••••';
  if (def.kind === 'range') return levelWord(def, v);
  const o = (def.options || []).find((x) => x[0] === v);
  return o ? o[1] : v;
}

// control renders the right input for a setting and returns {el, get}.
export function control(def, value, opts = {}) {
  if (def.kind === 'range') return slider(def, value, opts.blank);
  let el;
  if (def.kind === 'select') {
    const options = [...(def.options || [])];
    if (value && !options.some((o) => o[0] === value)) options.push([value, value]);
    el = h('select', { 'aria-label': def.label }, opts.blank ? h('option', { value: '' }, opts.blank) : null, options.map(([v, l]) => h('option', { value: v }, l)));
    el.value = value ?? (opts.blank ? '' : options[0]?.[0] ?? '');
  } else if (def.kind === 'number') {
    el = h('input', { type: 'number', min: def.min, max: def.max, value: value ?? '', placeholder: opts.blank || def.hint || '', 'aria-label': def.label });
  } else {
    el = h('input', { type: def.kind === 'secret' ? 'password' : 'text', value: value ?? '', placeholder: opts.blank || def.hint || '', autocomplete: 'off', 'aria-label': def.label });
  }
  return { el, get: () => el.value.trim() };
}

// settingsEditor: every setting, grouped, each blank = left as it is on the phone.
export function settingsEditor(defs, values) {
  values = values || {};
  const inputs = [];
  const groups = [...new Set(defs.map((d) => d.group))];
  const el = h('div', { class: 'form' }, groups.map((g) => [
    h('div', { class: 'group-label' }, g),
    h('div', { class: 'two' }, defs.filter((d) => d.group === g).map((d) => {
      const c = control(d, values[d.key], { blank: d.default ? `${valueLabel(d, d.default)} (standard)` : UNSET });
      inputs.push([d.key, c]);
      return h('div', { class: 'field' }, h('label', {}, d.label), c.el, d.hint ? h('div', { class: 'hint' }, d.hint) : null);
    })),
  ]));
  return { el, get: () => Object.fromEntries(inputs.map(([k, c]) => [k, c.get()]).filter(([, v]) => v !== '')) };
}

const phoneName = (p) => p.name || `${BRAND[p.vendor] || p.vendor} ${p.model || ''}`.trim();
const picURL = (id, w = 240, hh = 136) => `/api/pictures/${id}/image?w=${w}&h=${hh}`;

export async function phoneSettingsPage(c, ctx) {
  const { header, route } = ctx;
  const [defs, phones, profiles, pics] = await Promise.all([settingDefs(), api('GET', '/phones'), api('GET', '/settingprofiles'), api('GET', '/pictures')]);
  const data = { defs, phones: phones || [], profiles: profiles || [], pics: pics || [], ctx };
  const want = sessionStorage.getItem('psTab');
  const tab = want === 'pictures' || want === 'profiles' ? want : 'settings';
  header(c, 'Phone settings', { settings: 'Pick a phone, or all of them, and change how it rings and looks.', pictures: 'Photos for phones with a color screen.', profiles: 'Give several phones the same settings. Anything you set on one phone still wins.' }[tab]);
  c.append(h('div', { class: 'tabs' }, [['settings', 'Settings'], ['pictures', 'Pictures'], ...(data.profiles.length || tab === 'profiles' ? [['profiles', 'Saved sets']] : [])].map(([k, l]) =>
    h('button', { class: k === tab ? 'active' : '', type: 'button', onclick: () => { sessionStorage.setItem('psTab', k); route(); } }, l))));
  const inner = h('div');
  c.append(inner);
  c.append(h('div', { class: 'row mt' }, forgetButton(), h('span', { class: 'muted small-text' }, 'SipDeck keeps one password for signing in to your phones. This makes it forget it.')));
  if (tab === 'pictures') return picturesTab(inner, data);
  if (tab === 'profiles') return profilesTab(inner, data);
  return settingsTab(inner, data);
}

// ---------------- settings: choose phones on the left, change them on the right ----------------

// What people actually change. Everything else is under "More settings".
const COMMON = ['ringtone', 'ring_volume', 'intercom_allow', 'backlight_time', 'brightness', 'time_format', 'timezone'];
const MIXED = '__mixed';
// Sliders, with words so nobody has to guess what volume 11 sounds like.
const LEVELS = {
  ring_volume: [[0, 'Silent'], [5, 'Quiet'], [10, 'Medium'], [14, 'Loud'], [15, 'Loudest']],
  brightness: [[3, 'Dim'], [7, 'Medium'], [10, 'Bright']],
};
const friendly = (d) => (LEVELS[d.key] ? { ...d, kind: 'range', hint: '' } : d);
const levelWord = (def, v) => LEVELS[def.key].find(([top]) => Number(v) <= top)[1];
const UNSET = 'Not set';

// A slider that can also be "not set", so the phone keeps its own level.
function slider(def, value, blank) {
  const input = h('input', { type: 'range', min: def.min ?? 0, max: def.max, step: 1 });
  const word = h('span', { class: 'range-word' });
  const reset = h('button', { class: 'linkbtn small-text', type: 'button', 'aria-label': `Clear ${def.label.toLowerCase()}`, onclick: () => { set = false; draw(); input.dispatchEvent(new Event('change', { bubbles: true })); } }, 'Clear');
  let set = value !== undefined && value !== '';
  input.value = set ? value : String(Math.round((Number(def.max) + Number(def.min || 0)) / 2));
  const draw = () => {
    const t = set ? levelWord(def, input.value) : blank;
    word.textContent = t; input.setAttribute('aria-valuetext', t); input.classList.toggle('unset', !set); reset.hidden = !set;
  };
  const touch = () => { if (!set) { set = true; draw(); } };
  input.addEventListener('input', () => { set = true; draw(); });
  input.addEventListener('pointerup', () => { touch(); input.dispatchEvent(new Event('change', { bubbles: true })); });
  draw();
  return { el: h('div', { class: 'range' }, input, h('div', { class: 'range-foot' }, word, reset)), input, get: () => (set ? input.value : '') };
}

function settingsTab(c, { defs, phones, profiles, pics, ctx }) {
  if (!phones.length) {
    c.append(h('div', { class: 'card empty' }, 'No desk phones yet. ', h('a', { href: '#/phones' }, 'Find your phones'), ' first, then change them here.'));
    return;
  }
  let picked = new Set(JSON.parse(sessionStorage.getItem('psSel') || '[]').filter((id) => phones.some((p) => p.id === id)));
  if (!picked.size) picked = new Set(phones.map((p) => p.id));
  let several = picked.size > 1 && picked.size < phones.length;
  let dirty = () => false;
  const list = h('div', { class: 'ps-list', role: 'group', 'aria-label': 'Which phones' });
  const panel = h('div', { class: 'card ps-panel' });
  c.append(h('div', { class: 'ps' }, list, panel));
  const isAll = () => picked.size === phones.length;

  const choose = async (ids) => {
    if (dirty() && !await confirmBox('You have changes that aren’t saved.', 'Discard')) { drawList(); return; }
    picked = new Set(ids);
    sessionStorage.setItem('psSel', JSON.stringify(isAll() ? [] : ids));
    drawList(); drawPanel();
  };

  function drawList() {
    const row = (on, t, sub, fn) => h('button', { type: 'button', class: 'ps-item' + (on ? ' on' : ''), 'aria-pressed': on ? 'true' : 'false', onclick: fn },
      several ? h('span', { class: 'ps-tick' }, on ? icon('check') : null) : null, h('span', {}, h('b', {}, t), h('span', { class: 'sub' }, sub)));
    clear(list);
    if (phones.length > 1) list.append(row(isAll() && !several, 'All phones', `${phones.length} phones`, () => { several = false; choose(phones.map((p) => p.id)); }));
    for (const p of phones) {
      const on = picked.has(p.id) && (several || !isAll() || phones.length === 1);
      list.append(row(on, phoneName(p), p.extension_id ? ctx.extName(p.extension_id) : `${BRAND[p.vendor] || p.vendor} ${p.model || ''}`, () => {
        if (!several) return choose([p.id]);
        const next = new Set(picked);
        if (next.has(p.id)) next.delete(p.id); else next.add(p.id);
        return next.size ? choose([...next]) : undefined;
      }));
    }
    if (phones.length > 2) {
      list.append(h('button', { type: 'button', class: 'btn plain small', id: 'ps-several', onclick: () => {
        several = !several;
        if (several && !isAll()) drawList(); else choose(several ? [phones[0].id] : phones.map((p) => p.id));
      } }, several ? 'Done choosing' : 'Choose several'));
    }
  }

  function drawPanel() {
    dirty = settingsPanel(panel, phones.filter((p) => picked.has(p.id)), { defs, profiles, pics, ctx, all: isAll() });
  }

  drawList();
  drawPanel();
}

// settingsPanel draws the form for one or more phones and returns a function
// that says whether it has unsaved changes. Also used on a person's page.
export function settingsPanel(panel, sel, { defs, profiles, pics, ctx, all = false, head = true }) {
  let dirty = () => false;
  const one = sel.length === 1 ? sel[0] : null;
  const prof = (p) => profiles.find((x) => x.id === p.setting_profile_id);
  const inherited = (p, k) => prof(p)?.settings?.[k];
  const same = (vals) => vals.every((v) => v === vals[0]);
  const inputs = [];
  const pre = head ? 'ps-' : `ps-${sel[0].id}-`; // a person can have two phones on one page
  let unset = false;

  const setting = (d) => {
    const can = sel.filter((p) => d.vendors.includes(p.vendor));
    if (!can.length) return null;
    const from = can.map((p) => inherited(p, d.key) ?? '');
    // SipDeck always sends some settings, so their real value is known: show
    // it, and treat choosing it as "nothing special set".
    const known = d.default && !from.some(Boolean) ? d.default : '';
    const knownLabel = known && valueLabel(d, known);
    if (known) d = { ...d, options: d.options.filter((o) => o[0] !== known) };
    const own = can.map((p) => p.settings?.[d.key] ?? '').map((v) => (v === known ? '' : v));
    // What "not set here" means for these phones.
    const blank = same(from) && from[0] ? `${valueLabel(d, from[0])} (from a saved set)` : from.some(Boolean) ? 'From each phone’s saved set' : known ? knownLabel : UNSET;
    if (blank === UNSET && d.kind !== 'secret' && own.some((v) => !v)) unset = true;
    const mixed = !same(own);
    const start = d.kind === 'secret' ? '' : mixed ? (d.kind === 'select' ? MIXED : '') : own[0];
    const ctl = control(d, start === MIXED ? '' : start, { blank: d.kind === 'secret' ? (own.some(Boolean) ? 'Set. Type to change it' : 'Not set') : mixed && d.kind !== 'select' ? 'Different on each phone' : blank });
    if (start === MIXED) { ctl.el.prepend(h('option', { value: MIXED }, 'Different on each phone')); ctl.el.value = MIXED; }
    const field = ctl.input || ctl.el;
    field.id = pre + d.key;
    inputs.push({ d, get: ctl.get, start });
    const brands = can.length < sel.length ? `${[...new Set(can.map((p) => BRAND[p.vendor]))].join(' and ')} phones only.` : '';
    const hint = [d.kind === 'text' || d.kind === 'number' ? (d.hint && !/^e\.g\./.test(d.hint) ? d.hint + '.' : '') : d.hint, brands].filter(Boolean).join(' ');
    return h('div', { class: 'ps-row' }, h('div', { class: 'ps-text' }, h('label', { for: field.id }, d.label), hint ? h('div', { class: 'hint' }, hint) : null), ctl.el);
  };

  // Picture
  const wp = sel.map((p) => p.wallpaper || '');
  const wpStart = same(wp) ? wp[0] : MIXED;
  let wpNow = wpStart;
  const thumb = h('span', { class: 'ps-thumb' });
  const drawThumb = () => {
    const pic = pics.find((x) => x.id === wpNow);
    clear(thumb).append(pic ? h('img', { src: picURL(pic.id, 120, 68), alt: pic.name }) : h('span', { class: 'muted' }, wpNow === MIXED ? 'Different on each phone' : 'None'));
  };
  drawThumb();
  const screens = sel.some((p) => p.vendor !== 'generic');
  const picture = screens ? h('div', { class: 'ps-row' }, h('div', { class: 'ps-text' }, h('label', {}, 'Picture on the screen')),
    h('div', { class: 'row' }, thumb, h('button', { class: 'btn small', type: 'button', id: pre + 'picture', onclick: async () => { const v = await choosePicture(wpNow, pics); if (v !== null) { wpNow = v; drawThumb(); changed(); } } }, 'Choose'))) : null;

  // Saved set
  const sets = sel.map((p) => p.setting_profile_id || '');
  const setStart = same(sets) ? sets[0] : MIXED;
  const setSel = h('select', { id: pre + 'set' }, setStart === MIXED ? h('option', { value: MIXED }, 'Different on each phone') : null, h('option', { value: '' }, 'None'), profiles.map((p) => h('option', { value: p.id }, p.name)));
  setSel.value = setStart;

  const common = COMMON.map((k) => defs.find((d) => d.key === k)).filter(Boolean).map(friendly).map(setting).filter(Boolean);
  const rest = defs.filter((d) => !COMMON.includes(d.key)).map(setting).filter(Boolean);
  const diff = () => inputs.filter((i) => i.get() !== i.start);
  dirty = () => panel.isConnected && (diff().length > 0 || wpNow !== wpStart || setSel.value !== setStart);

  const save = h('button', { class: 'btn primary', type: 'submit', disabled: true }, one ? 'Save' : `Save to ${sel.length} phones`);
  const changed = () => { save.disabled = !dirty(); };
  const send = async (body) => {
    const r = await api('POST', '/phones/bulk', { ids: sel.map((p) => p.id), ...body, resync: true });
    const n = sel.length;
    // Without a reply a phone is off or not signed in; it reads its settings when it starts.
    toast(r.resynced ? `Saved. ${r.resynced === n ? (one ? 'The phone is' : `${n} phones are`) : `${r.resynced} of ${n} phones are`} updating now.` : `Saved. ${one ? 'The phone gets' : 'Phones get'} it at the next restart.`);
    dirty = () => false;
    ctx.route();
  };
  const custom = sel.flatMap((p) => Object.keys(p.settings || {}));
  clear(panel).append(h('form', { oninput: changed, onchange: changed, onsubmit: (e) => { e.preventDefault(); busy(save, async () => {
    const d = diff().filter((i) => i.get() !== MIXED);
    const body = { set_settings: Object.fromEntries(d.filter((i) => i.get()).map((i) => [i.d.key, i.get()])), clear_settings: d.filter((i) => !i.get()).map((i) => i.d.key) };
    if (wpNow !== wpStart) body.wallpaper = wpNow;
    if (setSel.value !== setStart) body.setting_profile_id = setSel.value;
    try { await send(body); } catch (ex) { toast(ex.message, true); }
  }); } },
  head ? h('h2', {}, one ? phoneName(one) : all ? 'All phones' : `${sel.length} phones`) : null,
  !head ? null : h('p', { class: 'muted small-text' }, one ? `${BRAND[one.vendor] || one.vendor} ${one.model || ''}` : all ? 'Only what you change here is sent. Everything else on each phone stays as it is.' : sel.map(phoneName).join(', ')),
  common.length || picture ? h('div', { class: 'ps-rows' }, common, picture, unset ? h('p', { class: 'hint ps-unset' }, `“${UNSET}” leaves that setting as it is on the phone.`) : null) : h('p', { class: 'muted' }, 'SipDeck can’t change settings on this kind of phone. Use the phone’s own menu.'),
  rest.length ? drawer('More settings', 'Intercom, call waiting, security', h('div', { class: 'ps-rows' }, rest,
    h('div', { class: 'ps-row' }, h('div', { class: 'ps-text' }, h('label', { for: pre + 'set' }, 'Saved set'), h('div', { class: 'hint' }, 'A named group of settings you can give to several phones. ',
      h('button', { class: 'linkbtn', type: 'button', onclick: () => { sessionStorage.setItem('psTab', 'profiles'); if (location.hash === '#/phonesettings') ctx.route(); else location.hash = '#/phonesettings'; } }, profiles.length ? 'Edit sets' : 'Make one'))), setSel))) : null,
  h('div', { class: 'ps-actions' }, custom.length ? h('button', { class: 'btn plain', type: 'button', id: pre + 'reset', onclick: async () => {
    if (!await confirmBox(`Clear what was set on ${one ? phoneName(one) : `these ${sel.length} phones`}? ${sel.some(prof) ? 'Saved sets and pictures stay.' : 'The picture stays.'}`, 'Start over')) return;
    try { await send({ clear_settings: [...new Set(custom)] }); } catch (ex) { toast(ex.message, true); }
  } }, 'Start over') : null, h('span', { class: 'spacer' }), save)));
  return () => dirty();
}

async function choosePicture(now, pics) {
  let choice = now;
  const grid = h('div', { class: 'picpick' });
  const tiles = [];
  const mark = () => tiles.forEach(([id, el]) => { el.classList.toggle('sel', id === choice); el.setAttribute('aria-pressed', id === choice ? 'true' : 'false'); });
  const add = (id, label, img) => {
    const el = h('button', { type: 'button', class: 'pictile', onclick: () => { choice = id; mark(); } }, img, h('span', { class: 'cap' }, label));
    tiles.push([id, el]); grid.append(el);
  };
  add('', 'None', h('span', { class: 'nopic' }, 'No picture'));
  const addPic = (p) => add(p.id, p.name, h('img', { src: picURL(p.id), alt: '' }));
  pics.forEach(addPic);
  mark();
  const up = h('input', { type: 'file', accept: 'image/*', hidden: true, onchange: async () => {
    if (!up.files[0]) return;
    const fd = new FormData(); fd.append('file', await prepare(up.files[0]));
    try { const p = await api('POST', '/pictures', fd); pics.push(p); addPic(p); choice = p.id; mark(); } catch (e) { toast(e.message, true); }
  } });
  const ok = await modal('Picture on the screen', h('div', { class: 'form' }, grid, up, h('div', {}, h('button', { class: 'btn small', type: 'button', onclick: () => up.click() }, icon('upload'), 'Add a photo'))),
    { saveLabel: 'Choose', wide: true, onSave: async () => ({ choice }) });
  return ok && ok.choice !== MIXED ? ok.choice : null;
}

// ---------------- pictures ----------------

// prepare scales a photo in the browser (which also applies the camera's
// rotation and converts iPhone HEIC photos) before uploading.
async function prepare(file) {
  try {
    const bmp = await createImageBitmap(file, { imageOrientation: 'from-image' });
    const max = 1600;
    const k = Math.min(1, max / Math.max(bmp.width, bmp.height));
    const cv = document.createElement('canvas');
    cv.width = Math.round(bmp.width * k); cv.height = Math.round(bmp.height * k);
    cv.getContext('2d').drawImage(bmp, 0, 0, cv.width, cv.height);
    const blob = await new Promise((res) => cv.toBlob(res, 'image/jpeg', 0.9));
    if (blob) return new File([blob], file.name.replace(/\.[a-z0-9]+$/i, '') + '.jpg', { type: 'image/jpeg' });
  } catch { /* fall back to the original file */ }
  return file;
}

function picturesTab(c, { phones, pics, ctx }) {
  const { route } = ctx;
  const input = h('input', { type: 'file', accept: 'image/*', multiple: true, hidden: true, onchange: async () => {
    const files = [...input.files];
    for (const f of files) {
      const fd = new FormData();
      fd.append('file', await prepare(f));
      try { await api('POST', '/pictures', fd); } catch (e) { toast(`${f.name}: ${e.message}`, true); }
    }
    if (files.length) { toast(`Added ${files.length} picture${files.length === 1 ? '' : 's'}`); route(); }
  } });
  c.append(h('div', { class: 'toolbar' }, h('p', { class: 'muted' }, 'They’re cropped to fit each phone.'),
    h('span', { class: 'spacer' }), input, h('button', { class: 'btn primary', onclick: () => input.click() }, icon('upload'), 'Add pictures')));
  if (!pics.length) {
    c.append(h('div', { class: 'card empty' }, 'No pictures yet. Add a family photo, your logo, or anything else.'));
    return;
  }
  const usedBy = (id) => phones.filter((p) => p.wallpaper === id);
  c.append(h('div', { class: 'picgrid' }, pics.map((pic) => h('div', { class: 'card piccard' },
    h('div', { class: 'screen' }, h('img', { src: picURL(pic.id, 480, 272), alt: pic.name })),
    h('div', { class: 'row' }, h('b', { class: 'grow' }, pic.name), pill(`${usedBy(pic.id).length} phone${usedBy(pic.id).length === 1 ? '' : 's'}`)),
    h('div', { class: 'row mt-xs' },
      h('button', { class: 'btn small primary', onclick: () => assign(pic) }, 'Use on phones…'),
      rowMenu(pic.name, [['Rename', () => rename(pic)], ['Delete', async () => {
        if (await confirmBox(`Delete “${pic.name}”? Phones showing it keep it until their next update.`)) { await attempt(() => api('DELETE', '/pictures/' + pic.id), 'Deleted'); route(); }
      }, true]]))))));

  async function rename(pic) {
    const i = h('input', { type: 'text', value: pic.name, maxlength: 60, 'aria-label': 'Name' });
    if (await modal('Rename picture', h('div', { class: 'field' }, h('label', {}, 'Name'), i), { onSave: () => api('PUT', '/pictures/' + pic.id, { name: i.value }) })) route();
  }

  async function assign(pic) {
    const color = phones.filter((p) => p.vendor !== 'generic');
    const rows = color.map((p) => {
      const cb = h('input', { type: 'checkbox', checked: p.wallpaper === pic.id });
      return [p, cb, h('label', { class: 'group-row' }, cb, h('div', { class: 'gt' }, h('div', { class: 't' }, phoneName(p)),
        h('div', { class: 'muted small-text' }, p.wallpaper && p.wallpaper !== pic.id ? `now: ${pics.find((x) => x.id === p.wallpaper)?.name || 'another picture'}` : `${BRAND[p.vendor]} ${p.model || ''}`)))];
    });
    const rs = h('input', { type: 'checkbox', checked: true });
    const ok = await modal(`Use “${pic.name}”`, h('div', { class: 'form' },
      rows.length ? h('div', { class: 'group pick-list' }, rows.map((r) => r[2])) : h('p', { class: 'muted' }, 'No phones with a screen yet.'),
      h('label', { class: 'check' }, rs, 'Send to the phones now')), { saveLabel: 'Apply', onSave: async () => {
      const on = rows.filter((r) => r[1].checked).map((r) => r[0].id);
      const off = rows.filter((r) => !r[1].checked && r[0].wallpaper === pic.id).map((r) => r[0].id);
      if (on.length) await api('POST', '/phones/bulk', { ids: on, wallpaper: pic.id, resync: rs.checked });
      if (off.length) await api('POST', '/phones/bulk', { ids: off, wallpaper: '', resync: rs.checked });
      return { on: on.length, off: off.length };
    } });
    if (ok) { toast(`Picture on ${ok.on} phone${ok.on === 1 ? '' : 's'}`); route(); }
  }
}

// ---------------- profiles ----------------

function profilesTab(c, { defs, phones, profiles, ctx }) {
  const { route } = ctx;
  const byKey = Object.fromEntries(defs.map((d) => [d.key, d]));
  const edit = async (p) => {
    const ed = settingsEditor(defs, p ? p.settings : { web_ui: '0', time_format: '12' });
    const name = h('input', { type: 'text', value: p?.name || '', maxlength: 40, placeholder: 'Family phones', 'aria-label': 'Name' });
    const ok = await modal(p ? 'Edit saved set' : 'New saved set', h('div', { class: 'form' }, h('div', { class: 'field' }, h('label', {}, 'Name'), name), ed.el), { wide: true,
      onSave: () => {
        const body = { name: name.value.trim(), settings: ed.get() };
        return p ? api('PUT', '/settingprofiles/' + p.id, body) : api('POST', '/settingprofiles', body);
      } });
    if (ok) { toast('Saved. Phones using it update at their next restart.'); route(); }
  };
  c.append(h('div', { class: 'toolbar' }, h('span', { class: 'spacer' }), h('button', { class: 'btn primary', onclick: () => edit(null) }, icon('plus'), 'New set')));
  c.append(table([
    { label: 'Name', get: (p) => h('b', {}, p.name) },
    { label: 'Settings', get: (p) => h('div', { class: 'chips' }, Object.entries(p.settings || {}).map(([k, v]) => pill(`${byKey[k]?.label || k}: ${byKey[k] ? valueLabel(byKey[k], v) : v}`))) },
    { label: 'Phones', get: (p) => String(phones.filter((x) => x.setting_profile_id === p.id).length) },
    { label: '', class: 'actions', get: (p) => [h('button', { class: 'btn small', onclick: () => edit(p) }, 'Edit'), rowMenu(p.name, [['Delete', async () => {
      if (await confirmBox(`Delete “${p.name}”? Its phones keep what was set on them directly.`)) { await attempt(() => api('DELETE', '/settingprofiles/' + p.id), 'Deleted'); route(); }
    }, true]])] },
  ], profiles, 'No saved sets yet. Make one, then choose it under More settings on a phone.'));
}

export { phoneName, fmtTime };
