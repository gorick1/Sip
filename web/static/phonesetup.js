// Setting up a desk phone from one screen. One component, used by the Desk
// phones page and by the guided setup. It shows the phone, asks whose it is,
// starts a job on the server and follows its steps until the phone is done.
import { h, api, toast, attempt, modal, busy, tile } from './ui.js';

const BRANDS = { yealink: 'Yealink', grandstream: 'Grandstream', poly: 'Poly', generic: 'Phone' };
const WIFI = /\b(w5\d|w7\d|wh6\d|cp9\d{2}w|wifi|wi-fi|t5\dw)\b/i;

// What to do on the phone itself when SipDeck can't do it from here. Keyed by
// brand, then by a pattern for the model family. Unknown models get the
// generic steps at the end.
const RESET_STEPS = {
  yealink: [
    [/^t(2|3|4|5)\d/i, ['Press OK on the phone, then open Settings (or press the Menu button).', 'Choose Advanced Settings. If it asks for a password, try admin.', 'Choose Reset to factory, then confirm.', 'Wait for the phone to restart. It will be ready to find in about 3 minutes.']],
  ],
  grandstream: [
    [/^gxp/i, ['Press the Menu button on the phone.', 'Choose System, then Factory reset.', 'Pick Reset all (or Full reset), then confirm.', 'Wait for the phone to restart, about 2 minutes.']],
    [/^gac/i, ['Open Settings on the phone.', 'Choose System, then Reset.', 'Choose Factory reset, then confirm.', 'Wait for the phone to restart.']],
  ],
};
const GENERIC_RESET = ['Look for Reset or Factory reset in the phone’s menu, or hold the reset pin hole on the back for ten seconds.', 'Confirm the reset on the phone.', 'Wait for it to restart (about 3 minutes).'];

export function resetSteps(vendor, model) {
  const list = RESET_STEPS[vendor] || [];
  const hit = list.find(([re]) => re.test(model || ''));
  return hit ? hit[1] : GENERIC_RESET;
}

// ---- small helpers ----
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const lamp = { done: 'ready', running: 'working', failed: 'bad', pending: 'off' };

function copyButton(getText, label = 'Copy') {
  const b = h('button', { class: 'btn small', type: 'button' }, label);
  b.onclick = async () => {
    try { await navigator.clipboard.writeText(getText()); toast('Copied'); } catch { toast('Select the text and copy it by hand', true); }
  };
  return b;
}

// What to say about the network, when a phone can't reach SipDeck.
export async function portsNote() {
  const r = await api('GET', '/phone-setup/router').catch(() => null);
  const file = r?.file_port || '8088', sip = r?.sip_port || 5060;
  return `If the phone sits on a different network from SipDeck, allow ports ${file} (settings file) and ${sip}/${sip + 1} (calls) between them.`;
}

// The router help: option 66, and what to type into a phone that can't use it.
export async function routerHelp() {
  const r = await api('GET', '/phone-setup/router').catch(() => null);
  if (!r) return h('p', { class: 'muted' }, 'Router details are not available right now.');
  return h('div', { class: 'router-help' },
    h('p', {}, h('b', {}, 'Let your router hand out the address. '), 'Many routers can tell every new phone where to look. Put this in the router’s option 66 field:'),
    h('div', { class: 'row' }, h('code', { class: 'mono wrap router-addr' }, r.address), copyButton(() => r.address)),
    h('p', { class: 'muted small-text' }, 'SipDeck can’t change your router. On your router’s settings page, look for a field called “option 66” or “TFTP server”.'),
    h('p', {}, h('b', {}, 'If your router can’t do that, '), 'open the phone’s own web page, find the setting for automatic setup, type this address into the server field and restart the phone:'),
    h('div', { class: 'row' }, h('code', { class: 'mono wrap phone-addr' }, r.address), copyButton(() => r.address)),
    r.seen_via_router ? h('p', { class: 'note ok' }, 'A phone has already found SipDeck this way.') : null);
}

