// Phone settings: a spreadsheet-style editor for many phones at once,
// wallpaper pictures, and reusable settings profiles.
import { h, clear, api, toast, attempt, modal, confirmBox, pill, table, icon, busy, fmtTime } from './ui.js';

const BRAND = { yealink: 'Yealink', grandstream: 'Grandstream', poly: 'Poly', generic: 'Other' };
const DEFAULT_COLS = ['intercom_allow', 'ringtone', 'time_format', 'backlight_time', 'web_ui'];

let defsCache = null;
export async function settingDefs() {
  if (!defsCache) defsCache = await api('GET', '/phone-settings');
  return defsCache;
}

// valueLabel shows "1 minute" instead of "60".
export function valueLabel(def, v) {
  if (v === undefined || v === '') return '';
  if (def.kind === 'secret') return '••••••';
  const o = (def.options || []).find((x) => x[0] === v);
  return o ? o[1] : v;
}

// control renders the right input for a setting and returns {el, get}.
export function control(def, value, opts = {}) {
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

// settingsEditor: every setting, grouped, each blank = "phone default".
export function settingsEditor(defs, values) {
  values = values || {};
  const inputs = [];
  const groups = [...new Set(defs.map((d) => d.group))];
  const el = h('div', { class: 'form' }, groups.map((g) => [
    h('div', { class: 'group-label' }, g),
    h('div', { class: 'two' }, defs.filter((d) => d.group === g).map((d) => {
      const c = control(d, values[d.key], { blank: 'Phone default' });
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
  const tab = sessionStorage.getItem('psTab') || 'grid';
  header(c, 'Phone settings', 'Change settings on many phones at once, put pictures on their screens, and keep reusable profiles.');
  c.append(h('div', { class: 'tabs' }, [['grid', 'Phones'], ['pictures', 'Pictures'], ['profiles', 'Profiles']].map(([k, l]) =>
    h('button', { class: k === tab ? 'active' : '', onclick: () => { sessionStorage.setItem('psTab', k); route(); } }, l))));
  const inner = h('div');
  c.append(inner);
  const [defs, phones, profiles, pics] = await Promise.all([settingDefs(), api('GET', '/phones'), api('GET', '/settingprofiles'), api('GET', '/pictures')]);
  const data = { defs, phones: phones || [], profiles: profiles || [], pics: pics || [], ctx };
  if (tab === 'pictures') return picturesTab(inner, data);
  if (tab === 'profiles') return profilesTab(inner, data);
  return gridTab(inner, data);
}

// ---------------- the grid ----------------

function gridTab(c, { defs, phones, profiles, pics, ctx }) {
  const byKey = Object.fromEntries(defs.map((d) => [d.key, d]));
  let cols = JSON.parse(localStorage.getItem('psCols') || 'null') || DEFAULT_COLS;
  cols = cols.filter((k) => byKey[k]);
  const selected = new Set(JSON.parse(sessionStorage.getItem('psSel') || '[]').filter((id) => phones.some((p) => p.id === id)));
  const remember = () => sessionStorage.setItem('psSel', JSON.stringify([...selected]));
  const profileOf = (p) => profiles.find((x) => x.id === p.setting_profile_id);
  const effective = (p, k) => {
    if (p.settings && p.settings[k] !== undefined) return { v: p.settings[k], src: 'phone' };
    const pr = profileOf(p);
    if (pr && pr.settings[k] !== undefined) return { v: pr.settings[k], src: 'profile', name: pr.name };
    return { v: '', src: '' };
  };

  if (!phones.length) {
    c.append(h('div', { class: 'card empty' }, 'No phones yet. Adopt phones on the ', h('a', { href: '#/phones' }, 'Phones & discovery'), ' page first.'));
    return;
  }

  const q = h('input', { type: 'search', placeholder: 'Find a phone', value: sessionStorage.getItem('psQ') || '', 'aria-label': 'Find a phone' });
  const brand = h('select', { 'aria-label': 'Brand' }, h('option', { value: '' }, 'All brands'),
    [...new Set(phones.map((p) => p.vendor))].map((v) => h('option', { value: v }, BRAND[v] || v)));
  brand.value = sessionStorage.getItem('psBrand') || '';
  const visible = () => phones.filter((p) => (!brand.value || p.vendor === brand.value) &&
    (!q.value || `${phoneName(p)} ${p.model} ${p.mac} ${ctx.extName(p.extension_id)}`.toLowerCase().includes(q.value.toLowerCase())));

  const count = h('b');
  const bar = h('div', { class: 'selbar card' });
  const tableBox = h('div');

  const apply = async (body, msg) => {
    const r = await attempt(() => api('POST', '/phones/bulk', { ids: [...selected], ...body }));
    toast(msg(r) + (body.resync ? ` · re-sync sent to ${r.resynced}` + (r.resync_failed ? ` (${r.resync_failed} not reachable)` : '') : ''));
    route();
  };
  const { route } = ctx;

  const selPhones = () => phones.filter((p) => selected.has(p.id));
  bar.append(count,
    h('button', { class: 'btn primary', onclick: () => changeSetting() }, icon('sliders'), 'Change a setting'),
    h('button', { class: 'btn', onclick: () => choosePicture() }, 'Picture'),
    h('button', { class: 'btn', onclick: () => chooseProfile() }, 'Profile'),
    h('button', { class: 'btn', onclick: () => resetSettings() }, 'Reset'),
    h('button', { class: 'btn', onclick: (e) => busy(e.currentTarget, () => apply({ resync: true }, () => 'Done')) }, icon('refresh'), 'Re-sync'),
    h('button', { class: 'btn plain', onclick: () => { selected.clear(); remember(); draw(); } }, 'Clear'));

  const resyncBox = () => {
    const cb = h('input', { type: 'checkbox', class: 'switch', role: 'switch', checked: true, id: 'rs-' + Math.random().toString(36).slice(2) });
    return { el: h('div', { class: 'field' }, h('div', { class: 'switchrow' }, h('label', { for: cb.id }, h('div', { class: 'lbl' }, 'Send to the phones now'),
      h('div', { class: 'hint' }, 'Phones that are on and registered reload their settings in a few seconds.')), cb)), get: () => cb.checked };
  };

  async function changeSetting(presetKey, onlyIds) {
    if (onlyIds) { selected.clear(); onlyIds.forEach((id) => selected.add(id)); remember(); }
    const sel = selPhones();
    const pick = h('select', { 'aria-label': 'Setting' }, [...new Set(defs.map((d) => d.group))].map((g) =>
      h('optgroup', { label: g }, defs.filter((d) => d.group === g).map((d) => h('option', { value: d.key }, d.label)))));
    pick.value = presetKey || cols[0] || defs[0].key;
    const slot = h('div');
    const note = h('div', { class: 'hint' });
    let ctl = null;
    const drawCtl = () => {
      const d = byKey[pick.value];
      // Start from the value most of the selected phones have now.
      const vals = sel.map((p) => effective(p, d.key).v).filter(Boolean);
      const common = vals.length && vals.every((v) => v === vals[0]) ? vals[0] : undefined;
      ctl = control(d, d.kind === 'secret' ? '' : common);
      clear(slot).append(h('div', { class: 'field' }, h('label', {}, 'New value'), ctl.el, d.hint ? h('div', { class: 'hint' }, d.hint) : null));
      const unsupported = [...new Set(sel.filter((p) => !d.vendors.includes(p.vendor)).map((p) => BRAND[p.vendor] || p.vendor))];
      note.textContent = unsupported.length ? `${unsupported.join(', ')} phones ignore this setting.` : '';
    };
    pick.onchange = drawCtl;
    drawCtl();
    const rs = resyncBox();
    const body = h('div', { class: 'form' }, h('p', { class: 'muted' }, `${sel.length} phone${sel.length === 1 ? '' : 's'}: ${sel.slice(0, 6).map(phoneName).join(', ')}${sel.length > 6 ? '…' : ''}`),
      h('div', { class: 'field' }, h('label', {}, 'Setting'), pick), slot, note, rs.el);
    await modal('Change a setting', body, { saveLabel: 'Apply', onSave: async () => {
      const v = ctl.get();
      if (!v) throw new Error('Choose a value (or use Reset to go back to the profile).');
      const d = byKey[pick.value];
      if (!cols.includes(d.key)) { cols = [...cols, d.key]; localStorage.setItem('psCols', JSON.stringify(cols)); }
      await apply({ set_settings: { [d.key]: v }, resync: rs.get() }, (r) => `${d.label} set on ${r.updated} phone${r.updated === 1 ? '' : 's'}`);
      return true;
    } });
  }

  async function resetSettings() {
    const sel = selPhones();
    const keys = [...new Set(sel.flatMap((p) => Object.keys(p.settings || {})))];
    if (!keys.length) { toast('None of the selected phones have their own settings — they already follow their profile.'); return; }
    const boxes = keys.map((k) => { const cb = h('input', { type: 'checkbox', checked: true, value: k }); return [k, cb, h('label', { class: 'check' }, cb, byKey[k]?.label || k)]; });
    const rs = resyncBox();
    await modal('Reset to profile', h('div', { class: 'form' }, h('p', { class: 'muted' }, 'Remove these phone-specific settings, so the phones use their profile (or the phone’s own default) again.'),
      h('div', { class: 'checks' }, boxes.map((b) => b[2])), rs.el), { saveLabel: 'Reset', onSave: async () => {
      const clearKeys = boxes.filter((b) => b[1].checked).map((b) => b[0]);
      if (!clearKeys.length) throw new Error('Pick at least one setting.');
      await apply({ clear_settings: clearKeys, resync: rs.get() }, (r) => `Reset ${clearKeys.length} setting${clearKeys.length === 1 ? '' : 's'} on ${r.updated} phone${r.updated === 1 ? '' : 's'}`);
      return true;
    } });
  }

  async function chooseProfile() {
    const s = h('select', { 'aria-label': 'Profile' }, h('option', { value: '' }, '(no profile)'), profiles.map((p) => h('option', { value: p.id }, p.name)));
    const rs = resyncBox();
    await modal('Settings profile', h('div', { class: 'form' }, h('div', { class: 'field' }, h('label', {}, 'Profile'), s,
      h('div', { class: 'hint' }, 'Settings changed on a phone itself still win over the profile.')), rs.el), { saveLabel: 'Apply', onSave: async () => {
      await apply({ setting_profile_id: s.value, resync: rs.get() }, (r) => `Profile set on ${r.updated} phone${r.updated === 1 ? '' : 's'}`);
      return true;
    } });
  }

  async function choosePicture() {
    let choice = null;
    const tiles = [];
    const grid = h('div', { class: 'picpick' });
    const mark = () => tiles.forEach(([id, el]) => el.classList.toggle('sel', id === choice));
    const add = (id, label, img) => {
      const el = h('button', { type: 'button', class: 'pictile', onclick: () => { choice = id; mark(); } }, img || h('span', { class: 'nopic' }, 'No picture'), h('span', { class: 'cap' }, label));
      tiles.push([id, el]); grid.append(el);
    };
    add('', 'None');
    for (const p of pics) add(p.id, p.name, h('img', { src: picURL(p.id), alt: '' }));
    const rs = resyncBox();
    await modal('Picture on the screen', h('div', { class: 'form' },
      pics.length ? null : h('p', { class: 'muted' }, 'No pictures yet — add some on the Pictures tab.'), grid, rs.el), { saveLabel: 'Apply', wide: true, onSave: async () => {
      if (choice === null) throw new Error('Choose a picture.');
      await apply({ wallpaper: choice, resync: rs.get() }, (r) => `Picture ${choice ? 'set' : 'removed'} on ${r.updated} phone${r.updated === 1 ? '' : 's'}`);
      return true;
    } });
  }

  async function columns() {
    const boxes = defs.map((d) => { const cb = h('input', { type: 'checkbox', checked: cols.includes(d.key) }); return [d.key, cb, h('label', { class: 'check' }, cb, d.label)]; });
    if (await modal('Columns', h('div', { class: 'checks' }, boxes.map((b) => b[2])), { saveLabel: 'Show' })) {
      cols = boxes.filter((b) => b[1].checked).map((b) => b[0]);
      localStorage.setItem('psCols', JSON.stringify(cols));
      draw();
    }
  }

  function draw() {
    const list = visible();
    count.textContent = `${selected.size} selected`;
    bar.hidden = selected.size === 0;
    const all = h('input', { type: 'checkbox', 'aria-label': 'Select all', checked: list.length > 0 && list.every((p) => selected.has(p.id)), onchange: (e) => {
      list.forEach((p) => (e.target.checked ? selected.add(p.id) : selected.delete(p.id))); remember(); draw();
    } });
    const cell = (p, k) => {
      const d = byKey[k];
      const e = effective(p, k);
      const btn = h('button', { type: 'button', class: 'cellbtn' + (e.src === 'phone' ? ' own' : e.src ? ' inh' : ' none'),
        title: e.src === 'phone' ? 'Set on this phone' : e.src ? `From profile “${e.name}”` : 'Phone default',
        onclick: () => changeSetting(k, [p.id]) }, e.v ? valueLabel(d, e.v) : 'default');
      if (!d.vendors.includes(p.vendor)) { btn.disabled = true; btn.textContent = 'n/a'; btn.title = `${BRAND[p.vendor] || p.vendor} phones don’t support this`; }
      return btn;
    };
    clear(tableBox).append(table([
      { label: all, get: (p) => h('input', { type: 'checkbox', 'aria-label': 'Select ' + phoneName(p), checked: selected.has(p.id), onchange: (e) => {
        e.target.checked ? selected.add(p.id) : selected.delete(p.id); remember(); draw();
      } }) },
      { label: 'Phone', get: (p) => [h('b', {}, phoneName(p)), h('div', { class: 'muted small-text' }, `${BRAND[p.vendor] || p.vendor} ${p.model || ''} · ${ctx.extName(p.extension_id)}`)] },
      { label: 'Picture', get: (p) => {
        const pic = pics.find((x) => x.id === p.wallpaper);
        return h('button', { type: 'button', class: 'cellbtn pic', title: pic ? pic.name : 'No picture', onclick: () => { selected.clear(); selected.add(p.id); remember(); choosePicture(); } },
          pic ? h('img', { src: picURL(pic.id, 120, 68), alt: pic.name }) : 'none');
      } },
      { label: 'Profile', get: (p) => profileOf(p)?.name || h('span', { class: 'muted' }, '—') },
      ...cols.map((k) => ({ label: byKey[k].label, get: (p) => cell(p, k) })),
    ], list, 'No phones match.'));
  }

  q.oninput = () => { sessionStorage.setItem('psQ', q.value); draw(); };
  brand.onchange = () => { sessionStorage.setItem('psBrand', brand.value); draw(); };
  c.append(h('div', { class: 'toolbar' }, q, brand, h('span', { class: 'spacer' }),
    h('button', { class: 'btn', onclick: columns }, 'Columns…')),
  h('p', { class: 'muted small-text legend' }, h('span', { class: 'cellbtn own' }, 'bold'), ' set on that phone  ', h('span', { class: 'cellbtn inh' }, 'grey'), ' from its profile  ',
    h('span', { class: 'cellbtn none' }, 'default'), ' phone’s own default. Tap a value to change it, or tick phones and use the bar.'),
  bar, tableBox);
  draw();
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
  c.append(h('div', { class: 'toolbar' }, h('p', { class: 'muted' }, 'Pictures show as the wallpaper on phones with a colour screen. They’re cropped to fit each phone.'),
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
      h('button', { class: 'btn small', onclick: () => rename(pic) }, 'Rename'),
      h('button', { class: 'btn small danger', onclick: async () => {
        if (await confirmBox(`Delete “${pic.name}”? Phones using it keep it until they’re re-synced.`)) { await attempt(() => api('DELETE', '/pictures/' + pic.id), 'Deleted'); route(); }
      } }, 'Delete'))))));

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
    const ok = await modal(p ? 'Edit profile' : 'New profile', h('div', { class: 'form' }, h('div', { class: 'field' }, h('label', {}, 'Name'), name), ed.el), { wide: true,
      onSave: () => {
        const body = { name: name.value.trim(), settings: ed.get() };
        return p ? api('PUT', '/settingprofiles/' + p.id, body) : api('POST', '/settingprofiles', body);
      } });
    if (ok) { toast('Saved — re-sync phones to send it'); route(); }
  };
  c.append(h('div', { class: 'toolbar' }, h('p', { class: 'muted' }, 'A profile is a set of settings shared by many phones. Settings changed on one phone override its profile.'),
    h('span', { class: 'spacer' }), h('button', { class: 'btn primary', onclick: () => edit(null) }, icon('plus'), 'New profile')));
  c.append(table([
    { label: 'Name', get: (p) => h('b', {}, p.name) },
    { label: 'Settings', get: (p) => h('div', { class: 'chips' }, Object.entries(p.settings || {}).map(([k, v]) => pill(`${byKey[k]?.label || k}: ${byKey[k] ? valueLabel(byKey[k], v) : v}`))) },
    { label: 'Phones', get: (p) => String(phones.filter((x) => x.setting_profile_id === p.id).length) },
    { label: '', class: 'actions', get: (p) => [h('button', { class: 'btn small', onclick: () => edit(p) }, 'Edit'), ' ',
      h('button', { class: 'btn small danger', onclick: async () => {
        if (await confirmBox(`Delete “${p.name}”? Its phones keep their own settings.`)) { await attempt(() => api('DELETE', '/settingprofiles/' + p.id), 'Deleted'); route(); }
      } }, 'Delete')] },
  ], profiles, 'No profiles yet.'));
}

export { phoneName, fmtTime };
