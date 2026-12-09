// Security: addresses blocked for failed SIP sign-in.
import { h, clear, api, toast, attempt, modal, pill, table, icon, fmtTime, form, busy, confirmBox } from './ui.js';

const quiet = (pr) => pr.catch(() => null);
const EVENTS = { ChallengeResponseFailed: 'Wrong password', InvalidAccountID: 'Unknown account', InvalidPassword: 'Wrong password' };
const until = (b) => b.until ? fmtTime(b.until) : 'Until removed';

export async function securityPage(c, { header }) {
  header(c, 'Security', 'SipDeck watches for anyone guessing SIP passwords and blocks their address in Asterisk for a while.');
  const box = h('div', { id: 'sip-guard' });
  c.append(box);
  const draw = (v) => {
    clear(box);
    const s = v.settings;
    if (v.reload_error) box.append(h('div', { class: 'note warn' }, v.reload_error));
    if (!s.enabled) box.append(h('div', { class: 'note warn' }, 'Automatic blocking is off.'));

    // Blocked now.
    box.append(h('div', { class: 'section-head mt' }, h('h2', {}, 'Blocked addresses'),
      h('button', { class: 'btn', type: 'button', onclick: () => addBlock(v, draw) }, icon('ban'), 'Block an address')));
    box.append(table([
      { label: 'Address', get: (b) => h('code', {}, b.prefix.replace(/\/(32|128)$/, '')) },
      { label: 'Why', get: (b) => b.reason === 'auto' ? [pill('Automatic', 'bad'), h('div', { class: 'muted small-text' }, `${b.failures} failed sign-ins${b.account ? ' as ' + b.account : ''}`)] : [pill('By hand'), b.note ? h('div', { class: 'muted small-text' }, b.note) : null] },
      { label: 'Since', get: (b) => fmtTime(b.at) },
      { label: 'Until', get: until },
      { label: '', class: 'actions', get: (b) => h('button', { class: 'btn small', type: 'button', onclick: async (e) => {
        if (!await confirmBox(`Unblock ${b.prefix.replace(/\/(32|128)$/, '')}?`, 'Unblock')) return;
        const r = await quiet(attempt(() => api('DELETE', '/security/sip/blocks?prefix=' + encodeURIComponent(b.prefix)), 'Unblocked'));
        if (r) draw(r);
      } }, 'Unblock') },
    ], v.blocks, 'Nothing is blocked.'));

    // Recent failures.
    box.append(h('h2', { class: 'mt' }, 'Recent failed sign-ins'));
    box.append(table([
      { label: 'When', get: (f) => fmtTime(f.time) },
      { label: 'Address', get: (f) => h('code', {}, f.ip) },
      { label: 'Account', get: (f) => f.account || h('span', { class: 'muted' }, '—') },
      { label: 'What', get: (f) => [EVENTS[f.event] || f.event, f.blocked ? [' ', pill('Blocked', 'bad')] : null, f.trusted ? [' ', pill('Trusted')] : null] },
    ], v.recent.slice(0, 50), 'No failed sign-ins since SipDeck started.'));

    // Settings.
    box.append(h('h2', { class: 'mt' }, 'Settings'));
    const f = form([
      { key: 'enabled', label: 'Block addresses that keep failing', type: 'checkbox' },
      { key: 'max_failures', label: 'Failed sign-ins before blocking', type: 'number', min: 2, max: 100, half: true },
      { key: 'window_minutes', label: 'Within (minutes)', type: 'number', min: 1, max: 1440, half: true },
      { key: 'block_minutes', label: 'Block for (minutes)', type: 'number', min: 1, max: 10080, half: true, hint: 'Each repeat within a week is blocked 4× longer, up to 7 days.' },
      { key: 'trust_lan', label: 'Never block my local network', type: 'checkbox', hint: 'Addresses like 192.168.x.x. A phone with a wrong password on your LAN keeps working elsewhere instead of locking itself out.' },
      { key: 'trusted', label: 'Never block these addresses', type: 'list', placeholder: 'e.g. your SIP provider: 203.0.113.0/24', hint: `Your address right now is ${v.your_ip}.` },
    ], s);
    box.append(h('div', { class: 'card' }, f.el, h('div', { class: 'row mt' }, h('button', { class: 'btn primary', type: 'button', onclick: (e) => busy(e.currentTarget, async () => {
      const r = await quiet(attempt(() => api('PUT', '/security/sip/settings', f.values()), 'Saved'));
      if (r) draw(r);
    }) }, 'Save'))));
  };
  draw(await api('GET', '/security/sip'));
}

function addBlock(v, draw) {
  const f = form([
    { key: 'prefix', label: 'Address or network', placeholder: '203.0.113.9 or 203.0.113.0/24' },
    { key: 'minutes', label: 'For', type: 'select', options: [['0', 'Until removed'], ['60', '1 hour'], ['1440', '1 day'], ['10080', '1 week']] },
    { key: 'note', label: 'Note', placeholder: 'optional' },
  ], { minutes: '0' });
  modal('Block an address', f.el, {
    saveLabel: 'Block',
    onSave: async () => {
      const x = f.values();
      const r = await api('POST', '/security/sip/blocks', { ...x, minutes: Number(x.minutes) });
      toast('Blocked');
      draw(r);
    },
  });
}