// ---- the job view: steps, waiting states, results ----
function stepList(job) {
  return h('ol', { class: 'setup-steps', 'aria-live': 'polite' }, (job.steps || []).map((s) =>
    h('li', { class: 'st-' + s.state, 'data-state': s.state }, h('span', { class: 'lampline', 'data-lamp': lamp[s.state] || 'off' }, s.name))));
}

// jobView draws a job into box and polls it every two seconds until it
// stops. onChange(job) is called with each update.
export function followJob(box, id, ctx = {}) {
  let dead = false;
  const stop = () => { dead = true; };
  const act = async (path, body) => {
    try { await api('POST', path, body); } catch (e) { toast(e.message, true); }
    if (dead) return;
    tick(true);
  };
  async function tick(once) {
    for (;;) {
      let job;
      try { job = await api('GET', '/phone-setup/' + id); } catch (e) { if (!dead) box.replaceChildren(h('p', { class: 'note bad' }, e.message)); return; }
      if (dead || !box.isConnected) return;
      draw(job);
      ctx.onChange?.(job);
      if (job.state !== 'running') return;
      await sleep(2000);
      if (once === true) once = false;
    }
  }
  function draw(job) {
    const kids = [];
    if (job.was) kids.push(h('p', { class: 'muted' }, `It's now “${job.was}” on another phone system.`));
    if (job.button_names?.length) kids.push(h('p', { class: 'muted small-text' }, 'Buttons it has now: ' + job.button_names.join(', ') + '.'));
    if (job.untested) kids.push(h('p', { class: 'note warn' }, 'Not tested yet on this model. SipDeck saves the phone’s old settings first, and you can put them back.'));
    kids.push(stepList(job));
    const pw = (hint, label = 'Phone password') => {
      const input = h('input', { type: 'password', autocomplete: 'off', id: 'setup-pw-' + id, 'aria-label': label });
      const go = h('button', { class: 'btn primary', type: 'button', id: 'setup-go-' + id }, 'Continue');
      go.onclick = () => busy(go, () => act(`/phone-setup/${id}/retry`, { password: input.value }));
      input.onkeydown = (e) => { if (e.key === 'Enter') go.click(); };
      return h('div', { class: 'field' }, h('label', { for: 'setup-pw-' + id }, label), h('div', { class: 'row' }, input, go), hint ? h('div', { class: 'hint' }, hint) : null);
    };
    if (job.state === 'waiting') {
      if (job.need === 'password') kids.push(h('p', {}, job.error || 'SipDeck needs this phone’s password.'), pw('SipDeck tries it on your other phones too.'));
      else if (job.need === 'own-password') kids.push(h('p', { class: 'note warn' }, 'This phone didn’t take that password. Type the one for this phone.'), pw('', 'This phone’s password'));
      else if (job.need === 'put-back-password') kids.push(h('p', {}, job.error || 'The saved copy doesn’t include the phone line’s password.'), pw('The saved copy doesn’t include it. It is the password for this phone’s line on the old system.', 'Phone line password'));
      else if (job.need === 'line-password') {
        const input = h('input', { type: 'password', autocomplete: 'off', id: 'setup-line-' + id, 'aria-label': 'Phone line password' });
        const enter = h('button', { class: 'btn primary', type: 'button', id: 'setup-line-go-' + id }, 'Enter the line password now');
        enter.onclick = () => { if (!input.value) { input.focus(); toast('Type the line password first', true); return; } return busy(enter, () => act(`/phone-setup/${id}/retry`, { password: input.value })); };
        const skip = h('button', { class: 'btn', type: 'button', id: 'setup-skip-' + id }, 'Go ahead without it');
        skip.onclick = () => busy(skip, () => act(`/phone-setup/${id}/retry`, { go_ahead: true }));
        kids.push(h('p', {}, job.error), h('div', { class: 'field' }, h('label', { for: 'setup-line-' + id }, 'Phone line password'), input, h('div', { class: 'hint' }, 'The password for this phone’s line on the old system. SipDeck keeps it only until it restarts.')), h('div', { class: 'row' }, enter, skip));
      }
      else if (job.need === 'locked') {
        const b = h('button', { class: 'btn primary', type: 'button', id: 'setup-retry-' + id }, 'Try again');
        b.onclick = () => busy(b, () => act(`/phone-setup/${id}/retry`, {}));
        kids.push(h('p', { class: 'note warn' }, job.error || 'The phone has locked itself after too many tries. Wait for it to unlock.'), b);
      } else if (job.need === 'apply-others') {
        const go = h('button', { class: 'btn primary', type: 'button', id: 'setup-apply-' + id }, 'Set up and apply everything');
        go.onclick = () => busy(go, () => act(`/phone-setup/${id}/retry`, {}));
        const no = h('button', { class: 'btn', type: 'button', onclick: () => { stop(); ctx.onCancel?.(); } }, 'Cancel');
        kids.push(h('p', { class: 'note warn' }, job.error || 'Your other unsaved changes will go live too.'), h('div', { class: 'row' }, go, no));
      } else kids.push(h('p', {}, job.error || 'SipDeck needs something from you.'));
    } else if (job.state === 'failed' || job.state === 'interrupted') {
      const needsReset = /reset/i.test(job.error || '');
      kids.push(h('p', { class: 'note bad' }, job.state === 'interrupted' ? 'This was interrupted. Press Try again.' : job.error));
      if (needsReset && ctx.phone) kids.push(resetPanel(ctx.phone, ctx));
      else {
        const b = h('button', { class: 'btn', type: 'button', id: 'setup-retry-' + id }, 'Try again');
        b.onclick = () => busy(b, () => act(`/phone-setup/${id}/retry`, {}));
        kids.push(b);
      }
    } else if (job.state === 'done') {
      kids.push(h('p', { class: 'note ok' }, job.kind === 'putback' ? 'Put back the way it was.' : 'Done. The phone is connected.'));
      if (job.notice) kids.push(h('p', { class: 'muted small-text' }, job.notice));
      if (job.phone_id && job.kind !== 'putback') {
        const b = h('button', { class: 'btn', type: 'button', id: 'setup-check-' + id }, 'Check it now');
        b.onclick = () => busy(b, async () => { await attempt(() => api('POST', `/phones/${job.phone_id}/resync`), 'The phone is checking in'); });
        kids.push(h('div', { class: 'row' }, b));
      }
    }
    box.replaceChildren(...kids);
  }
  tick();
  return stop;
}

