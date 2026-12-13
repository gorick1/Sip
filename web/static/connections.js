// Connections page, the internet tunnel card: one safe way in from the
// internet (a Cloudflare Tunnel, made by signing in to Cloudflare or set up
// with a pasted token). Optional.
import { h, api, attempt, busy, modal, form, pill, confirmBox, prettyNumber, toast } from './ui.js';

const STATES = {
  connected: ['Connected', 'ok'],
  starting: ['Connecting', ''],
  not_connected: ['Not connected', 'warn'],
  missing: ['cloudflared isn’t installed', 'warn'],
  off: ['Off', ''],
};

export async function tunnelCard(c) {
  const box = h('div', { id: 'tunnel-card' });
  c.append(h('div', { class: 'section-head mt' }, h('h2', {}, 'Reach from the internet')), box);
  let result = null; // what the last check said
  let polls = 0;

  const draw = (v) => {
    const [label, kind] = STATES[v.status?.state] || STATES.off;
    const body = [];
    if (!v.enabled) {
      body.push(h('p', {}, 'Texts and AI tools need a way in from the internet. SipDeck uses a Cloudflare Tunnel, so no router ports are opened, and only those two things are reachable. Your admin page never is.'),
        h('div', { class: 'row mt' }, h('button', { class: 'btn primary', type: 'button', onclick: signIn }, 'Sign in to Cloudflare'),
          h('button', { class: 'btn', type: 'button', onclick: () => setup(v) }, 'Set it up by hand')),
        h('p', { class: 'muted small-text mt' }, 'You choose one of your domains in Cloudflare, and SipDeck makes the tunnel and its web address for you. Your domain must use Cloudflare for its DNS.'));
    } else {
      const check = h('button', { class: 'btn', type: 'button', onclick: (e) => busy(e.currentTarget, async () => {
        result = await attempt(() => api('POST', '/tunnel/check'));
        draw(await api('GET', '/tunnel'));
      }) }, 'Check it now');
      const off = h('button', { class: 'btn', type: 'button', onclick: (e) => busy(e.currentTarget, async () => {
        await attempt(() => api('PUT', '/tunnel', { enabled: false, token: v.token, hostname: v.hostname }), 'Turned off');
        result = null;
        polls = 0;
        draw(await api('GET', '/tunnel'));
        document.dispatchEvent(new CustomEvent('tunnel-changed'));
      }) }, 'Turn off');
      const disconnect = h('button', { class: 'btn danger', type: 'button', onclick: (e) => busy(e.currentTarget, async () => {
        if (!await confirmBox(`Remove ${v.hostname} and its tunnel from your Cloudflare account? Texts and AI tools will stop reaching SipDeck until you set it up again.`, 'Disconnect')) return;
        const r = await attempt(() => api('POST', '/tunnel/cloudflare/disconnect'), 'Disconnected from Cloudflare');
        if (r?.note) toast(r.note, true);
        result = null;
        draw(await api('GET', '/tunnel'));
        document.dispatchEvent(new CustomEvent('tunnel-changed'));
      }) }, 'Disconnect');
      body.push(h('div', { class: 'row' }, pill(label, kind), h('b', { class: 'mono' }, v.hostname || 'No hostname yet')),
        v.signed_in ? h('p', { class: 'muted small-text' }, `Made by SipDeck in your Cloudflare account${v.domain ? ` (${v.domain})` : ''}.`) : null,
        v.status?.detail ? h('p', { class: 'muted small-text' }, v.status.detail) : null,
        h('div', { class: 'row mt' }, check, v.signed_in ? null : h('button', { class: 'btn', type: 'button', onclick: () => setup(v) }, 'Edit'), off, v.signed_in ? disconnect : null),
        result ? h('p', { class: 'small-text mt', id: 'tunnel-check', role: 'status' }, pill(result.ok ? 'Works' : 'Not yet', result.ok ? 'ok' : 'warn'), ' ', result.message) : null);
    }
    box.replaceChildren(h('div', { class: 'card' }, body));
    // Right after saving it takes a few seconds to connect: look again.
    if (v.enabled && v.status?.state === 'starting' && polls++ < 10) {
      setTimeout(async () => { if (box.isConnected) draw(await api('GET', '/tunnel').catch(() => v)); }, 3000);
    }
  };

  const setup = async (v) => {
    const f = form([
      { key: 'token', label: 'Token', type: 'secret', placeholder: 'Paste the tunnel token' },
      { key: 'hostname', label: 'Hostname', placeholder: 'sipdeck.example.com' },
    ], { token: v.token || '', hostname: v.hostname || '' });
    const steps = h('ol', { class: 'steps' },
      h('li', {}, 'In Cloudflare, go to Zero Trust, then Networks, then Tunnels, and create a tunnel.'),
      h('li', {}, `Add a public hostname and point it at ${v.door_url || 'http://localhost:8099'}.`),
      h('li', {}, 'Paste the tunnel token and the hostname here.'));
    const ok = await modal(v.enabled ? 'Edit the internet tunnel' : 'Set up the internet tunnel', h('div', {}, steps, f.el), {
      onSave: () => api('PUT', '/tunnel', { enabled: true, ...f.values() }),
    });
    if (!ok) return;
    polls = 0;
    const saved = await api('GET', '/tunnel');
    result = await attempt(() => api('POST', '/tunnel/check'), null).catch(() => null);
    draw(saved);
    document.dispatchEvent(new CustomEvent('tunnel-changed'));
  };

  // Sign in to Cloudflare, choose a domain there, then name the address:
  // SipDeck makes the tunnel and its DNS name.
  const signIn = async () => {
    // Open the tab now, while this is still the click, so it isn't blocked.
    let win = window.open('', '_blank');
    const status = h('p', { role: 'status' }, 'Starting the Cloudflare sign-in…');
    const link = h('a', { class: 'btn', target: '_blank', rel: 'noopener', hidden: true }, 'Open Cloudflare sign-in');
    const name = h('input', { type: 'text', 'aria-label': 'Web address', placeholder: 'sipdeck.example.com', autocomplete: 'off', spellcheck: 'false' });
    const nameField = h('div', { class: 'field', hidden: true }, h('label', {}, 'Web address for SipDeck'), name,
      h('div', { class: 'hint' }, 'Texts and AI tools reach SipDeck here. Only those two things are reachable; your admin page never is.'));
    let timer = 0, ui = null, stopped = false;
    const poll = async () => {
      if (stopped) return;
      const st = await api('GET', '/tunnel/cloudflare').catch(() => null);
      if (stopped) return;
      if (st?.state === 'ready') {
        status.textContent = st.domain ? `Signed in. SipDeck can use ${st.domain}.` : 'Signed in.';
        link.hidden = true;
        nameField.hidden = false;
        if (!name.value) name.value = st.domain ? `sipdeck.${st.domain}` : '';
        ui.save.disabled = false;
        name.focus();
        return;
      }
      if (st?.state === 'failed') { status.textContent = st.error || 'The Cloudflare sign-in didn’t finish.'; return; }
      timer = setTimeout(poll, 2000);
    };
    const ok = await modal('Sign in to Cloudflare', h('div', {}, status, h('div', { class: 'row' }, link), nameField), {
      saveLabel: 'Make the tunnel',
      init: async (x) => {
        ui = x; x.save.disabled = true;
        try {
          const { url } = await api('POST', '/tunnel/cloudflare/start');
          link.href = url;
          if (win && !win.closed) { win.opener = null; win.location.href = url; } else link.hidden = false;
          link.hidden = false;
          status.textContent = 'In the Cloudflare tab, sign in and choose the domain to use. Then come back here.';
          timer = setTimeout(poll, 2000);
        } catch (e) { win?.close(); status.textContent = e.message; }
      },
      onSave: () => api('POST', '/tunnel/cloudflare/create', { hostname: name.value.trim() }),
    });
    stopped = true; clearTimeout(timer);
    if (!ok) { api('POST', '/tunnel/cloudflare/cancel').catch(() => {}); return; }
    toast(`Tunnel made: ${ok.hostname}`);
    polls = 0;
    draw(ok);
    document.dispatchEvent(new CustomEvent('tunnel-changed'));
    // A new DNS name can take a little while to answer everywhere.
    setTimeout(async () => { if (!box.isConnected) return; result = await api('POST', '/tunnel/check').catch(() => null); draw(await api('GET', '/tunnel').catch(() => ok)); }, 8000);
  };

  draw(await api('GET', '/tunnel'));
}

