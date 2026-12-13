// A drawing of a desk phone that shows where each button in a layout lands,
// so "button 3" means something. Positions follow each maker's own order.
import { h } from './ui.js';

// sides: how many buttons sit in each column on one page (left, right).
// pageKey: from the second page on, the last spot on each page turns the page.
export const PHONE_MODELS = {
  t46u: { name: 'Yealink T46U / T46S', brand: 'yealink', left: 5, right: 5, pages: 3, max: 27, pageKey: true,
    note: 'Buttons 1–5 run down the left of the screen and 6–10 down the right. With more than 10, the bottom-right button turns the page, so each page holds 9.' },
  t48s: { name: 'Yealink T48S / T48U', brand: 'yealink', left: 10, right: 0, pages: 3, max: 29, pageKey: true,
    note: 'Buttons are on the touch screen, down its left side. With more than fit on one page, the last spot turns the page.' },
  gxp2170: { name: 'Grandstream GXP2170', brand: 'grandstream', left: 6, right: 6, pages: 1, max: 12, written: 7,
    note: 'SipDeck sets up the first 7 buttons on Grandstream phones for now; any after that are shown greyed out.' },
  other: { name: 'Another phone', brand: '', left: 10, right: 0, pages: 4, max: 40,
    note: 'Buttons are listed in the order the phone numbers them.' },
};

export function modelKey(model, vendor) {
  const m = String(model || '').toLowerCase();
  if (/t4[56]/.test(m)) return 't46u';
  if (/t48|t5[34]/.test(m)) return 't48s';
  if (/gxp2/.test(m)) return 'gxp2170';
  if (!m && vendor === 'grandstream') return 'gxp2170';
  if (!m && vendor === 'yealink') return 't46u';
  return m ? 'other' : 't46u';
}

// Which page and spot a button lands on.
function place(spec, count) {
  const per = spec.left + spec.right;
  const paged = spec.pageKey && count > per;
  const perPage = paged ? per - 1 : per;
  return (i) => {
    const page = Math.floor(i / perPage);
    const spot = i % perPage;
    return { page, side: spot < spec.left ? 'left' : 'right', row: spot < spec.left ? spot : spot - spec.left };
  };
}

// keyMap(getRows, keyText, model) → { el, update() }
export function keyMap(getRows, keyText, model) {
  let key = model in PHONE_MODELS ? model : 'other';
  let page = 0;
  const el = h('div', { class: 'keymap' });
  const update = () => {
    const spec = PHONE_MODELS[key];
    const rows = getRows();
    const where = place(spec, rows.length);
    const pages = Math.max(1, Math.min(spec.pages, rows.length ? where(rows.length - 1).page + 1 : 1));
    if (page >= pages) page = pages - 1;
    const per = spec.left + spec.right;
    const paged = spec.pageKey && rows.length > per;
    const slot = (side, r) => {
      const i = rows.findIndex((_, n) => { const w = where(n); return w.page === page && w.side === side && w.row === r; });
      const isPageKey = paged && side === (spec.right ? 'right' : 'left') && r === (spec.right ? spec.right : spec.left) - 1;
      if (isPageKey) return h('div', { class: 'km-key page' }, h('span', { class: 'km-n' }, '⇄'), h('span', { class: 'km-l' }, 'Next page'));
      if (i < 0) return h('div', { class: 'km-key empty' }, h('span', { class: 'km-n' }, ''), h('span', { class: 'km-l' }, ''));
      const off = i >= spec.max || (spec.written && i >= spec.written);
      return h('div', { class: 'km-key' + (off ? ' off' : ''), title: off ? 'This phone won’t show this button' : '' },
        h('span', { class: 'km-n' }, String(i + 1)), h('span', { class: 'km-l' }, keyText(rows[i]) || '—'));
    };
    const col = (side, n) => n ? h('div', { class: 'km-col ' + side }, Array.from({ length: n }, (_, r) => slot(side, r))) : null;
    const picker = h('select', { 'aria-label': 'Phone model', onchange: () => { key = picker.value; page = 0; update(); } },
      Object.entries(PHONE_MODELS).map(([k, m]) => h('option', { value: k }, m.name)));
    picker.value = key;
    el.replaceChildren(...[
      h('div', { class: 'km-head' }, h('span', { class: 'muted small-text' }, 'Where the buttons are on'), picker),
      h('div', { class: 'km-phone ' + (spec.right ? 'two' : 'one') }, col('left', spec.left),
        h('div', { class: 'km-screen' }, h('span', {}, spec.name), pages > 1 ? h('span', { class: 'muted small-text' }, `Page ${page + 1} of ${pages}`) : null),
        col('right', spec.right)),
      pages > 1 ? h('div', { class: 'seg km-pages' }, Array.from({ length: pages }, (_, p) =>
        h('button', { type: 'button', class: p === page ? 'active' : '', onclick: () => { page = p; update(); } }, `Page ${p + 1}`))) : null,
      rows.length > spec.max ? h('p', { class: 'hint' }, `This phone has room for ${spec.max} buttons; the last ${rows.length - spec.max} won’t show.`) : null,
      h('p', { class: 'hint' }, spec.note)].filter(Boolean));
  };
  update();
  return { el, update };
}