// ---- the reset path ----
// For a phone SipDeck can't sign in to: do a factory reset on the phone, plug
// it in with a cable, and let it find SipDeck on its own.
export function resetPanel(phone, ctx = {}) {
  const steps = resetSteps(phone.vendor, phone.model);
  const wifi = WIFI.test(phone.model || '');
  const arrive = h('div', { id: 'reset-wait-' + (phone.mac || phone.ip), class: 'note' }, h('span', { class: 'lampline', 'data-lamp': 'busy' }, 'Waiting for the phone…'));
  const addr = h('div', { class: 'router-wrap' }, 'Loading…');
  routerHelp().then((el) => addr.replaceChildren(el));
  let stopped = false;
  const startedAt = Date.now() - 1000;
  (async () => {
    // Once the phone has been reset it asks for its settings and shows up in
    // the found list again. It has to be this phone: the MAC must match.
    for (let i = 0; i < 150 && !stopped && arrive.isConnected; i++) {
      await sleep(4000);
      try {
        const list = await api('GET', '/discovery');
        const hits = (list || []).filter((d) => phone.mac && d.tied && d.mac === phone.mac && new Date(d.last_seen).getTime() > startedAt)
          .sort((a, b) => new Date(b.last_seen) - new Date(a.last_seen));
        if (hits.length) { stopped = true; ctx.onArrived?.(hits[0]); return; }
      } catch { /* try again */ }
    }
  })();
  const box = h('div', { class: 'reset-panel', id: 'reset-panel-' + (phone.mac || phone.ip) },
    h('h3', {}, 'Set it up with a reset'),
    wifi ? h('p', { class: 'note warn' }, 'Plug it in with a cable first. A reset forgets the Wi-Fi, so the phone can’t find SipDeck over Wi-Fi.') : null,
    h('ol', { class: 'steps' }, steps.map((s) => h('li', {}, s))),
    addr, arrive);
  box.stop = () => { stopped = true; };
  return box;
}