// Texting: send and get texts on the house numbers, through Telnyx. It needs
// the internet connection above, so the card says so until that is set up.
export async function textingCard(c) {
  const box = h('div', { id: 'texting-card' });
  c.append(h('div', { class: 'section-head mt' }, h('h2', {}, 'Texting')), box);

  const draw = (v) => {
    const body = [];
    if (!v.enabled) {
      body.push(h('p', {}, 'Send and get texts on your house number. Needs the internet connection below.'),
        v.tunnel_ready ? null : h('p', { class: 'muted small-text' }, 'Set up Reach from the internet first.'),
        h('div', { class: 'row mt' }, h('button', { class: 'btn primary', type: 'button', disabled: !v.tunnel_ready, onclick: () => setup(v) }, 'Set up')));
    } else {
      const status = (n) => (v.status || []).find((x) => x.number === n.number);
      body.push(h('div', { class: 'tx-numbers' }, v.numbers.map((n) => {
        const st = status(n);
        return h('div', { class: 'row tx-number' }, h('b', {}, n.name || prettyNumber(n.number)), n.name ? h('span', { class: 'muted mono' }, prettyNumber(n.number)) : null,
          !st ? null : st.error ? [pill('Not checked', 'warn'), h('span', { class: 'muted small-text' }, st.error)]
            : st.can_text ? pill('Can text', 'ok')
              : [pill('Can’t text yet', 'warn'), h('span', { class: 'small-text' }, st.detail), h('a', { href: st.fix_url, target: '_blank', rel: 'noopener noreferrer' }, 'Fix this in Telnyx')]);
      })),
      h('div', { class: 'row mt' }, h('button', { class: 'btn', type: 'button', onclick: () => setup(v) }, 'Edit'),
        h('button', { class: 'btn danger', type: 'button', onclick: removeKey }, 'Remove key')));
    }
    box.replaceChildren(h('div', { class: 'card' }, body));
  };
  const load = async () => draw(await api('GET', '/texting'));

  const removeKey = async () => {
    if (!(await confirmBox('Remove the Telnyx key? Texting turns off until you add a key again.', 'Remove key'))) return;
    await attempt(() => api('DELETE', '/texting/key'), 'Key removed');
    await load();
  };

  const setup = async (v) => {
    const people = await api('GET', '/extensions');
    const numbers = v.numbers.length ? v.numbers : [{ number: '', name: '', forward: [] }];
    const f = form([
      { key: 'api_key', label: 'Telnyx API key', type: 'secret', placeholder: 'Paste the key' },
      { key: 'public_key', label: 'Telnyx public key', placeholder: 'Paste the public key', hint: 'In Telnyx, under Keys & credentials, Public key.' },
      { key: 'numbers', label: 'Numbers', type: 'custom', render: (value) => numbersField(value, people) },
    ], { api_key: v.api_key || '', public_key: v.public_key || '', numbers });
    const hook = v.webhook_url ? h('div', { class: 'field' }, h('label', { for: 'tx-webhook' }, 'Webhook address'),
      h('div', { class: 'secret' }, h('input', { type: 'text', id: 'tx-webhook', readonly: true, value: v.webhook_url, class: 'mono' }),
        h('button', { class: 'btn small', type: 'button', onclick: async (e) => {
          try { await navigator.clipboard.writeText(v.webhook_url); toast('Copied'); } catch { e.currentTarget.parentNode.querySelector('input').select(); toast('Press Copy on your keyboard to copy it'); }
        } }, 'Copy')),
      h('div', { class: 'hint' }, 'Paste this into your Telnyx messaging profile, as the webhook URL.')) : null;
    const ok = await modal(v.enabled ? 'Edit texting' : 'Set up texting', h('div', {}, f.el, hook), {
      onSave: () => api('PUT', '/texting', { enabled: true, ...f.values() }),
    });
    if (!ok) return;
    await load();
  };

  document.addEventListener('tunnel-changed', function again() {
    if (!box.isConnected) { document.removeEventListener('tunnel-changed', again); return; }
    load().catch(() => {});
  });
  await load();
}

