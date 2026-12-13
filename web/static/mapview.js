// The map drawing shared by Call flow and the wake-up call menus: a tree of
// nodes laid out top-down, with wires, branch folding, pan/zoom, a search
// sheet and an optional lit path. Each page builds the nodes; this draws them.
//
// A node: { uid, title, sub, ic, kids: [], edge, digit, root, ref, loose,
// missing, status, live, key, join }. Pages keep their own meaning on top.
// join is a node drawn one level below all the kids, with each kid's line
// meeting in it: "choose one of these, then go on to this".
import { h, clear, modal, icon } from './ui.js';

// opts: roots, key (storage prefix), lit (Map uid -> step numbers),
// forceOpen (show every branch, don't save folding), onOpen(node),
// onList (adds "Show as a list"), afterDraw(), findLabel, findPlaceholder.
export function createMap(opts) {
  const K = opts.key || 'map';
  const roots = opts.roots;
  const lit = opts.lit || new Map();
  const NW = 128, NH = 82, GX = 14, LV = 140, ROOTGAP = 56;
  // While showing a call's path every branch is open, so no step is hidden.
  const collapsed = opts.forceOpen ? new Set() : new Set(JSON.parse(localStorage.getItem(K + 'Collapsed') || '[]'));
  const saveCollapsed = () => { if (!opts.forceOpen) localStorage.setItem(K + 'Collapsed', JSON.stringify([...collapsed])); };
  const isShut = (n) => n.kids.length && collapsed.has(n.key || n.uid);
  const visKids = (n) => (isShut(n) ? [] : n.kids);
  const visJoin = (n) => (isShut(n) || !n.kids.length ? null : n.join || null);
  function measure(n) {
    const k = visKids(n);
    k.forEach(measure);
    n.w = k.length ? Math.max(NW, k.reduce((s, x) => s + x.w, 0) + GX * (k.length - 1)) : NW;
    const j = visJoin(n);
    if (j) { measure(j); n.w = Math.max(n.w, j.w); }
  }
  // How far below its own row a node's subtree reaches, in levels.
  const depth = (n) => Math.max(0, ...visKids(n).map((c2) => 1 + depth(c2)), visJoin(n) ? 1 + kidsDepth(n) + depth(visJoin(n)) : 0);
  const kidsDepth = (n) => Math.max(1, ...visKids(n).map((c2) => 1 + depth(c2)));
  function place(n, x, y) {
    n.y = y; n.left = x;
    const k = visKids(n);
    if (!k.length) { n.x = x + n.w / 2; return; }
    const kw = k.reduce((s, c2) => s + c2.w, 0) + GX * (k.length - 1);
    let cx = x + (n.w - kw) / 2;
    for (const c2 of k) { place(c2, cx, y + LV); cx += c2.w + GX; }
    n.x = (k[0].x + k[k.length - 1].x) / 2;
    const j = visJoin(n);
    if (j) place(j, x + (n.w - j.w) / 2, y + LV * (1 + kidsDepth(n)));
  }

  const SVGNS = 'http://www.w3.org/2000/svg';
  const svgEl = (tag, attrs) => { const e = document.createElementNS(SVGNS, tag); for (const [k, v] of Object.entries(attrs)) e.setAttribute(k, String(v)); return e; };
  const byUid = new Map();
  let cam = JSON.parse(sessionStorage.getItem(K + 'Cam') || 'null');
  let stage, svg, viewport, fitNow;

  function drawMap(host) {
    viewport = h('div', { class: 'flowmap', tabindex: '0', 'aria-label': 'Call flow map. Drag to move, pinch or Ctrl+scroll to zoom.' });
    stage = h('div', { class: 'stage' });
    svg = svgEl('svg', { class: 'wires', 'aria-hidden': 'true' });
    stage.append(svg);
    viewport.append(stage);
    host.append(viewport);
    layout();
    controls();
    sizeViewport();
    if (cam) apply(); else fit();
    opts.afterDraw?.();
  }

  function layout() {
    clear(stage); stage.append(svg); while (svg.firstChild) svg.firstChild.remove();
    byUid.clear();
    let x = 0;
    for (const r of roots) { measure(r); place(r, x, 0); x += r.w + ROOTGAP; }
    const all = [];
    const walk = (n) => { all.push(n); byUid.set(n.uid, n); visKids(n).forEach(walk); if (visJoin(n)) walk(visJoin(n)); };
    roots.forEach(walk);
    const maxX = Math.max(...all.map((n) => n.x), 0) + NW, maxY = Math.max(...all.map((n) => n.y), 0) + NH + 40;
    svg.setAttribute('width', maxX + 40); svg.setAttribute('height', maxY);
    stage.dataset.w = maxX; stage.dataset.h = maxY;
    for (const n of all) {
      stage.append(nodeEl(n));
      const k = visKids(n);
      if (n.kids.length) wires(n, k);
      if (visJoin(n)) joinWires(n, k, visJoin(n));
    }
  }

  // Each choice's line drops to a shared rail, and one line goes on down
  // to the step after them.
  function joinWires(n, k, j) {
    const ry = j.y - 34;
    const g = svgEl('g', {});
    const xs = [...k.map((c2) => c2.x), j.x];
    for (const c2 of k) g.append(svgEl('path', { d: `M${c2.x},${c2.y + NH - 2} V${ry}`, class: 'wire' + (c2.ref ? ' ref' : '') }));
    g.append(svgEl('path', { d: `M${Math.min(...xs)},${ry} H${Math.max(...xs)}`, class: 'wire' }));
    g.append(svgEl('path', { d: `M${j.x},${ry} V${j.y}`, class: 'wire' + (j.missing ? ' bad' : '') + (j.ref ? ' ref' : '') }));
    svg.append(g);
    if (j.edge) {
      const lab = h('div', { class: 'wire-label' }, h('span', {}, j.edge));
      lab.style.left = (j.x + 6) + 'px'; lab.style.top = (ry + 6) + 'px';
      stage.append(lab);
    }
  }

  function wires(n, k) {
    const sy = n.y + NH - 2, jy = n.y + NH + 16;
    const g = svgEl('g', {});
    if (k.length) {
      g.append(svgEl('path', { d: `M${n.x},${sy} V${jy}`, class: 'wire' }));
      for (const c2 of k) {
        const r = Math.min(10, Math.abs(c2.x - n.x) / 2);
        const dir = c2.x > n.x ? 1 : -1;
        const d = Math.abs(c2.x - n.x) < 1 ? `M${n.x},${jy} V${c2.y}` : `M${n.x},${jy} H${c2.x - dir * r} Q${c2.x},${jy} ${c2.x},${jy + r} V${c2.y}`;
        const cls = 'wire' + (c2.live === false ? ' idle' : c2.live ? ' live' : '') + (c2.missing ? ' bad' : '') + (c2.ref ? ' ref' : '') + (lit.has(n.uid) && lit.has(c2.uid) ? ' onpath' : '');
        g.append(svgEl('path', { d, class: cls }));
        if (c2.edge) {
          const lab = h('div', { class: 'wire-label' + (c2.live ? ' live' : c2.live === false ? ' idle' : '') + (lit.has(n.uid) && lit.has(c2.uid) ? ' onpath' : '') }, c2.digit ? h('kbd', { class: 'key' }, c2.digit) : null, h('span', {}, c2.edge));
          lab.style.left = (c2.x + 6) + 'px'; lab.style.top = (jy + 6) + 'px';
          stage.append(lab);
        }
      }
    }
    svg.append(g);
    // Junction dot: collapse / expand this branch.
    const shut = isShut(n);
    const dot = h('button', { class: 'junction' + (shut ? ' shut' : ''), type: 'button', 'aria-label': shut ? `Show ${n.kids.length} branches under ${n.title}` : `Hide branches under ${n.title}`,
      onclick: (e) => { e.stopPropagation(); const id = n.key || n.uid; if (collapsed.has(id)) collapsed.delete(id); else collapsed.add(id); saveCollapsed(); layout(); } },
      shut ? String(n.kids.length) : '–');
    dot.style.left = n.x + 'px'; dot.style.top = (shut ? sy + 10 : jy) + 'px';
    stage.append(dot);
  }

  function nodeEl(n) {
    const el = h('button', { class: 'fnode' + (n.root ? ' root' : '') + (n.ref ? ' ref' : '') + (n.loose ? ' loose' : '') + (lit.has(n.uid) ? ' onpath' : ''), type: 'button', id: n.uid,
      'aria-label': `${n.title}${n.sub ? ', ' + n.sub : ''}`, onclick: () => { if (!moved) opts.onOpen?.(n); } },
    h('span', { class: 'disc' + (n.missing ? ' is-bad' : '') }, icon(n.missing ? 'hangup' : n.ic), n.status ? h('span', { class: 'status s-' + n.status }) : null),
    h('span', { class: 'fn-title' + (n.root && /^[+\d]|^Dial /.test(n.title) ? ' mono' : '') }, n.title),
    n.sub ? h('span', { class: 'fn-sub' }, n.sub) : null,
    lit.has(n.uid) ? h('span', { class: 'fn-step', 'aria-label': 'Step ' + lit.get(n.uid).join(', ') }, lit.get(n.uid).join(', ')) : null);
    el.style.left = (n.x - NW / 2) + 'px'; el.style.top = n.y + 'px';
    return el;
  }

  // ---------- camera: drag to pan, pinch / ctrl-wheel to zoom ----------
  let moved = false;
  const clamp = (v, a, b) => Math.max(a, Math.min(b, v));
  function apply() {
    stage.style.transform = `translate(${cam.x}px, ${cam.y}px) scale(${cam.s})`;
    sessionStorage.setItem(K + 'Cam', JSON.stringify(cam));
  }
  function zoomAt(f, px, py) {
    const s = clamp(cam.s * f, 0.25, 2.5);
    cam.x = px - (px - cam.x) * (s / cam.s); cam.y = py - (py - cam.y) * (s / cam.s); cam.s = s; apply();
  }
  // Show everything if it fits at a readable size; otherwise start at the
  // first number's tree, readable, and let people pan to the rest.
  function fit() {
    const W = viewport.clientWidth, H = viewport.clientHeight;
    const w = Number(stage.dataset.w) + 40, hh = Number(stage.dataset.h);
    const all = Math.min(W / w, H / hh, 1.1);
    if (all >= 0.7) { cam = { s: all, x: (W - w * all) / 2, y: 24 }; apply(); return; }
    const r = roots[0];
    const s = clamp(Math.min((W - 24) / (r.w + 20), 1), 0.6, 1);
    cam = { s, x: r.w * s < W ? (W - r.w * s) / 2 - r.left * s : W / 2 - r.x * s, y: 24 };
    apply();
  }
  fitNow = () => { stage.classList.add('glide'); fit(); setTimeout(() => stage.classList.remove('glide'), 300); };
  function focusNode(id) {
    const n = byUid.get(id) || [...byUid.values()].find((x) => x.uid === id);
    if (!n) return;
    stage.classList.add('glide');
    cam.s = Math.max(cam.s, 0.9);
    cam.x = viewport.clientWidth / 2 - n.x * cam.s; cam.y = viewport.clientHeight / 3 - n.y * cam.s; apply();
    setTimeout(() => stage.classList.remove('glide'), 300);
    const el = document.getElementById(id);
    if (el) { el.classList.remove('flash'); void el.offsetWidth; el.classList.add('flash'); }
  }
  function sizeViewport() {
    const top = viewport.getBoundingClientRect().top + window.scrollY;
    const tab = document.querySelector('.tabbar');
    const bottom = tab && getComputedStyle(tab).display !== 'none' ? tab.getBoundingClientRect().height : 0;
    const pad = bottom ? 12 : parseFloat(getComputedStyle(document.getElementById('content')).paddingBottom) || 12;
    viewport.style.height = Math.max(320, window.innerHeight - top - bottom - pad) + 'px';
  }
  const onResize = () => { if (viewport?.isConnected) sizeViewport(); else window.removeEventListener('resize', onResize); };
  window.addEventListener('resize', onResize);

  function controls() {
    const pts = new Map(); let start = null;
    viewport.addEventListener('pointerdown', (e) => {
      if (e.target.closest('.junction')) return;
      pts.set(e.pointerId, { x: e.clientX, y: e.clientY });
      moved = false;
      start = { cam: { ...cam }, pts: new Map([...pts].map(([k, v]) => [k, { ...v }])) };
    });
    viewport.addEventListener('pointermove', (e) => {
      if (!pts.has(e.pointerId) || !start) return;
      pts.set(e.pointerId, { x: e.clientX, y: e.clientY });
      const r = viewport.getBoundingClientRect();
      if (pts.size === 1 && start.pts.size === 1) {
        const p0 = [...start.pts.values()][0], p1 = [...pts.values()][0];
        const dx = p1.x - p0.x, dy = p1.y - p0.y;
        if (!moved && Math.hypot(dx, dy) < 6) return;
        if (!moved) { moved = true; viewport.setPointerCapture(e.pointerId); viewport.classList.add('panning'); }
        cam.x = start.cam.x + dx; cam.y = start.cam.y + dy; apply();
      } else if (pts.size === 2 && start.pts.size === 2) {
        moved = true;
        const [a0, b0] = [...start.pts.values()], [a1, b1] = [...pts.values()];
        const d0 = Math.hypot(a0.x - b0.x, a0.y - b0.y), d1 = Math.hypot(a1.x - b1.x, a1.y - b1.y);
        const m0 = { x: (a0.x + b0.x) / 2 - r.left, y: (a0.y + b0.y) / 2 - r.top }, m1 = { x: (a1.x + b1.x) / 2 - r.left, y: (a1.y + b1.y) / 2 - r.top };
        const s = clamp(start.cam.s * (d1 / d0), 0.25, 2.5);
        cam.s = s;
        cam.x = m1.x - (m0.x - start.cam.x) * (s / start.cam.s);
        cam.y = m1.y - (m0.y - start.cam.y) * (s / start.cam.s);
        apply();
      }
    });
    const end = (e) => {
      pts.delete(e.pointerId);
      start = pts.size ? { cam: { ...cam }, pts: new Map([...pts].map(([k, v]) => [k, { ...v }])) } : null;
      viewport.classList.remove('panning');
      setTimeout(() => { if (!pts.size) moved = false; }, 0);
    };
    viewport.addEventListener('pointerup', end);
    viewport.addEventListener('pointercancel', end);
    // Focusing something off screen makes the browser scroll this box, which
    // would leave the map (and its buttons) out of view. Pan there instead.
    viewport.addEventListener('scroll', () => {
      const { scrollLeft: x, scrollTop: y } = viewport;
      if (!x && !y) return;
      viewport.scrollTo(0, 0); cam.x -= x; cam.y -= y; apply();
    });
    // Browsers can't scroll left or up past the start, so bring a focused item in ourselves.
    stage.addEventListener('focusin', (e) => {
      if (!e.target.matches(':focus-visible')) return;
      const v = viewport.getBoundingClientRect(), r = e.target.getBoundingClientRect();
      const dx = r.left < v.left ? v.left - r.left + 70 : r.right > v.right ? v.right - r.right - 20 : 0;
      const dy = r.top < v.top ? v.top - r.top + 20 : r.bottom > v.bottom ? v.bottom - r.bottom - 20 : 0;
      if (dx || dy) { cam.x += dx; cam.y += dy; apply(); }
    });
    viewport.addEventListener('wheel', (e) => {
      e.preventDefault();
      const r = viewport.getBoundingClientRect();
      if (e.ctrlKey || e.metaKey) zoomAt(Math.exp(-e.deltaY * 0.01), e.clientX - r.left, e.clientY - r.top);
      else { cam.x -= e.deltaX; cam.y -= e.deltaY; apply(); }
    }, { passive: false });
    viewport.addEventListener('keydown', (e) => {
      const step = 60;
      if (e.key === '+' || e.key === '=') zoomAt(1.2, viewport.clientWidth / 2, viewport.clientHeight / 2);
      else if (e.key === '-') zoomAt(1 / 1.2, viewport.clientWidth / 2, viewport.clientHeight / 2);
      else if (e.key === 'ArrowLeft') { cam.x += step; apply(); } else if (e.key === 'ArrowRight') { cam.x -= step; apply(); }
      else if (e.key === 'ArrowUp') { cam.y += step; apply(); } else if (e.key === 'ArrowDown') { cam.y -= step; apply(); }
      else if (e.key === '0') fitNow();
      else return;
      e.preventDefault();
    });

    controlsBar();
  }
  function controlsBar() {
    const tool = (ic, label, fn) => h('button', { class: 'tool', type: 'button', title: label, 'aria-label': label, onclick: fn }, icon(ic));
    const allShut = () => roots.every((r) => r.kids.every((k) => !k.kids.length || isShut(k)));
    const small = byUid.size < 8 && !collapsed.size; // nothing to hunt for yet
    const bar = h('div', { class: 'maptools', role: 'toolbar', 'aria-label': 'Map controls' },
      h('div', { class: 'toolgroup' },
        opts.onList ? tool('list', 'Show as a list', opts.onList) : null,
        tool('target', 'Fit everything on screen', fitNow),
        small ? null : tool('search', opts.findLabel || 'Find on the map', findSheet)),
      small ? null : h('div', { class: 'toolgroup zoom' },
        tool('plus', 'Zoom in', () => zoomAt(1.25, viewport.clientWidth / 2, viewport.clientHeight / 2)),
        tool('minus', 'Zoom out', () => zoomAt(0.8, viewport.clientWidth / 2, viewport.clientHeight / 2))),
      small ? null : h('div', { class: 'toolgroup' }, tool(allShut() ? 'chevron-down' : 'chevron-up', allShut() ? 'Expand everything' : 'Collapse to the first level', () => {
        const shut = !allShut();
        collapsed.clear();
        if (shut) for (const r of roots) for (const k of r.kids) if (k.kids.length) collapsed.add(k.key || k.uid);
        saveCollapsed();
        layout();
        bar.remove();
        controlsBar();
      })));
    viewport.append(bar);
  }

  async function findSheet() {
    const all = [...byUid.values()].filter((n) => !n.ref);
    const q = h('input', { type: 'search', placeholder: opts.findPlaceholder || 'Search', 'aria-label': 'Search the map' });
    const list = h('div', { class: 'group mt' });
    let ctrl;
    const draw = () => {
      const t = q.value.trim().toLowerCase();
      clear(list);
      const hits = all.filter((n) => !t || `${n.title} ${n.sub || ''} ${n.edge || ''}`.toLowerCase().includes(t)).slice(0, 30);
      for (const n of hits) list.append(h('button', { class: 'group-row link', type: 'button', onclick: () => { ctrl.close(null); focusNode(n.uid); } },
        h('span', { class: 'disc sm' + (n.missing ? ' is-bad' : '') }, icon(n.ic)), h('div', { class: 'gt' }, h('div', { class: 't' }, n.title), h('div', { class: 'muted small-text' }, [n.edge, n.sub].filter(Boolean).join(' · ')))));
      if (!hits.length) list.append(h('div', { class: 'empty' }, 'Nothing matches'));
    };
    q.oninput = draw; draw();
    await modal('Find', h('div', {}, q, list), { init: (c2) => { ctrl = c2; } });
  }


  return { draw: drawMap, focusNode, byUid, get stage() { return stage; }, fitNow: () => fitNow() };
}
