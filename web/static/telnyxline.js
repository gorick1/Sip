// Connecting a phone line at Telnyx: sign in (or paste an API key), pick a
// number, and let SipDeck make the line. Used by guided setup and by
// Connections → Phone lines. The sign-in itself is kept by the server, in
// memory; nothing secret passes through this file except a pasted API key.
import { h, clear, api as plainApi, toast, busy, modal, drawer, pill } from './ui.js';

// Telnyx answers 401 when its own sign-in has ended. That must not sign the
// person out of SipDeck, so only a 401 about SipDeck's own session does that.
async function api(method, path, body) {
  try { return await plainApi(method, path, body, { allow401: true }); } catch (ex) {
    if (ex.status === 401 && !/^Sign in with Telnyx/.test(ex.message)) window.dispatchEvent(new Event('sipdeck:logout'));
    throw ex;
  }
}

const PORTAL_NUMBERS = 'https://portal.telnyx.com/#/app/numbers/my-numbers';

// takeSignInResult reads ?telnyx=ok|error&why=… from the address, removes it,
// and says what Telnyx told us. `base` is the address to leave behind.
export function takeSignInResult(base) {
  const m = location.hash.match(/[?&]telnyx=(ok|error)(?:&why=([a-z]+))?/);
  if (!m) return null;
  history.replaceState(null, '', base);
  return { ok: m[1] === 'ok', why: m[2] || '' };
}

export const signInFailure = (r) => (r.why === 'denied' ? 'Telnyx sign-in was cancelled.' : 'Telnyx sign-in didn’t finish. Try again, or use an API key.');

// telnyxLoad reads the sign-in state and, when signed in, the account's numbers.
export async function telnyxLoad() {
  const out = { status: { signed_in: false }, numbers: new Map(), profiles: [] };
  try { out.status = await api('GET', '/telnyx/status'); } catch { return out; }
  if (out.status.signed_in) {
    try {
      const r = await api('GET', '/telnyx/numbers');
      for (const n of r.numbers || []) out.numbers.set(n.id, n);
      out.profiles = r.profiles || [];
    } catch { out.status.signed_in = false; }
  }
  return out;
}

// startSignIn sends the person to Telnyx's own page. They come back to `ret`.
export async function startSignIn(ret) {
  const r = await api('POST', '/telnyx/signin', { return: ret });
  location.href = r.url;
}

// showPlan asks the person to agree to exactly what SipDeck will change.
export function showPlan(title, plan, label) {
  return modal(title, h('div', {}, h('p', {}, 'SipDeck will:'), h('ul', { class: 'wiz-list tx-plan' }, plan.map((p) => h('li', {}, p)))),
    { saveLabel: label, onSave: async () => true });
}