// ---- the setup card ----
// d is a found phone. ctx: { people: [[id,label]], addPerson(): Promise<id|null>,
// onDone(), adoptLater?(d) }.
export function setupCard(d, ctx) {
  const root = h('div', { class: 'card setup-card', 'data-ip': d.ip });
  const name = `${BRANDS[d.vendor] || d.vendor} ${d.model || ''}`.trim();
  let stop = null;

  const who = h('select', { id: 'setup-who-' + d.id, 'aria-label': 'Whose phone is it?' });
  const fill = (pick) => {
    who.replaceChildren(h('option', { value: '' }, 'Choose…'), ...ctx.people().map(([v, l]) => h('option', { value: v }, l)),
      ctx.addPerson ? h('option', { value: '__new' }, 'Add a new person…') : null);
    if (pick) who.value = pick;
  };
  fill();
  who.onchange = async () => {
    if (who.value !== '__new') return;
    who.value = '';
    const id = await ctx.addPerson();
    fill(id || '');
  };
  const keep = h('input', { type: 'radio', name: 'keep-' + d.id, value: 'keep', checked: true, id: 'keep-yes-' + d.id });
  const fresh = h('input', { type: 'radio', name: 'keep-' + d.id, value: 'fresh', id: 'keep-no-' + d.id });
  const warn = h('p', { class: 'note warn', hidden: true, id: 'setup-911-' + d.id });
  const warnOthers = h('p', { class: 'note warn', hidden: true });
  api('GET', '/phone-setup/check').then((c) => {
    if (c.no_911) { warn.textContent = '911 isn’t set up yet, so phones here can’t call emergency services. Set it up under Connections first, and keep another way to call for help while you do this.'; warn.hidden = false; }
    if (c.others_waiting) { warnOthers.textContent = 'You have other changes waiting. Setting up this phone will ask before they go live too.'; warnOthers.hidden = false; }
  }).catch(() => {});

  const body = h('div', { class: 'setup-body' });
  const go = h('button', { class: 'btn primary', type: 'button', id: 'setup-start-' + d.id }, 'Set up this phone');
  const jobBox = h('div', { class: 'setup-job', hidden: true });
  const pwBox = h('div', { class: 'field' }, h('label', { for: 'setup-first-' + d.id }, 'Phone password'),
    h('input', { type: 'password', autocomplete: 'off', id: 'setup-first-' + d.id, placeholder: 'Leave empty to use the one SipDeck already knows' }),
    h('div', { class: 'hint' }, 'The password for the phone’s own web page. SipDeck tries it on your other phones too.'));

  go.onclick = () => busy(go, async () => {
    if (!who.value) { toast('Choose whose phone it is first', true); who.focus(); return; }
    const req = { discovered_id: d.id, keep_buttons: keep.checked, password: pwBox.querySelector('input').value };
    req.extension_id = who.value;
    try {
      const j = await api('POST', '/phone-setup', req);
      pwBox.querySelector('input').value = '';
      body2.hidden = true; jobBox.hidden = false;
      stop = followJob(jobBox, j.id, { phone: { vendor: d.vendor, model: d.model, ip: d.ip, mac: d.mac }, onChange: (job) => { if (job.state === 'done') ctx.onDone?.(job); }, onCancel: () => { jobBox.hidden = true; body2.hidden = false; }});
    } catch (e) { toast(e.message, true); }
  });

  // The phone came back after a reset: adopt it and wait for it. Nothing is signed in to.
  const startReset = async (hit) => {
    if (!who.value) { toast('Choose whose phone it is, and the setup carries on by itself', true); return; }
    try {
      const j = await api('POST', '/phone-setup', { discovered_id: hit.id, extension_id: who.value, keep_buttons: false, reset: true });
      body2.hidden = true; jobBox.hidden = false;
      stop = followJob(jobBox, j.id, { phone: { vendor: d.vendor, model: d.model, ip: hit.ip, mac: d.mac }, onChange: (job) => { if (job.state === 'done') ctx.onDone?.(job); }, onCancel: () => { jobBox.hidden = true; body2.hidden = false; } });
    } catch (e) { toast(e.message, true); }
  };
  const later = ctx.adoptLater ? h('button', { class: 'btn small plain', type: 'button', id: 'setup-later-' + d.id, onclick: () => ctx.adoptLater(d) }, 'Add without setting up') : null;
  const resetHolder = h('div', { hidden: true });
  const resetBtn = h('button', { class: 'btn small plain', type: 'button', id: 'setup-reset-' + d.id }, 'Set it up with a reset');
  resetBtn.onclick = () => { if (resetHolder.hidden) { resetHolder.replaceChildren(resetPanel({ vendor: d.vendor, model: d.model, ip: d.ip, mac: d.mac }, { onArrived: startReset })); resetHolder.hidden = false; } else { resetHolder.firstChild?.stop?.(); resetHolder.hidden = true; } };
  const body2 = h('div', {},
    h('div', { class: 'field' }, h('label', { for: who.id }, 'Whose phone is it?'), who),
    h('fieldset', { class: 'field' }, h('legend', {}, 'Buttons it has now'),
      h('label', { class: 'row' }, keep, ' Keep them'), h('label', { class: 'row' }, fresh, ' Start fresh'),
      h('div', { class: 'hint' }, 'SipDeck reads them when it signs in. Start fresh uses your standard layout.')),
    pwBox, warn, warnOthers, h('div', { class: 'row' }, go, resetBtn, later), resetHolder);

  root.append(h('div', { class: 'row' }, tile('phone'), h('div', { class: 'grow' }, h('b', {}, name), h('div', { class: 'muted small-text' }, d.ip)), ctx.menu || null), body2, jobBox);
  root.stop = () => stop?.();
  return root;
}

