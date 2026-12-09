// Health: what's working, what isn't, the box's vital signs, and where
// alerts go when something stays broken.
import { h, clear, api, toast, attempt, icon, tile, fmtTime, form, busy } from './ui.js';

const quiet = (pr) => pr.catch(() => null);
const LEVEL_ICON = { ok: ['check', 'green'], warn: ['bolt', 'orange'], bad: ['x', 'red'], info: ['clock', 'blue'], off: ['minus', 'gray'] };
const GROUPS = ['Phone system', 'Connections', 'Phones', 'Storage & backups', 'Services'];

const bytes = (n) => n >= 1 << 30 ? (n / (1 << 30)).toFixed(1) + ' GB' : Math.round(n / (1 << 20)) + ' MB';
export function since(t) {
  const s = Math.max(0, (Date.now() - new Date(t)) / 1000);
  if (s < 90) return 'a minute';
  if (s < 5400) return Math.round(s / 60) + ' minutes';
  if (s < 172800) return Math.round(s / 3600) + ' hours';
  return Math.round(s / 86400) + ' days';
}
const uptime = (sec) => sec < 3600 ? Math.round(sec / 60) + ' min' : sec < 172800 ? Math.round(sec / 3600) + ' h' : Math.round(sec / 86400) + ' days';

export async function healthPage(c, { header }) {
  const checkBtn = h('button', { class: 'btn', type: 'button' }, icon('refresh'), 'Check now');
  header(c, 'Health', 'SipDeck checks everything your phones depend on every 30 seconds, and tells you when something stays broken.', checkBtn);
  const box = h('div', { id: 'health' });
  c.append(box);
  let v = await api('GET', '/health');
  checkBtn.onclick = async () => { const r = await quiet(busy(checkBtn, () => api('POST', '/health/check'))); if (r) { v = r; draw(); toast('Checked'); } };

  function draw() {
    clear(box);
    const hs = v.health || { checks: [], problems: 0, warnings: 0 };
    // Summary.
    const [ic, col, title] = hs.problems ? ['x', 'red', hs.problems === 1 ? '1 problem' : `${hs.problems} problems`]
      : hs.warnings ? ['bolt', 'orange', hs.warnings === 1 ? '1 thing needs a look' : `${hs.warnings} things need a look`]
        : ['check', 'green', 'Everything’s working'];
    box.append(h('div', { class: 'card health-hero hero-' + col }, tile(ic, col),
      h('div', {}, h('h2', {}, title), h('div', { class: 'muted' }, hs.ran ? `Checked ${since(hs.ran)} ago` : 'Not checked yet'))));

    // Checks by group.
    for (const g of GROUPS) {
      const cs = hs.checks.filter((x) => x.group === g);
      if (!cs.length) continue;
      box.append(h('h2', {}, g));
      box.append(h('div', { class: 'group' }, cs.map((x) => {
        const [i, k] = LEVEL_ICON[x.level] || LEVEL_ICON.off;
        const bad = x.level === 'bad' || x.level === 'warn';
        const row = h(x.fix ? 'a' : 'div', { class: 'group-row check-row lvl-' + x.level + (x.fix ? ' link' : ''), href: x.fix ? '#/' + x.fix : undefined },
          h('span', { class: 'check-ic c-' + k }, icon(i)),
          h('div', { class: 'gt' }, h('div', { class: 't' }, x.title), h('div', { class: 'muted small-text' }, x.detail),
            bad && x.since ? h('div', { class: 'small-text since' }, 'For ' + since(x.since)) : null),
          x.fix ? h('span', { class: 'go' }, icon('chevron')) : null);
        return row;
      })));
    }

    // System.
    const s = v.system || {};
    const memUsed = s.mem_total ? 1 - s.mem_available / s.mem_total : 0;
    box.append(h('h2', {}, 'This box'));
    box.append(h('div', { class: 'card' }, h('dl', { class: 'facts' },
      fact('SipDeck', `${s.version} · running ${uptime((Date.now() - new Date(s.started)) / 1000)}`),
      fact('Asterisk', s.asterisk_version ? `${s.asterisk_version.replace(/^Asterisk /, '')}${s.asterisk_started ? ' · since ' + s.asterisk_started : ''}` : 'Not connected'),
      fact('Computer', `${s.hostname} · ${s.cpus} CPU${s.cpus === 1 ? '' : 's'}${s.host_uptime_seconds ? ' · up ' + uptime(s.host_uptime_seconds) : ''}`),
      s.load ? fact('Load', s.load.map((x) => x.toFixed(2)).join(' · ')) : null,
      s.mem_total ? fact('Memory', h('div', {}, `${bytes(s.mem_total - s.mem_available)} of ${bytes(s.mem_total)} used`,
        h('div', { class: 'meter' + (memUsed > 0.9 ? ' high' : '') }, h('i', { class: 'm' + Math.round(memUsed * 20) })))) : null)));

    alertsCard(box, v, (nv) => { v = nv; draw(); });

    // Recent alerts.
    box.append(h('h2', {}, 'Recent alerts'));
    const hist = v.history || [];
    if (!hist.length) box.append(h('div', { class: 'card empty' }, h('span', { class: 'empty-ic' }, icon('pulse')), h('div', {}, 'No alerts yet.')));
    else {
      box.append(h('div', { class: 'group', id: 'alert-history' }, hist.map((a) => {
        const k = a.test ? 'blue' : a.recovered ? 'green' : a.level === 'bad' ? 'red' : 'orange';
        const what = a.test ? 'Test alert' : a.recovered ? `${a.title}: OK again` : a.title;
        const where = a.sent?.length ? 'Sent to ' + a.sent.join(', ') : 'Not sent anywhere';
        return h('div', { class: 'group-row' }, h('span', { class: 'check-ic c-' + k }, icon(a.test ? 'pulse' : a.recovered ? 'check' : 'bolt')),
          h('div', { class: 'gt' }, h('div', { class: 't' }, what), h('div', { class: 'muted small-text' }, `${fmtTime(a.time)} · ${where}`),
            a.errors?.length ? h('div', { class: 'small-text err-text' }, 'Failed: ' + a.errors.join('; ')) : null));
      })));
    }
  }
  draw();
}