// telnyxFlow draws the sign-in and number picker into `box`.
//   ret      where Telnyx sends the person back to: 'wizard' or 'trunks'
//   ring()   the extension ids that should ring for incoming calls (guided setup only)
//   done(r)  called after the line is made, with the server's answer
//   initial  the result of takeSignInResult, to show if the sign-in failed
export async function telnyxFlow(box, { ret, ring, done, initial }) {
  const body = h('div', { class: 'tx-flow', id: 'tx-flow' });
  box.append(body);
  let pending = initial && !initial.ok ? signInFailure(initial) : '';

  const note = (text, kind = '') => h('div', { class: 'note ' + kind + ' mb' }, text);

  async function draw() {
    let st;
    try { st = await api('GET', '/telnyx/status'); } catch (ex) { clear(body); body.append(note(ex.message, 'bad')); return; }
    clear(body);
    if (pending) { body.append(note(pending, 'bad')); pending = ''; }
    if (st.signed_in) await drawNumbers(); else drawSignIn(st);
  }

  function drawSignIn(st) {
    const keyIn = h('input', { type: 'password', id: 'tx-key', autocomplete: 'off', spellcheck: 'false', placeholder: 'Paste your Telnyx API key' });
    const useKey = h('button', { class: 'btn', type: 'button', id: 'tx-usekey', onclick: () => busy(useKey, async () => {
      try { await api('POST', '/telnyx/key', { key: keyIn.value }); keyIn.value = ''; await draw(); } catch (ex) { toast(ex.message, true); }
    }) }, 'Use this key');
    body.append(
      st.can_signin
        ? h('div', {}, h('button', { class: 'btn primary big', type: 'button', id: 'tx-signin', onclick: (e) => busy(e.currentTarget, async () => {
            try { await startSignIn(ret); } catch (ex) { toast(ex.message, true); }
          }) }, 'Sign in with Telnyx'),
          h('p', { class: 'muted small-text mt-xs' }, 'You type your Telnyx password only on Telnyx’s own page.'))
        : note(st.signin_problem),
      drawer('Use an API key instead', null, h('div', { class: 'field' }, h('label', { for: 'tx-key' }, 'Telnyx API key'), keyIn,
        h('div', { class: 'hint' }, 'SipDeck keeps it in memory for an hour and never saves it.')), useKey));
  }

  async function drawNumbers() {
    let data;
    try { data = await api('GET', '/telnyx/numbers'); } catch (ex) { pending = ex.message; await draw(); return; }
    const nums = data.numbers || [];
    const out = h('div', { class: 'tx-out', id: 'tx-out' });
    const planBox = h('div', { class: 'tx-planbox', id: 'tx-plan' });
    const profileBox = h('div', { class: 'tx-profile' });
    let chosen = nums.find((n) => !n.connection_id)?.id || nums[0]?.id || '';
    let profile = '';
    const go = h('button', { class: 'btn primary', type: 'button', id: 'tx-go', hidden: true }, 'Set up this line');

    const ask = async (confirm) => api('POST', '/telnyx/line', { number_id: chosen, profile_id: profile, ring: ring ? ring() : undefined, confirm });
    async function showPlanFor() {
      clear(planBox); clear(profileBox); go.hidden = true;
      if (!chosen) return;
      try {
        const r = await ask(false);
        planBox.append(h('p', {}, 'SipDeck will:'), h('ul', { class: 'wiz-list tx-plan' }, r.plan.map((p) => h('li', {}, p))));
        go.hidden = false;
      } catch (ex) {
        if (ex.body?.need === 'profile') {
          const sel = h('select', { id: 'tx-profile', onchange: (e) => { profile = e.target.value; showPlanFor(); } },
            h('option', { value: '' }, 'Choose…'), ex.body.profiles.map((p) => h('option', { value: p.id, selected: p.id === profile }, p.name || p.id)));
          profileBox.append(h('div', { class: 'field' }, h('label', { for: 'tx-profile' }, 'Outbound voice profile'), sel,
            h('div', { class: 'hint' }, 'It decides how calls out are billed in Telnyx.')));
        } else if (ex.body?.url) {
          planBox.append(note(ex.message), h('a', { class: 'btn small', href: ex.body.url, target: '_blank', rel: 'noopener noreferrer' }, 'Open Telnyx'));
        } else planBox.append(note(ex.message, 'bad'));
      }
    }
    go.onclick = () => busy(go, async () => {
      if (ring && !ring().length) { toast('Pick at least one person to ring for incoming calls', true); return; }
      try {
        const r = await ask(true);
        await finished(r);
      } catch (ex) {
        clear(out);
        if (ex.body?.made?.length) out.append(h('p', {}, 'Made so far:'), h('ul', { class: 'wiz-list' }, ex.body.made.map((m) => h('li', {}, m))));
        out.append(note(ex.message, 'bad'), h('p', { class: 'muted small-text' }, 'You can press Set up this line again. SipDeck reuses what it already made.'));
      }
    });

    body.append(h('div', { class: 'row between mb' }, h('p', { class: 'ok-line' }, 'Signed in to Telnyx. ', nums.length ? 'Which number?' : ''),
      h('button', { class: 'btn plain small', type: 'button', id: 'tx-signout', onclick: async () => { try { await api('POST', '/telnyx/signout'); } catch (ex) { toast(ex.message, true); } await draw(); } }, 'Sign out of Telnyx')));
    if (!nums.length) {
      body.append(note('There are no phone numbers on this Telnyx account yet.'), h('a', { class: 'btn small', href: data.numbers_url || PORTAL_NUMBERS, target: '_blank', rel: 'noopener noreferrer' }, 'Get a number in Telnyx'));
      return;
    }
    const list = h('div', { class: 'tx-numbers', id: 'tx-numbers', role: 'radiogroup' }, nums.map((n) => h('label', { class: 'tx-num' },
      h('input', { type: 'radio', name: 'tx-number', value: n.id, checked: n.id === chosen, onchange: () => { chosen = n.id; profile = ''; showPlanFor(); } }),
      h('span', { class: 'tx-n' }, n.pretty || n.e164),
      h('span', { class: 'muted small-text' }, n.used_by_sipdeck ? 'already SipDeck’s' : n.connection_id ? `now used by “${n.connection_name || 'another connection'}”` : 'not used'),
      n.emergency_set ? pill('911 address: set', 'ok')
        : h('span', {}, pill('911 address: missing', 'warn'), ' ', h('a', { href: PORTAL_NUMBERS, target: '_blank', rel: 'noopener noreferrer' }, 'Add it in Telnyx'))
    )));
    body.append(list, profileBox, planBox, h('div', { class: 'mt-xs' }, go), out);
    await showPlanFor();

    async function finished(r) {
      clear(out); go.hidden = true;
      out.append(h('p', { class: 'ok-line' }, 'Your line is set up.'), h('ul', { class: 'wiz-list' }, (r.made || []).map((m) => h('li', {}, m))));
      if (!r.moved) out.append(note('Your number stays where it is for now. When you’re ready, press Move my number to SipDeck under Connections.'));
      const state = h('p', { class: 'muted', id: 'tx-state' }, ret === 'wizard' ? 'It connects when you turn SipDeck on in the last step.' : '');
      out.append(state);
      if (ret !== 'wizard') await waitForLine(r.trunk_id, state);
      if (done) done(r);
    }
  }

  // Wait for the new line to show as connected (when SipDeck is already running it).
  async function waitForLine(trunkId, el) {
    const stNow = async () => { try { return await api('GET', '/status'); } catch { return {}; } };
    let s = await stNow();
    if (!s.asterisk || s.dirty) { el.textContent = 'Press Apply changes to start the line. It can take a minute to connect.'; return; }
    el.textContent = 'Waiting for the line to connect…';
    for (let i = 0; i < 20; i++) {
      if (s.registrations?.['trunk-' + trunkId] === 'Registered') { el.textContent = 'Connected.'; return; }
      await new Promise((r) => setTimeout(r, 3000));
      s = await stNow();
    }
    el.textContent = 'Not connected yet. It can take a minute; check Connections later.';
  }

  await draw();
}

