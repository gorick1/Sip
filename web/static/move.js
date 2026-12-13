// Moving from FreePBX: upload the backup, check what comes over, then a
// six-step guide for the line, the phones and the number. The backup is held
// by the server in memory only; nothing here keeps it.
import { h, clear, api, toast, busy, icon, confirmBox, drawer } from './ui.js';
import { telnyxFlow, takeSignInResult, runMove } from './telnyxline.js';

const STEPS = ['backup', 'check', 'line', 'phones', 'number', 'finished'];
const LABELS = { backup: 'Get your backup', check: 'Check what comes over', line: 'Connect your phone line', phones: 'Move your phones', number: 'Move your number', finished: 'Finished' };
const SHORT = { backup: 'Backup', check: 'Check', line: 'Phone line', phones: 'Phones', number: 'Number', finished: 'Finished' };

// The Overview card: shown while moving, until the person stops or finishes.
export async function moveCard(c) {
  let m;
  try { m = await api('GET', '/move'); } catch { return; }
  if (!m.card) return;
  c.append(h('div', { class: 'card move-card', id: 'move-card' }, h('div', { class: 'row' },
    h('div', { class: 'grow' }, h('h2', {}, 'Moving from FreePBX'), h('p', { class: 'muted' }, 'next: ' + (LABELS[m.next] || 'Finished'))),
    h('a', { class: 'btn primary', href: '#/move', id: 'move-continue' }, 'Continue'))));
}

