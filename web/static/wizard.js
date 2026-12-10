// Guided setup: address → trust → people → phones → outside line → apply.
import { h, clear, api, toast, icon, tile, form, busy, pill, provURL } from './ui.js';

const VENDORS = { yealink: 'Yealink', grandstream: 'Grandstream', poly: 'Poly', generic: 'SIP device' };

const STEPS = [
  ['address', 'Address', 'route'],
  ['trust', 'Secure', 'lock'],
  ['people', 'People', 'person'],
  ['phones', 'Phones', 'phone'],
  ['line', 'Outside line', 'cloud'],
  ['finish', 'Finish', 'check'],
];

export async function wizardPage(c, { refreshStatus }) {
  let step = -1; // the welcome screen
  let w = await api('GET', '/wizard');
  const root = h('div', { class: 'wizard' });
  c.append(root);

  const go = async (n) => {
    step = n;
    w = await api('GET', '/wizard');
    draw();
    window.scrollTo(0, 0);
  };
  const next = () => go(step + 1);

  function shell(title, lede, body, actions) {
    clear(root);
    root.append(h('ol', { class: 'wiz-steps', 'aria-label': 'Setup steps' }, STEPS.map(([, label, ic], i) =>
      h('li', { class: i < step ? 'done' : i === step ? 'now' : '' , 'aria-current': i === step ? 'step' : undefined },
        h('span', { class: 'dot' }, i < step ? icon('check') : icon(ic)), h('span', { class: 'lbl' }, label)))));
    root.append(h('div', { class: 'card wiz-card' },
      h('div', { class: 'wiz-count muted small-text' }, `Step ${step + 1} of ${STEPS.length}`),
      h('h1', {}, title), lede ? h('p', { class: 'lede' }, lede) : null, body,
      h('div', { class: 'wiz-actions' },
        step > 0 ? h('button', { class: 'btn plain', type: 'button', onclick: () => go(step - 1) }, 'Back') : null,
        h('span', { class: 'spacer' }), actions)));
  }
  const skip = (label = 'Skip for now') => h('button', { class: 'btn', type: 'button', onclick: next }, label);
  const primary = (label, fn) => h('button', { class: 'btn primary', type: 'button', onclick: (e) => busy(e.currentTarget, async () => {
    try { if (await fn() !== false) await next(); } catch (ex) { toast(ex.message, true); }
  }) }, label);

  const draw = () => [welcome, address, trust, people, phones, line, finish][step + 1]();

  function welcome() {
    clear(root);
    root.append(h('div', { class: 'card wiz-card wiz-welcome' }, tile('phone', 'blue', true),
      h('h1', {}, 'Let’s get your phones ringing'),
      h('p', { class: 'lede' }, 'Six short steps: the address phones use, a secure connection, the people in your house, your desk phones, and your phone number. About five minutes, and you can skip anything.'),
      h('div', { class: 'row mt' }, h('button', { class: 'btn primary', type: 'button', id: 'wiz-start', onclick: () => go(0) }, 'Start'),
        h('a', { class: 'btn plain', href: '#/dashboard', onclick: () => localStorage.setItem('wizardDone', '1') }, 'I’ll set it up myself'))));
  }

  function address() {
    const opts = w.addresses || [];
    const current = w.saved_address || w.pbx_host || opts[0]?.ip || '';
    let chosen = current;
    const other = h('input', { type: 'text', id: 'wiz-other', placeholder: 'e.g. pbx.lan or 192.168.1.10', value: opts.some((o) => o.ip === current) ? '' : current,
      oninput: () => { chosen = other.value.trim(); for (const r of list.querySelectorAll('input[type=radio]')) r.checked = r.value === 'other'; } });
    const list = h('div', { class: 'choice-list' },
      opts.map((o) => h('label', { class: 'choice' }, h('input', { type: 'radio', name: 'addr', value: o.ip, checked: o.ip === current, onchange: () => { chosen = o.ip; } }),
        h('div', {}, h('b', {}, o.ip), h('div', { class: 'muted small-text' }, `${o.interface} · network ${o.cidr}`)))),
      h('label', { class: 'choice' }, h('input', { type: 'radio', name: 'addr', value: 'other', checked: !opts.some((o) => o.ip === current), onchange: () => { chosen = other.value.trim(); other.focus(); } }),
        h('div', { class: 'grow' }, h('b', {}, 'Another name or address'), other)));
    shell('Where do phones find SipDeck?', 'Pick this box’s address on your home network. Phones register here, and the secure certificate is made for it. A fixed address (a DHCP reservation in your router) works best.',
      list, primary('Continue', async () => { await api('POST', '/wizard/address', { pbx_host: chosen }); }));
  }

  async function trust() {
    const t = await api('GET', '/tls').catch(() => null);
    if (!t || t.mode !== 'local') {
      shell('Secure connection', t?.mode === 'custom' ? 'SipDeck is using your own certificate. Nothing to do here.' : 'SipDeck is behind your own HTTPS proxy. Nothing to do here.', null, h('button', { class: 'btn primary', type: 'button', onclick: next }, 'Continue'));
      return;
    }
    const body = h('div', { class: 'tls-grid' },
      h('div', {},
        h('p', {}, 'Trust SipDeck once on each phone and computer you use and the browser warning goes away. It can only vouch for addresses on your home network.'),
        h('ol', { class: 'wiz-list' },
          h('li', {}, 'iPhone: scan the code with the Camera, install the profile, then turn it on in Settings → General → About → Certificate Trust Settings.'),
          h('li', {}, 'Computer: download the certificate and open it (Mac: set it to Always Trust).')),
        h('div', { class: 'row mt' }, h('a', { class: 'btn', href: '/api/tls/ca.crt', download: 'sipdeck-ca.crt' }, icon('lock'), 'Download certificate')),
        h('p', { class: 'muted small-text' }, 'Fingerprint ', h('code', { class: 'fp' }, t.info.ca_fingerprint))),
      t.profile_qr ? h('div', { class: 'tls-qr' }, h('img', { src: t.profile_qr, alt: 'Code for the iPhone profile', width: 150, height: 150 }),
        h('div', { class: 'muted small-text' }, 'Scan with an iPhone camera')) : null);
    shell('Make the connection secure', null, body, [skip(), ' ', h('button', { class: 'btn primary', type: 'button', onclick: next }, 'Done')]);
  }

  function people() {
    const rows = h('div', { class: 'people-rows', id: 'wiz-people' });
    let n = Number(w.next_number) || 100;
    const used = new Set((w.extensions || []).map((e) => e.number));
    const addRow = () => {
      while (used.has(String(n))) n++;
      const num = String(n++);
      used.add(num);
      const f = form([
        { key: 'name', label: 'Name', placeholder: rows.children.length ? 'Kitchen' : 'Your name', half: true },
        { key: 'number', label: 'Extension', placeholder: num, half: true, inputmode: 'numeric' },
        { key: 'email', label: 'E-mail for voicemail', placeholder: 'optional' },
      ], { number: num });
      rows.append(h('div', { class: 'person-row' }, f.el));
      rows.lastChild.values = f.values;
    };
    addRow();
    const existing = (w.extensions || []).length ? h('div', { class: 'note mb' }, h('b', {}, 'Already set up: '),
      w.extensions.map((e) => `${e.number} ${e.name}`).join(' · ')) : null;
    shell('Who’s in the house?', 'Each person or room gets an extension number with voicemail. You can add more, rename them and set passwords later under Extensions.',
      [existing, rows, h('button', { class: 'btn small mt', type: 'button', id: 'wiz-add-person', onclick: addRow }, icon('plus'), 'Add another')],
      [w.extensions?.length ? skip('Skip') : null, ' ', primary('Continue', async () => {
        const list = [...rows.children].map((r) => r.values()).filter((p) => p.name.trim());
        if (!list.length) {
          if (w.extensions?.length) return true;
          throw new Error('Add at least one name, or press Skip');
        }
        const r = await api('POST', '/wizard/people', { people: list });
        toast(`Added ${r.made.map((m) => m.number).join(', ')}`);
      })]);
  }

  async function phones() {
    const [found, prov] = await Promise.all([api('GET', '/discovery'), api('GET', '/provisioning').catch(() => null)]);
    const exts = w.extensions || [];
    const addr = (w.addresses || []).find((a) => a.ip === w.pbx_host) || (w.addresses || [])[0];
    const cidr = h('input', { type: 'text', id: 'wiz-cidr', value: addr?.cidr || '', placeholder: '192.168.1.0/24' });
    const list = h('div', { id: 'wiz-found' });
    const drawFound = (items) => {
      items = items || [];
      clear(list);
      if (!items.length) { list.append(h('p', { class: 'muted' }, 'No phones found yet.')); return; }
      for (const d of items) {
        const sel = h('select', { 'aria-label': 'Extension for ' + d.ip }, exts.map((e) => h('option', { value: e.id }, `${e.number} ${e.name}`)), h('option', { value: 'new' }, 'A new extension'));
        list.append(h('div', { class: 'found-row' },
          h('div', { class: 'grow' }, h('b', {}, `${VENDORS[d.vendor] || d.vendor} ${d.model || ''}`), h('div', { class: 'muted small-text mono' }, `${d.ip} · ${d.mac || 'MAC unknown'}`)),
          sel, h('button', { class: 'btn small primary', type: 'button', onclick: (e) => busy(e.currentTarget, async () => {
            try {
              await api('POST', `/discovery/${d.id}/adopt`, { name: '', mac: '', vendor: d.vendor, extension_id: sel.value });
              toast('Adopted');
              drawFound(await api('GET', '/discovery'));
              adopted.textContent = String(Number(adopted.textContent) + 1);
              nextBtn.textContent = 'Continue';
            } catch (ex) { toast(ex.message, true); }
          }) }, 'Adopt')));
      }
    };
    drawFound(found);
    const adopted = h('b', {}, String(w.phones || 0));
    const nextBtn = h('button', { class: 'btn primary', type: 'button', onclick: next }, w.phones ? 'Continue' : 'Skip for now');
    const scanBtn = h('button', { class: 'btn', type: 'submit' }, icon('radar'), 'Scan');
    const body = [
      h('form', { class: 'row', onsubmit: (e) => { e.preventDefault(); busy(scanBtn, async () => {
        try { const r = await api('POST', '/discovery/scan', { cidr: cidr.value.trim() }); toast(`${r.found} SIP device(s) answered`); drawFound(await api('GET', '/discovery')); } catch (ex) { toast(ex.message, true); }
      }); } }, cidr, scanBtn),
      list,
      h('p', { class: 'muted small-text' }, 'Adopted so far: ', adopted),
      prov ? h('details', { class: 'mt' }, h('summary', {}, 'Phones not showing up?'),
        h('p', { class: 'muted' }, 'Set this as the provisioning server in your router’s DHCP options (option 66), or type it into the phone’s web page under Auto Provision, then reboot the phone:'),
        (() => { const pu = provURL(prov, 'mono wrap'); return h('div', {}, pu.code, h('div', { class: 'row mt' }, pu.show, pu.copy)); })()) : null,
    ];
    shell('Find your desk phones', 'Plug the phones in, then scan your network. Adopt each one and pick whose extension it is; it sets itself up on the next reboot.', body,
      [nextBtn]);
  }

  function line() {
    if (w.trunks) {
      shell('Outside line', 'You already have a phone line connected. Edit it any time under Trunks.', null, h('button', { class: 'btn primary', type: 'button', onclick: next }, 'Continue'));
      return;
    }
    const exts = w.extensions || [];
    const f = form([
      { section: 'Telnyx SIP connection', hint: 'In the Telnyx portal create a SIP connection with “Credentials” authentication, assign your number to it, and copy its user name and password here.' },
      { key: 'username', label: 'User name', half: true, autocomplete: 'off' },
      { key: 'secret', label: 'Password', type: 'secret', half: true },
      { key: 'caller_id', label: 'Your phone number', placeholder: '+15551234567', hint: 'Shown to people you call.' },
    ]);
    const picks = h('div', { class: 'choice-list', id: 'wiz-ring' }, exts.map((e, i) => h('label', { class: 'choice' },
      h('input', { type: 'checkbox', value: e.id, checked: i < 6 }), h('div', {}, h('b', {}, e.number), ' ', e.name))));
    shell('Connect your phone number', 'Calls to your number ring the extensions you pick, then go to the first one’s voicemail. Calls out work for US & Canada numbers and 911.',
      [f.el, h('h3', { class: 'mt' }, 'Ring these when someone calls'), exts.length ? picks : h('p', { class: 'muted' }, 'Add people first.'),
        h('div', { class: 'note warn mt' }, h('b', {}, '911: '), 'set your home’s emergency address on the number in the Telnyx portal, so responders know where you are.')],
      [skip('No phone number yet'), ' ', primary('Connect', async () => {
        const ring = [...picks.querySelectorAll('input:checked')].map((x) => x.value);
        await api('POST', '/wizard/line', { ...f.values(), ring });
      })]);
  }

  function finish() {
    const out = h('div', { id: 'wiz-result' });
    const apply = h('button', { class: 'btn primary', type: 'button', id: 'wiz-apply', onclick: (e) => busy(e.currentTarget, async () => {
      try {
        const r = await api('POST', '/apply');
        clear(out).append(h('div', { class: 'note ' + (r.warning ? 'warn' : 'ok') }, r.warning || 'Everything is live.'));
        localStorage.setItem('wizardDone', '1');
        refreshStatus();
        apply.replaceWith(h('a', { class: 'btn primary', href: '#/dashboard', id: 'wiz-done' }, 'Go to the overview'));
      } catch (ex) { clear(out).append(h('div', { class: 'note bad' }, ex.message)); }
    }) }, 'Apply and finish');
    const summary = h('ul', { class: 'wiz-summary' },
      h('li', {}, 'Address: ', h('b', {}, w.pbx_host || 'not set')),
      h('li', {}, 'Extensions: ', h('b', {}, String((w.extensions || []).length))),
      h('li', {}, 'Desk phones: ', h('b', {}, String(w.phones || 0))),
      h('li', {}, 'Outside line: ', w.trunks ? pill('Connected', 'ok') : pill('Not yet')));
    shell('All set', 'Apply sends everything to Asterisk. Reboot any desk phones you adopted so they pick up their settings.',
      [summary, out, h('p', { class: 'muted small-text mt' }, 'Next ideas: Health alerts to your phone, a call menu under Call flow, doorbells, and nightly backups.')], apply);
  }

  draw();
}