function fact(k, val) { return [h('dt', {}, k), h('dd', {}, val)]; }

function alertsCard(box, v, redraw) {
  const a = v.alerts;
  box.append(h('h2', {}, 'Alerts'));
  const card = h('div', { class: 'card', id: 'alerts-card' });
  box.append(card);
  const specs = [
    { key: 'enabled', label: 'Send alerts', type: 'checkbox', hint: 'When something stays broken (Asterisk down, a trunk signed out, a failed backup, a full disk), and again when it’s fixed.' },
    { section: 'Where to send them' },
    { key: 'notify', label: 'Home Assistant notification', type: 'select', blank: 'None', options: a.notify ? [[a.notify, a.notify]] : [],
      hint: v.ha_ready ? 'A push to the Home Assistant app on your phone (notify.mobile_app_…), or a card in Home Assistant.' : 'Add your Home Assistant address and an access token on the Home Assistant page to send pushes.' },
    { key: 'webhook', label: 'Also post to the Home Assistant webhook', type: 'checkbox',
      hint: v.webhook_set ? 'Sends a “health” event to the webhook in Settings, for your own automations (flash a light, announce it…).' : 'Set a webhook URL in Settings first.' },
    { key: 'email', label: 'E-mail address', type: 'email', placeholder: v.mail_ready ? 'you@example.com' : 'set up the mail server in Settings first',
      hint: 'Uses the mail server from Settings → E-mail.' },
    { section: 'What to send' },
    { key: 'warnings', label: 'Warnings too', type: 'checkbox', hint: 'Not just problems: an unreachable voice server, failing voicemail e-mail, a disk getting full.' },
    { key: 'phones_offline', label: 'Desk phones going offline', type: 'checkbox', hint: 'After 5 minutes, for adopted phones that were online.' },
  ];
  const f = form(specs, a);
  card.append(f.el);
  const sel = f.el.querySelector('select');
  if (sel && v.ha_ready) {
    quiet(api('GET', '/health/notify-services')).then((list) => {
      if (!list) return;
      const cur = sel.value;
      clear(sel).append(h('option', { value: '' }, 'None'), ...list.map((x) => h('option', { value: x }, x === 'persistent_notification.create' ? 'Card in Home Assistant' : x.replace(/^notify\./, '').replace(/^mobile_app_/, 'Phone: '))));
      sel.value = cur;
    });
  } else if (sel && !a.notify) sel.disabled = true;
  if (!v.mail_ready && !a.email) f.el.querySelector('input[type=email]').disabled = true;
  const result = h('div', { class: 'small-text mt', id: 'alert-test-result' });
  const save = h('button', { class: 'btn primary', type: 'button', onclick: async () => {
    const r = await quiet(attempt(() => api('PUT', '/health/alerts', { ...a, ...f.values() }), 'Alert settings saved'));
    if (r) redraw(r);
  } }, 'Save');
  const test = h('button', { class: 'btn', type: 'button', onclick: async () => {
    const r = await quiet(busy(test, () => api('POST', '/health/test')));
    if (!r) return;
    const fresh = await quiet(api('GET', '/health'));
    if (fresh) { fresh.alerts = { ...fresh.alerts, ...f.values() }; redraw(fresh); }
    const out = document.getElementById('alert-test-result') || result;
    clear(out).append(...[r.sent?.length ? h('span', { class: 'ok-text' }, '✓ Sent to ' + r.sent.join(', ') + '. ') : null,
      r.errors?.length ? h('span', { class: 'err-text' }, r.errors.join('; ')) : null].filter(Boolean));
  } }, 'Send a test alert');
  card.append(h('div', { class: 'row mt' }, save, test), result);
}