export async function movePage(c, { header, route, refreshStatus }) {
  header(c, 'Move from FreePBX', 'Bring your people, groups, phone lines and rules over, then move your phones and number when you’re ready.');
  let m = await api('GET', '/move');
  if (!m.moving || m.hidden) { await api('POST', '/move', { action: 'start' }); m = await api('GET', '/move'); }
  const txBack = takeSignInResult('#/move');
  let step = txBack ? 2 : Math.max(0, STEPS.indexOf(m.next || 'finished'));
  let plan = null;
  const choices = { untick: new Set(), renumber: {}, skip: new Set(), trunk_secrets: {} };
  const root = h('div', { class: 'wizard move' });
  c.append(root);

  const reload = async () => { m = await api('GET', '/move'); if (refreshStatus) refreshStatus(); };
  const go = async (n) => { step = n; await reload(); draw(); window.scrollTo(0, 0); };
  const body = () => ({ choices: { untick: [...choices.untick], renumber: choices.renumber, skip: [...choices.skip], trunk_secrets: choices.trunk_secrets } });
  const tickedIds = () => (plan?.groups || []).flatMap((g) => g.items).filter((it) => it.state === 'add' && it.ticked).map((it) => it.id);
  const status = (k) => m.steps.find((s) => s.key === k)?.status;

  function shell(title, lede, content, actions) {
    clear(root);
    root.append(h('ol', { class: 'wiz-steps', 'aria-label': 'Moving steps' }, STEPS.map((k, i) =>
      h('li', { class: status(k) === 'done' ? 'done' : i === step ? 'now' : '', 'aria-current': i === step ? 'step' : undefined },
        h('span', { class: 'dot' }, status(k) === 'done' ? icon('check') : String(i + 1)), h('button', { class: 'btn plain small lbl', type: 'button', 'data-step': k, onclick: () => go(i) }, SHORT[k])))));
    root.append(h('div', { class: 'card wiz-card' }, h('h1', {}, title), lede ? h('p', { class: 'lede' }, lede) : null, content,
      h('div', { class: 'wiz-actions' }, h('span', { class: 'spacer' }), actions)));
    root.append(h('p', { class: 'center' }, h('button', { class: 'btn plain small', type: 'button', id: 'move-stop', onclick: async () => {
      if (!await confirmBox('Stop moving? What you already brought over stays in SipDeck.', 'Stop moving')) return;
      try { await api('POST', '/move', { action: 'stop' }); toast('Stopped moving'); location.hash = '#/dashboard'; } catch (ex) { toast(ex.message, true); }
    } }, 'Stop moving')));
  }
  const draw = () => [stepBackup, stepCheck, stepLine, stepPhones, stepNumber, stepFinished][step]();
  const nextBtn = (label, to, id) => h('button', { class: 'btn primary', type: 'button', id, onclick: () => go(to) }, label);
  const doneBtn = (key, label, to, id) => h('button', { class: 'btn primary', type: 'button', id, onclick: (e) => busy(e.currentTarget, async () => {
    try { await api('POST', '/move', { action: 'step-done', step: key }); await go(to); } catch (ex) { toast(ex.message, true); }
  }) }, label);

  // 1. backup
  function stepBackup() {
    const msg = h('div', { id: 'move-msg' });
    const input = h('input', { type: 'file', id: 'move-file', accept: '.tar.gz,.tgz,application/gzip,application/x-gzip' });
    const send = async (file) => {
      clear(msg);
      if (!file) return;
      msg.append(h('div', { class: 'note mb', id: 'move-reading' }, 'Reading ' + file.name + '… a big backup can take a few minutes.'));
      try {
        const r = await api('POST', '/move/freepbx/upload', file);
        plan = r.plan;
        await reload();
        await go(1);
      } catch (ex) { clear(msg).append(h('div', { class: 'note bad mb', id: 'move-error' }, ex.message)); input.value = ''; }
    };
    input.addEventListener('change', () => send(input.files[0]));
    const drop = h('label', { class: 'dropzone', for: 'move-file', id: 'move-drop' }, icon('share'), h('span', {}, 'Choose the backup file, or drop it here'));
    drop.addEventListener('dragover', (e) => { e.preventDefault(); });
    drop.addEventListener('drop', (e) => { e.preventDefault(); send(e.dataTransfer.files[0]); });
    shell('Get your backup', 'SipDeck reads a FreePBX backup. It only reads it: nothing is sent anywhere, and the file isn’t kept.', [
      h('ol', { class: 'wiz-list' },
        h('li', {}, 'In FreePBX: Admin → Backup & Restore → Add Backup, tick all modules, Save and Run, then download the .tar.gz.'),
        h('li', {}, 'Choose that file here.')),
      drop, input, msg],
    status('backup') === 'done' && m.held ? nextBtn('Continue with the backup you uploaded', 1, 'move-to-check') : null);
  }

  // 2. check
  async function stepCheck() {
    if (!plan) {
      let r;
      try { r = await api('GET', '/move/freepbx/plan'); } catch (ex) { toast(ex.message, true); }
      if (r?.held) plan = r.plan;
    }
    if (!plan) {
      shell('Check what comes over', null, h('div', { class: 'note mb', id: 'move-nobackup' }, status('check') === 'done'
        ? 'You’ve already brought a backup over. Upload it again if you want to check for anything new.' : 'There’s no backup here to check. Upload one first.'),
      h('span', { class: 'row' }, status('check') === 'done' ? nextBtn('Next: phone line', 2, 'move-skip-ahead') : null, nextBtn('Upload a backup', 0, 'move-to-upload')));
      return;
    }
    drawPlan();
  }

  let timer; let inflight = null; let dirty = false; let applyErr = '';
  const runReplan = async () => {
    dirty = false;
    try { const r = await api('POST', '/move/freepbx/plan', body()); if (!dirty) { plan = r.plan; drawPlan(); } } catch (ex) { toast(ex.message, true); }
  };
  const replan = () => { dirty = true; applyErr = ''; clearTimeout(timer); timer = setTimeout(() => { inflight = runReplan(); }, 150); };
  // flushPlan waits for any change still on its way to the server, so the ticked list sent with Bring these over is the newest.
  const flushPlan = async () => {
    if (timer) { clearTimeout(timer); timer = null; if (dirty) inflight = runReplan(); }
    while (inflight) { const x = inflight; await x; if (inflight === x) inflight = null; }
  };

  function itemRow(it) {
    const sid = it.id.replace(/[^A-Za-z0-9]/g, (ch) => '_' + ch.charCodeAt(0).toString(16)); // never the same for two ids
    const bits = [h('div', { class: 'grow' }, h('b', {}, it.name || it.number || it.id), it.number && it.name ? h('span', { class: 'muted' }, ' · ' + it.number) : null,
      it.detail ? h('div', { class: 'muted small-text' }, it.detail) : null, it.why ? h('div', { class: 'small-text' }, it.why) : null)];
    const row = h('li', { class: 'move-item st-' + it.state, 'data-id': it.id });
    if (it.state === 'add') {
      const box = h('input', { type: 'checkbox', id: 'ck-' + sid, checked: !choices.untick.has(it.id), 'aria-label': 'Bring over ' + (it.name || it.id),
        onchange: (e) => { if (e.target.checked) choices.untick.delete(it.id); else choices.untick.add(it.id); replan(); } });
      row.append(box);
      if (it.use) bits[0].append(h('div', { class: 'small-text' }, 'Will use the number ' + it.use + '.'));
    }
    row.append(...bits);
    if (it.state === 'clash' || choices.renumber[it.id] || choices.skip.has(it.id)) {
      const mode = choices.renumber[it.id] !== undefined ? 'number' : 'skip';
      const inp = h('input', { type: 'text', id: 'use-' + sid, 'aria-label': 'Number to use for ' + (it.name || it.id), value: choices.renumber[it.id] ?? it.suggest ?? '', inputmode: 'numeric', class: 'small-input',
        onchange: (e) => { choices.renumber[it.id] = e.target.value.trim(); choices.skip.delete(it.id); replan(); } });
      const pick = (v) => { if (v === 'skip') { delete choices.renumber[it.id]; choices.skip.add(it.id); } else { choices.skip.delete(it.id); choices.renumber[it.id] = inp.value.trim(); } replan(); };
      const opts = [h('label', {}, h('input', { type: 'radio', name: 'clash-' + sid, id: 'skip-' + sid, value: 'skip', checked: mode === 'skip', onchange: () => pick('skip') }), ' Skip')];
      if (!it.no_renumber) opts.push(h('label', {}, h('input', { type: 'radio', name: 'clash-' + sid, id: 'renum-' + sid, value: 'number', checked: mode === 'number', onchange: () => pick('number') }), ' Use another number ', inp));
      row.append(h('div', { class: 'move-choice' }, opts));
    }
    if (it.needs_secret || choices.trunk_secrets[it.id]) {
      row.append(h('div', { class: 'move-choice' }, h('label', { for: 'pw-' + sid }, 'Password for this line '),
        h('input', { type: 'password', id: 'pw-' + sid, autocomplete: 'off', spellcheck: 'false', value: choices.trunk_secrets[it.id] || '',
          onchange: (e) => { if (e.target.value) choices.trunk_secrets[it.id] = e.target.value; else delete choices.trunk_secrets[it.id]; replan(); } })));
    }
    return row;
  }

  function section(title, items, id) {
    return h('section', { class: 'move-group', id }, h('h3', {}, `${title} (${items.length})`), h('ul', { class: 'move-list' }, items.map(itemRow)));
  }
  const fold = (title, items, id, hint) => h('details', { class: 'move-fold', id }, h('summary', {}, title + ` (${items.length}) `, h('span', { class: 'btn plain small' }, hint)),
    h('ul', { class: 'move-list' }, items.map(itemRow)));

  function drawPlan() {
    const p = plan;
    const parts = [];
    if (!p.tested) parts.push(h('div', { class: 'note warn mb', id: 'move-untested' }, `SipDeck hasn’t been checked against a real FreePBX ${p.version || ''} backup yet. Check the list carefully.`.replace('  ', ' ')));
    if (p.problems?.length) parts.push(h('div', { class: 'note mb' }, p.problems.map((x) => h('div', {}, x))));
    for (const g of p.groups || []) if (g.items.length) parts.push(section(g.title, g.items, 'move-g-' + g.key));
    if (p.needs_you?.length) parts.push(section('Needs you', p.needs_you, 'move-needs'));
    if (p.cant_come_over?.length) parts.push(fold('Can’t come over', p.cant_come_over, 'move-cant', 'See what and why'));
    if (p.already?.length) parts.push(fold('Already here', p.already, 'move-already', 'See what'));
    if (p.unread?.length) parts.push(h('details', { class: 'move-fold', id: 'move-unread' }, h('summary', {}, 'Parts SipDeck doesn’t read'),
      h('ul', { class: 'move-list' }, p.unread.map((u) => h('li', {}, `${u.module}: ${u.count}`)))));
    if (!parts.length) parts.push(h('p', { class: 'muted' }, 'Nothing in this backup can come over.'));
    if (applyErr) parts.unshift(h('div', { class: 'note bad mb', id: 'move-apply-err' }, applyErr));
    shell('Check what comes over', `Everything ticked comes over together, or nothing does. ${p.ticked} ${p.ticked === 1 ? 'thing is' : 'things are'} ticked.`, parts, h('span', { class: 'row' },
      h('button', { class: 'btn', type: 'button', id: 'move-drop-backup', onclick: (e) => busy(e.currentTarget, async () => {
        try { await api('POST', '/move/freepbx/drop'); plan = null; await go(0); } catch (ex) { toast(ex.message, true); }
      }) }, 'Drop this backup'),
      h('button', { class: 'btn primary', type: 'button', id: 'move-apply', disabled: !p.ticked, onclick: (e) => busy(e.currentTarget, async () => {
        try {
          await flushPlan();
          const r = await api('POST', '/move/freepbx/apply', { ...body(), ticked: tickedIds() });
          applyErr = ''; plan = null; choices.untick.clear(); choices.skip.clear(); choices.renumber = {}; choices.trunk_secrets = {};
          toast(`Brought over ${r.added} ${r.added === 1 ? 'thing' : 'things'}`);
          await go(2);
        } catch (ex) {
          toast(ex.message, true);
          applyErr = ex.message;
          if (ex.status === 409) { await runReplan(); } else drawPlan(); // the list is redrawn from the server; the message stays on it
        }
      }) }, 'Bring these over')));
  }

  // 3. the phone line
  function stepLine() {
    const lines = m.lines || [];
    const parts = [];
    if (lines.length) {
      parts.push(h('ul', { class: 'move-list', id: 'move-lines' }, lines.map((l) => h('li', { class: 'move-item', 'data-id': l.id },
        h('div', { class: 'grow' }, h('b', {}, l.name), h('div', { class: 'muted small-text' }, l.enabled ? 'On' : 'Switched off. FreePBX still takes your calls until you move your number.'))))));
      if (lines.some((l) => !l.enabled)) parts.push(h('p', { class: 'muted', id: 'move-line-off' }, 'A line you brought over stays switched off so nothing changes while FreePBX is still in charge. You turn it on in step 5, when you move your number. Or connect a new Telnyx line below.'));
    }
    const box = h('div', { id: 'move-telnyx' });
    parts.push(lines.length ? drawer('Connect a new Telnyx line', null, box) : box);
    shell('Connect your phone line', lines.length ? null : 'Sign in to Telnyx to make a line for SipDeck.', parts, h('span', { class: 'row' }, nextBtn('Next: phones', 3, 'move-next-phones')));
    telnyxFlow(box, { ret: 'move', initial: txBack, done: () => go(2) });
  }

  // 4. phones
  function stepPhones() {
    shell('Move your phones', 'Move one phone first and check it.', [
      h('p', {}, h('a', { class: 'btn', href: '#/phones', id: 'move-phones-link' }, 'Open desk phone setup')),
      h('p', { class: 'muted' }, 'Check that it rings and can call out. Then move the rest. You can keep using FreePBX for any phone you haven’t moved yet.')],
    doneBtn('phones', 'Done', 4, 'move-phones-done'));
  }

  // 5. number
  function stepNumber() {
    const lines = m.lines || [];
    const tx = lines.filter((l) => l.telnyx_line && !l.telnyx_moved);
    const parts = [];
    for (const l of tx) {
      parts.push(h('div', { class: 'move-item' }, h('div', { class: 'grow' }, h('b', {}, l.name)),
        h('button', { class: 'btn primary', type: 'button', id: 'move-number-' + l.id, onclick: () => runMove({ id: l.id }, 'move', () => go(4)) }, 'Move my number to SipDeck')));
    }
    for (const l of lines.filter((x) => !x.enabled && !x.telnyx_line)) {
      parts.push(h('div', { class: 'move-item' }, h('div', { class: 'grow' }, h('b', {}, l.name),
        h('div', { class: 'muted small-text' }, 'This makes your phone company send calls to SipDeck.')),
        h('button', { class: 'btn', type: 'button', id: 'turn-on-' + l.id, onclick: (e) => busy(e.currentTarget, async () => {
          try { await api('POST', '/move', { action: 'turn-on-line', trunk_id: l.id }); toast(l.name + ' is on'); await go(4); } catch (ex) { toast(ex.message, true); }
        }) }, 'Turn on ' + l.name)));
    }
    if (!tx.length) parts.push(h('p', {}, 'Point your number at SipDeck in your phone company’s portal.'));
    if (lines.some((l) => l.telnyx_moved)) parts.push(h('div', { class: 'note ok mb' }, 'Your number now uses SipDeck.'));
    shell('Move your number', 'This is the step that makes SipDeck take your real calls. Do it when the phones are ready.', parts,
      doneBtn('number', 'Done', 5, 'move-number-done'));
  }

  // 6. finished
  function stepFinished() {
    shell('Finished', 'Check each of these before you turn FreePBX off.', h('ul', { class: 'wiz-list', id: 'move-checklist' },
      ['Calls come in and go out', 'Voicemail works, and its PIN is right', 'Dialing 933 (the 911 test line) reaches the test recording', 'Every phone rings'].map((t) => h('li', {}, t))),
    h('button', { class: 'btn primary', type: 'button', id: 'move-finished', onclick: (e) => busy(e.currentTarget, async () => {
      try { await api('POST', '/move', { action: 'step-done', step: 'finished' }); toast('Moved. Welcome to SipDeck.'); location.hash = '#/dashboard'; } catch (ex) { toast(ex.message, true); }
    }) }, 'We’re finished'));
  }

  draw();
}