// What a Telnyx line adds to its row in Connections: the number, its 911
// address, and the button to move it. `tx` is what telnyxLoad gave.
export function telnyxTrunkExtras(t, tx, after) {
  if (!t.telnyx_connection_id) return null;
  const n = tx.numbers.get(t.telnyx_number_id);
  const bits = [];
  if (n) {
    bits.push(n.emergency_set ? pill('911 address: set', 'ok')
      : h('span', {}, pill('911 address: missing', 'warn'), ' ', h('a', { href: PORTAL_NUMBERS, target: '_blank', rel: 'noopener noreferrer' }, 'Add it in Telnyx')));
  } else if (!tx.status.signed_in) bits.push(h('span', { class: 'muted small-text' }, '911 address: sign in with Telnyx to check'));
  const back = t.telnyx_moved && t.telnyx_prev_connection_id;
  const onOurs = n && n.connection_id === t.telnyx_connection_id;
  const act = async (kind) => {
    if (!tx.status.signed_in) {
      sessionStorage.setItem('txPending', JSON.stringify({ kind, id: t.id }));
      try { await startSignIn('trunks'); } catch (ex) { toast(ex.message, true); }
      return;
    }
    await runMove(t, kind, after);
  };
  if (back) bits.push(h('button', { class: 'btn small', type: 'button', onclick: () => act('move-back') }, 'Move it back'));
  // A saved way back with the number already ours means a move's outcome was unknown: pressing this settles it.
  else if (!t.telnyx_moved && (!onOurs || t.telnyx_prev_connection_id)) bits.push(h('button', { class: 'btn small', type: 'button', onclick: () => act('move') }, 'Move my number to SipDeck'));
  return h('div', { class: 'tx-extras' }, bits);
}

// runMove shows what will change, then does it once the person agrees.
export async function runMove(t, kind, after) {
  const path = `/trunks/${t.id}/telnyx/${kind}`;
  try {
    const r = await api('POST', path, {});
    const ok = await showPlan(kind === 'move' ? 'Move your number to SipDeck' : 'Move your number back', r.plan, kind === 'move' ? 'Move it' : 'Move it back');
    if (!ok) return;
    await api('POST', path, { confirm: true });
    toast(kind === 'move' ? 'Your number now uses SipDeck' : 'Your number is back where it was');
    if (after) after();
  } catch (ex) { toast(ex.message, true); }
}

// Add a Telnyx line from Connections, in a dialog.
export async function addTelnyxLine(after, initial) {
  const box = h('div');
  const m = modal('Add a Telnyx line', box, {});
  await telnyxFlow(box, { ret: 'trunks', initial, done: () => { if (after) after(); } });
  return m;
}