// ---- put it back the way it was ----
export async function putBackSheet(phone, route) {
  let info;
  try { info = await api('GET', `/phones/${phone.id}/saved`); } catch (e) { toast(e.message, true); return; }
  if (!info.saved) {
    await modal('Put it back the way it was', h('p', {}, 'SipDeck didn’t save this phone’s old settings, so there is nothing to put back. You can still reset the phone yourself.'), {});
    return;
  }
  const pw = h('input', { type: 'password', autocomplete: 'off', id: 'putback-pw', 'aria-label': 'Phone line password' });
  const body = h('div', {}, h('p', {}, 'This gives the phone back the settings it had before SipDeck, and it will restart. It will stop working with SipDeck.'),
    info.needs_line_password ? h('div', { class: 'field' }, h('label', { for: 'putback-pw' }, 'Phone line password'), pw, h('div', { class: 'hint' }, 'The saved copy doesn’t include it. It is the password for this phone’s line on the old system.')) : null);
  const job = await modal('Put it back the way it was', body, { saveLabel: 'Put it back', onSave: () => api('POST', `/phones/${phone.id}/put-back`, { line_password: pw.value }) });
  if (job && job.id) {
    const box = h('div', { class: 'setup-job' });
    const stop = followJob(box, job.id, { onChange: () => {} });
    await modal('Putting it back', box, {});
    stop();
    route?.();
  }
}

// Forget the one password SipDeck keeps for signing in to phones.
export function forgetButton() {
  return h('button', { class: 'btn small', type: 'button', id: 'forget-phone-passwords', onclick: async () => {
    const ok = await modal('Forget phone passwords?', h('p', {}, 'SipDeck forgets the passwords it uses to sign in to your phones. Next time you set up a phone it will ask again.'), { saveLabel: 'Forget them', onSave: () => api('POST', '/phone-admin/forget') });
    if (ok) toast('Forgotten');
  } }, 'Forget phone passwords');
}