// The numbers, each with a name and who gets its incoming texts forwarded.
function numbersField(value, people) {
  const rows = h('div', { class: 'tx-rows' });
  const get = [];
  const addRow = (n) => {
    const num = h('input', { type: 'text', 'aria-label': 'Number', placeholder: '(555) 555-0100', value: n.number ? prettyNumber(n.number) : '' });
    const name = h('input', { type: 'text', 'aria-label': 'Name', placeholder: 'Home', value: n.name || '' });
    const ticks = people.map((p) => {
      const can = !!p.cell && !!p.texts_agreed;
      const c = h('input', { type: 'checkbox', checked: can && (n.forward || []).includes(p.id), disabled: !can });
      return [p.id, c, h('label', { class: 'check' + (can ? '' : ' off') }, c, p.name, can ? null : h('span', { class: 'muted small-text' }, 'Needs a cell number and agreement'))];
    });
    const row = h('div', { class: 'tx-row' },
      h('div', { class: 'two' }, h('div', { class: 'field' }, h('label', {}, 'Number'), num), h('div', { class: 'field' }, h('label', {}, 'Name'), name)),
      h('div', { class: 'field' }, h('label', {}, 'Forward texts to'),
        ticks.length ? h('div', { class: 'checks' }, ticks.map((t) => t[2])) : h('div', { class: 'muted' }, 'Nobody is saved yet.')));
    const entry = { row, read: () => ({ number: num.value.trim(), name: name.value.trim(), forward: ticks.filter((t) => t[1].checked).map((t) => t[0]) }) };
    get.push(entry);
    rows.append(row);
  };
  (value.length ? value : [{}]).forEach(addRow);
  const el = h('div', { class: 'field' }, h('label', {}, 'Numbers'), rows,
    h('button', { class: 'btn small', type: 'button', onclick: () => addRow({}) }, 'Add another number'),
    h('div', { class: 'hint' }, 'Texts to these numbers show in Messages. Forwarding is off until you choose people.'));
  return { el, get: () => get.map((g) => g.read()).filter((n) => n.number) };
}
