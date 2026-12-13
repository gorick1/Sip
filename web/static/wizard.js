// Guided setup: people → desk phones → phone number → turn it on. It opens by
// itself after the first account is made, and again at each sign-in until it's
// finished or dismissed. The box's address is worked out, not asked for.
import { h, clear, api, toast, icon, tile, form, busy, provURL, drawer } from './ui.js';
import { setupCard, routerHelp, portsNote } from './phonesetup.js';
import { telnyxFlow, takeSignInResult } from './telnyxline.js';

const VENDORS = { yealink: 'Yealink', grandstream: 'Grandstream', poly: 'Poly', generic: 'SIP device' };

const STEPS = [
  ['people', 'People', 'person'],
  ['phones', 'Phones', 'phone'],
  ['line', 'Phone number', 'cloud'],
  ['finish', 'Turn it on', 'check'],
];
const SAVED = 'wizardStep'; // where to pick up after closing the browser

export async function wizardPage(c, { refreshStatus, onDone }) {
  let w = await api('GET', '/wizard');
  let step = Math.min(Number(localStorage.getItem(SAVED) ?? -1), STEPS.length - 1);
  if (!Number.isInteger(step) || (step > 0 && !(w.extensions || []).length)) step = -1;
  // Coming back from Telnyx's own sign-in page: go straight to the number step.
  const txBack = takeSignInResult('#/welcome');
  if (txBack && (w.extensions || []).length) step = 2;
  let company = txBack ? 'telnyx' : null; // who the phone company is
  const root = h('div', { class: 'wizard' });
  c.append(root);

  const go = async (n) => {
    step = n;
    localStorage.setItem(SAVED, String(n));
    w = await api('GET', '/wizard');
    await draw();
    window.scrollTo(0, 0);
  };
  const next = () => go(step + 1);
  const leave = async () => {
    localStorage.removeItem(SAVED);
    try { await api('POST', '/wizard/done'); } catch (ex) { toast(ex.message, true); return; }
    onDone();
    location.hash = '#/dashboard';
  };

  function shell(title, lede, body, actions) {
    clear(root);
    root.append(h('ol', { class: 'wiz-steps', 'aria-label': 'Setup steps' }, STEPS.map(([, label, ic], i) =>
      h('li', { class: i < step ? 'done' : i === step ? 'now' : '', 'aria-current': i === step ? 'step' : undefined },
        h('span', { class: 'dot' }, i < step ? icon('check') : icon(ic)), h('span', { class: 'lbl' }, label)))));
    root.append(h('div', { class: 'card wiz-card' }, h('h1', {}, title), lede ? h('p', { class: 'lede' }, lede) : null, body,
      h('div', { class: 'wiz-actions' },
        step > 0 ? h('button', { class: 'btn plain', type: 'button', onclick: () => go(step - 1) }, 'Back') : null,
        h('span', { class: 'spacer' }), actions)));
    root.append(h('p', { class: 'center' }, h('button', { class: 'btn plain small', type: 'button', id: 'wiz-leave', onclick: leave }, 'Finish later')));
  }
  const skip = (label) => h('button', { class: 'btn', type: 'button', onclick: next }, label);
  const primary = (label, fn) => h('button', { class: 'btn primary', type: 'button', onclick: (e) => busy(e.currentTarget, async () => {
    try { if (await fn() !== false) await next(); } catch (ex) { toast(ex.message, true); }
  }) }, label);
  const draw = () => (step < 0 ? welcome() : [people, phones, line, finish][step]());

  function welcome() {
    clear(root);
    root.append(h('div', { class: 'card wiz-card wiz-welcome' }, h('h1', {}, 'Let’s get your phones ringing'),
      h('p', { class: 'lede' }, 'Starting fresh takes about five minutes, and you can skip anything and come back.'),
      h('button', { class: 'btn primary big wide wiz-choice', type: 'button', id: 'wiz-start', onclick: (e) => busy(e.currentTarget, async () => {
        try {
          const guess = w.pbx_host || w.suggested;
          if (!w.saved_address && guess) await api('POST', '/wizard/address', { pbx_host: guess });
          await go(0);
        } catch (ex) { toast(ex.message, true); }
      }) }, h('b', {}, 'Start fresh'), h('span', { class: 'small-text' }, 'Add people, phones and your number')),
      h('button', { class: 'btn big wide wiz-choice mt-xs', type: 'button', id: 'wiz-move', onclick: (e) => busy(e.currentTarget, async () => {
        try {
          await api('POST', '/move', { action: 'start' });
          localStorage.removeItem(SAVED);
          await api('POST', '/wizard/done');
          onDone();
          location.hash = '#/move';
        } catch (ex) { toast(ex.message, true); }
      }) }, h('b', {}, 'Move from FreePBX'), h('span', { class: 'small-text' }, 'Bring your setup with you')),
      h('button', { class: 'btn plain wide mt-xs', type: 'button', id: 'wiz-leave', onclick: leave }, 'I’ll look around first')));
  }

  function people() {
    const rows = h('div', { class: 'people-rows', id: 'wiz-people' });
    let n = Number(w.next_number) || 100;
    const used = new Set((w.extensions || []).map((e) => e.number));
    const examples = ['Your name', 'Kitchen', 'Office', 'Bedroom'];
    const addRow = () => {
      while (used.has(String(n))) n++;
      const num = String(n++);
      used.add(num);
      const f = form([
        { key: 'name', label: 'Person or room', placeholder: examples[rows.children.length] || 'Name', half: true },
        { key: 'number', label: 'Number to dial', half: true },
      ], { number: num });
      rows.append(h('div', { class: 'person-row' }, f.el));
      rows.lastChild.values = f.values;
      rows.lastChild.querySelector('input').focus({ preventScroll: true });
    };
    const existing = (w.extensions || []).length ? h('div', { class: 'note mb' }, h('b', {}, 'Already added: '),
      w.extensions.map((e) => `${e.name} (${e.number})`).join(', ')) : null;
    shell('Who should have a phone?', 'Add each person or room. Anyone in the house can call them by dialing the short number. Voicemail is included.',
      [existing, rows, h('button', { class: 'btn small', type: 'button', id: 'wiz-add-person', onclick: addRow }, icon('plus'), 'Add another')],
      [w.extensions?.length ? skip('Nobody else') : null, primary('Continue', async () => {
        const list = [...rows.children].map((r) => r.values()).filter((p) => p.name.trim());
        if (!list.length) {
          if (w.extensions?.length) return true;
          throw new Error('Add at least one person or room');
        }
        await api('POST', '/wizard/people', { people: list.map((p) => ({ ...p, email: '' })) });
      })]);
    addRow();
  }

  // "Phones will connect to 192.168.1.10 · Change"
  function addressLine() {
    const box = h('div', { class: 'wiz-addr' });
    const closed = () => clear(box).append(h('span', { class: 'muted' }, 'Phones will connect to this box at '), h('b', { id: 'wiz-addr' }, w.pbx_host || 'an address you choose'), ' ',
      h('button', { class: 'btn plain small', type: 'button', id: 'wiz-addr-change', onclick: open }, 'Change'));
    const open = () => {
      const input = h('input', { type: 'text', id: 'wiz-other', value: w.pbx_host || '', 'aria-label': 'Address of this box', list: 'wiz-addrs' });
      const save = h('button', { class: 'btn primary', type: 'submit' }, 'Save');
      clear(box).append(h('form', { class: 'row', onsubmit: (e) => { e.preventDefault(); busy(save, async () => {
        try { w.pbx_host = (await api('POST', '/wizard/address', { pbx_host: input.value.trim() })).pbx_host; closed(); } catch (ex) { toast(ex.message, true); }
      }); } }, input, h('datalist', { id: 'wiz-addrs' }, (w.addresses || []).map((a) => h('option', { value: a.ip }, a.interface))), save),
      h('p', { class: 'hint muted small-text' }, 'This box’s address on your home network. Ask your router to always give it the same one (a “DHCP reservation”).'));
      input.focus();
    };
    closed();
    return box;
  }

  async function phones() {
    const [found, prov] = await Promise.all([api('GET', '/discovery'), api('GET', '/provisioning').catch(() => null)]);
    const exts = w.extensions || [];
    const addr = (w.addresses || []).find((a) => a.ip === w.pbx_host) || (w.addresses || [])[0];
    const cidr = h('input', { type: 'text', id: 'wiz-cidr', value: addr?.cidr || '', placeholder: '192.168.1.0/24', 'aria-label': 'Network to search' });
    let added = w.phones || 0;
    let searched = false;
    const list = h('div', { id: 'wiz-found' });
    const count = h('p', { class: 'note ok', id: 'wiz-count' });
    const nextBtn = h('button', { class: 'btn', type: 'button', onclick: next });
    const tally = () => {
      count.hidden = !added;
      count.textContent = `${added} phone${added === 1 ? '' : 's'} added. ${added === 1 ? 'It sets itself' : 'They set themselves'} up after a restart (unplug and plug back in).`;
      nextBtn.textContent = added ? 'Continue' : 'No desk phones';
      nextBtn.className = 'btn' + (added ? ' primary' : '');
    };
    const drawFound = (items) => {
      clear(list);
      for (const d of items || []) {
        const card = setupCard(d, {
          people: () => exts.map((e) => [e.id, e.name]),
          onDone: async () => { added++; tally(); },
          adoptLater: (x) => busy(card.querySelector('#setup-later-' + x.id), async () => {
            const who = card.querySelector('select').value;
            try {
              await api('POST', `/discovery/${x.id}/adopt`, { name: '', mac: '', vendor: x.vendor, extension_id: who || 'new' });
              added++; tally();
              drawFound(await api('GET', '/discovery'));
            } catch (ex) { toast(ex.message, true); }
          }),
        });
        list.append(h('div', { class: 'found-row' }, card));
      }
      if (!list.children.length && searched && !added) list.append(h('p', { class: 'muted' }, 'No phones answered. Check they’re plugged into the same network, or see below.'));
    };
    const scanBtn = h('button', { class: 'btn primary big', type: 'button', id: 'wiz-scan', onclick: () => busy(scanBtn, async () => {
      try { await api('POST', '/discovery/scan', { cidr: cidr.value.trim() }); searched = true; drawFound(await api('GET', '/discovery')); } catch (ex) { toast(ex.message, true); }
    }) }, icon('radar'), 'Look for phones');
    drawFound(found);
    tally();
    portsNote().then((t) => { const el = document.getElementById('wiz-ports'); if (el) el.textContent = t; });
    shell('Find your desk phones', 'Plug your phones in, then press the button. Say whose each one is and SipDeck sets it up.', [
      h('div', { class: 'mb' }, scanBtn), list, count, addressLine(),
      drawer('Phone not showing up?', null,
        h('div', { class: 'field' }, h('label', { for: 'wiz-cidr' }, 'Network to search'), cidr, h('div', { class: 'hint' }, 'Filled in for you. Change it if your phones are on a different network.')),
        h('p', { class: 'muted small-text', id: 'wiz-ports' }), 
        prov ? [h('p', {}, 'Or open the phone’s own web page, find “Auto Provision”, paste this address as the server, and restart the phone:'),
          (() => { const pu = provURL(prov, 'mono wrap'); return h('div', {}, pu.code, h('div', { class: 'row mt-xs' }, pu.show, pu.copy)); })()] : null),
    ], [nextBtn]);
  }

  function line() {
    if (w.trunks) {
      shell('Your phone number', 'You already have a phone line connected. You can change it any time under Connections.', null, h('button', { class: 'btn primary', type: 'button', onclick: next }, 'Continue'));
      return;
    }
    const exts = w.extensions || [];
    const picks = h('div', { class: 'pickchips', id: 'wiz-ring' }, exts.map((e, i) => h('label', { class: 'pickchip' },
      h('input', { type: 'checkbox', value: e.id, checked: i < 6 }), e.name)));
    const ring = () => [...picks.querySelectorAll('input:checked')].map((x) => x.value);
    const panel = h('div', { class: 'wiz-company', id: 'wiz-company' });
    const actions = h('span', { class: 'row' });
    const radio = (id, value, label) => h('label', { class: 'pickchip' },
      h('input', { type: 'radio', name: 'company', id, value, checked: company === value, onchange: () => { company = value; drawPanel(); } }), label);
    const connect = (label, fn) => h('button', { class: 'btn primary', type: 'button', id: 'wiz-connect', onclick: (e) => busy(e.currentTarget, async () => {
      try {
        if (!ring().length) { toast('Pick at least one person to ring for incoming calls', true); return; }
        await fn(); next();
      } catch (ex) { toast(ex.message, true); }
    }) }, label);

    // What happens to calls, and the 911 advice that fits the choice.
    const callout = h('div', { id: 'wiz-callout' });
    function drawCallout() {
      clear(callout);
      if (company !== 'telnyx' && company !== 'other') return; // no line, so nothing to promise
      callout.append(
        h('div', { class: 'inout mt' },
          h('div', {}, h('h3', {}, icon('phone'), 'When someone calls you'), h('p', { class: 'muted small-text' }, 'These ring together, then voicemail answers:'), picks),
          h('div', {}, h('h3', {}, icon('forward'), 'When you call out'), h('p', { class: 'muted small-text' }, 'Just dial. US and Canada numbers and 911 work from every phone you added here.'))),
        h('div', { class: 'note warn mt' }, h('b', {}, 'Before relying on 911: '),
          company === 'telnyx' ? 'set your home address for this number in the Telnyx portal, so help knows where to go.'
            : 'set your home address for this number with your phone company, so help knows where to go.'));
    }

    async function drawPanel() {
      clear(panel); clear(actions); drawCallout();
      if (company === 'telnyx') {
        const f = form([
          { key: 'caller_id', label: 'Your phone number', placeholder: '+15551234567', hint: 'People you call see this number.' },
          { key: 'username', label: 'Telnyx user name', half: true },
          { key: 'secret', label: 'Telnyx password', type: 'secret', half: true },
        ]);
        await telnyxFlow(panel, { ret: 'wizard', ring, initial: txBackOnce(), done: () => {
          w.trunks = 1;
          clear(actions); actions.append(h('button', { class: 'btn primary', type: 'button', id: 'wiz-line-next', onclick: next }, 'Continue'));
        } });
        panel.append(drawer('Type the settings in myself', null, f.el,
          h('ol', { class: 'wiz-list' },
            h('li', {}, 'In the Telnyx portal, open Voice → SIP Trunking and create a connection.'), h('li', {}, 'Choose “Credentials” as the sign-in type. Its user name and password go above.'),
            h('li', {}, 'Open Numbers → My Numbers and assign your number to that connection.')),
          h('div', { class: 'mt-xs' }, connect('Connect', () => api('POST', '/wizard/line', { ...f.values(), ring: ring() })))));
      } else if (company === 'other') {
        const f = form([
          { key: 'host', label: 'Server address', placeholder: 'sip.example.invalid', hint: 'Your phone company gives you this, with the user name and password.' },
          { key: 'port', label: 'Port', type: 'number', half: true },
          { key: 'caller_id', label: 'Your phone number', placeholder: '+15551234567', half: true },
          { key: 'username', label: 'User name', half: true },
          { key: 'secret', label: 'Password', type: 'secret', half: true },
        ], { port: 5060 });
        panel.append(f.el);
        actions.append(connect('Connect', () => api('POST', '/wizard/line', { ...f.values(), kind: 'generic', port: Number(f.values().port) || 5060, ring: ring() })));
      } else if (company === 'none') {
        panel.append(h('div', { class: 'note warn', id: 'wiz-no-line' }, 'Phones in the house can still call each other. 911 won’t work until a phone line is connected.'));
        actions.append(h('button', { class: 'btn primary', type: 'button', id: 'wiz-skip-line', onclick: next }, 'Continue'));
      }
    }
    let txFirst = txBack;
    function txBackOnce() { const r = txFirst; txFirst = null; return r; }

    shell('Connect your phone number', 'This one connection (a “trunk”) carries calls both ways: people calling you, and you calling out.', [
      h('h3', {}, 'Who is your phone company?'),
      h('div', { class: 'pickchips mb', role: 'radiogroup' }, radio('wiz-co-telnyx', 'telnyx', 'Telnyx'), radio('wiz-co-other', 'other', 'Another company'), radio('wiz-co-none', 'none', 'I don’t have one yet')),
      panel,
      callout,
    ], actions);
    drawPanel();
  }

  function finish() {
    const row = (ok, t, sub, at) => h('li', { class: ok ? 'ok' : '' }, h('span', { class: 'tick' }, ok ? icon('check') : null), h('div', { class: 'grow' }, h('b', {}, t), h('div', { class: 'muted small-text' }, sub)),
      ok ? null : h('button', { class: 'btn small', type: 'button', onclick: () => go(at) }, 'Add'));
    const n = (w.extensions || []).length;
    const apply = h('button', { class: 'btn primary', type: 'button', id: 'wiz-apply', onclick: () => busy(apply, async () => {
      let note = null;
      try { const r = await api('POST', '/apply'); if (r.warning) note = h('div', { class: 'note warn mb' }, r.warning); } catch (ex) { note = h('div', { class: 'note bad mb' }, ex.message); }
      refreshStatus();
      ready(note);
    }) }, 'Turn it on');
    shell('Ready to turn it on', null, h('ul', { class: 'wiz-summary' },
      row(n > 0, n ? `${n} ${n === 1 ? 'person or room' : 'people and rooms'}` : 'No people or rooms yet', (w.extensions || []).map((e) => `${e.name} ${e.number}`).join(' · ') || 'Needed before a phone can ring', 0),
      row(w.phones > 0, w.phones ? `${w.phones} desk phone${w.phones === 1 ? '' : 's'}` : 'No desk phones yet', w.phones ? 'Restart them after this step' : 'You can also use an iPhone app, under People', 1),
      row(w.trunks > 0, w.trunks ? 'Phone number connected' : 'No phone number yet', w.trunks ? 'Calls in and out' : 'Phones in the house can still call each other', 2)), apply);
  }

  // After turning it on: a short "where things are", then out of the way.
  function ready(note) {
    clear(root);
    const link = (ic, t, sub, r) => h('a', { class: 'group-row link', href: '#/' + r, onclick: (e) => { e.preventDefault(); leave().then(() => { location.hash = '#/' + r; }); } },
      tile(ic), h('div', { class: 'gt' }, h('div', { class: 't' }, t), h('div', { class: 'muted small-text' }, sub)), h('span', { class: 'go' }, icon('chevron')));
    root.append(h('div', { class: 'card wiz-card', id: 'wiz-result' }, h('h1', {}, note ? 'Saved, with one thing to check' : 'You’re all set'), note,
      h('p', { class: 'lede' }, (w.extensions || []).length > 1 ? `Try it: pick up one phone and dial ${w.extensions[1].number} for ${w.extensions[1].name}.` : 'Here’s where to find things.'),
      h('div', { class: 'group flat' },
        link('tree', 'Where calls go', 'Who rings when someone calls, and how calls go out', 'flow'),
        link('sliders', 'Phone settings', 'Ring tones, volume, screens and pictures', 'phonesettings'),
        link('person', 'People & rooms', 'Add someone, or put SipDeck on an iPhone', 'extensions'),
        link('lock', 'Stop the browser warning', 'Trust SipDeck on your phone and computer', 'security')),
      h('button', { class: 'btn primary big wide mt', type: 'button', id: 'wiz-done', onclick: leave }, 'Go to the overview')));
    window.scrollTo(0, 0);
  }

  await draw();
}
