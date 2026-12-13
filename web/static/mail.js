// Outgoing e-mail (SMTP) for voicemail to e-mail.
import { h, clear, api, attempt, pill, fmtTime, form, busy } from './ui.js';

const quiet = (pr) => pr.catch(() => null);
const SECURITY = [['starttls', 'STARTTLS (port 587)'], ['tls', 'TLS (port 465)'], ['none', 'None — local relay only, no password']];

export async function mailCard(c) {
  const box = h('div', { id: 'mail-card' });
  c.append(h('h2', { class: 'mt' }, 'E-mail'), box);
  const draw = (v) => {
    clear(box);
    const s = v.settings;
    const f = form([
      { key: 'enabled', label: 'E-mail voicemail', type: 'checkbox', hint: 'New messages are sent to the address set for each person, with the transcript and the recording.' },
      { key: 'host', label: 'Mail server', placeholder: 'smtp.example.com', half: true },
      { key: 'port', label: 'Port', type: 'number', min: 1, max: 65535, half: true },
      { key: 'security', label: 'Security', type: 'select', options: SECURITY, half: true },
      { key: 'from', label: 'Send from', placeholder: 'pbx@example.com', half: true },
      { key: 'username', label: 'User name', placeholder: 'often your e-mail address', half: true },
      { key: 'password', label: 'Password', type: 'secret', placeholder: 'app password', half: true },
      { key: 'attach', label: 'Attach the recording', type: 'checkbox' },
      { key: 'max_attach_mb', label: 'Largest recording to attach (MB)', type: 'number', min: 1, max: 25, half: true },
    ], s);
    // Picking a security mode fills in its usual port.
    const sec = f.el.querySelector('select');
    const port = f.el.querySelector('input[type=number]');
    if (sec && port) sec.addEventListener('change', () => { port.value = { starttls: 587, tls: 465, none: 25 }[sec.value]; });

    const st = v.status || {};
    const status = h('div', { class: 'small-text mt', id: 'mail-status' },
      st.last_sent ? h('div', {}, pill('Sent', 'ok'), ` Last voicemail e-mailed ${fmtTime(st.last_sent)}`) : null,
      st.last_error ? h('div', {}, pill('Failed', 'bad'), ` ${fmtTime(st.last_error_at)}: ${st.last_error}`) : null,
      st.waiting ? h('div', { class: 'muted' }, `${st.waiting} waiting (for a transcript or a retry)`) : null);

    const missing = (v.mailboxes || []).filter((b) => !b.email);
    const boxes = (v.mailboxes || []).length ? h('div', { class: 'small-text mt' },
      h('div', { class: 'muted' }, 'Mailboxes:'),
      h('ul', { class: 'plain' }, v.mailboxes.map((b) => h('li', {}, `${b.number} · ${b.name} → `, b.email ? b.email : h('span', { class: 'muted' }, b.shared ? 'no address (set it under Voicemail)' : 'no address (set it in People & rooms)'))))) : null;

    const to = h('input', { type: 'email', id: 'mail-test-to', placeholder: 'you@example.com', autocomplete: 'email', value: (v.mailboxes || []).find((b) => b.email)?.email || '' });
    const testBtn = h('button', { class: 'btn', type: 'button', onclick: (e) => busy(e.currentTarget, () => quiet(attempt(() => api('POST', '/mail/test', { to: to.value.trim() }), 'Test message sent — check your inbox'))) }, 'Send test');
    const save = h('button', { class: 'btn primary', type: 'button', onclick: (e) => busy(e.currentTarget, async () => {
      const r = await quiet(attempt(() => api('PUT', '/mail', f.values()), 'Saved'));
      if (r) draw(r);
    }) }, 'Save');
    box.append(h('div', { class: 'card' }, f.el, h('div', { class: 'row mt' }, save),
      h('div', { class: 'field mt' }, h('label', { for: 'mail-test-to' }, 'Send a test message to'), h('div', { class: 'row' }, to, testBtn),
        h('div', { class: 'hint' }, 'Uses the saved settings. Gmail and iCloud need an app password; Outlook.com needs SMTP AUTH turned on.')),
      status, boxes, missing.length && s.enabled ? h('p', { class: 'muted small-text' }, `${missing.length} mailbox${missing.length === 1 ? ' has' : 'es have'} no address and won’t be e-mailed.`) : null));
  };
  draw(await api('GET', '/mail'));
}
