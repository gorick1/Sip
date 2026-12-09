// Updates: signed releases, installed by the root helper with roll-back.
import { h, clear, api, toast, icon, pill, fmtTime, busy, confirmBox } from './ui.js';

export async function updatesPage(c, { header }) {
  header(c, 'Updates', 'SipDeck installs only releases signed with its release key, tests them before switching over, and keeps the previous version so you can go back.');
  const box = h('div', { id: 'updates' });
  c.append(box);
  let poll;

  const act = (label, fn, cls = 'btn primary', id) => h('button', { class: cls, type: 'button', id, onclick: (e) => busy(e.currentTarget, async () => {
    try { draw(await fn()); } catch (ex) { toast(ex.message, true); }
  }) }, label);

  function draw(v) {
    clear(box);
    clearTimeout(poll);
    const manual = v.mode !== 'systemd';

    // This box.
    box.append(h('div', { class: 'card' }, h('dl', { class: 'facts' },
      h('dt', {}, 'Running'), h('dd', { id: 'upd-version' }, h('b', {}, v.version), ' ', h('span', { class: 'muted' }, v.platform)),
      h('dt', {}, 'Installs'), h('dd', {}, manual ? [pill('By hand'), ' ', h('span', { class: 'muted small-text' }, 'the update helper isn’t installed')] : pill('Automatic', 'ok')),
      h('dt', {}, 'Releases from'), h('dd', {}, h('code', {}, 'github.com/' + v.repo)),
      v.previous ? [h('dt', {}, 'Previous'), h('dd', {}, v.previous)] : null)));

    if (!v.keys) {
      box.append(h('div', { class: 'note warn mt', id: 'upd-nokeys' }, h('b', {}, 'Updates are off. '),
        'This build has no release key, so SipDeck can’t tell a real release from a fake one. Build it with your release key (see docs/UPDATES.md) to turn updates on.'));
    }

    // In progress / last result.
    if (v.pending) {
      box.append(h('div', { class: 'note mt', id: 'upd-pending' }, h('b', {}, v.pending === 'rollback' ? 'Going back… ' : 'Installing… '),
        manual ? ['Run ', h('code', {}, 'sudo /usr/local/bin/sipdeck install-update'), ' on the box to finish.'] : 'SipDeck restarts in a moment; this page reconnects by itself.'));
      poll = setTimeout(async () => {
        const n = await api('GET', '/update').catch(() => null);
        if (n && n.version !== v.version) { location.reload(); return; }
        if (box.isConnected) draw(n || v);
      }, 2000);
    } else if (v.result) {
      const r = v.result;
      box.append(h('div', { class: 'note mt ' + (r.ok ? 'ok' : 'bad'), id: 'upd-result' }, h('b', {}, r.ok ? '' : 'Update didn’t work. '), r.message.charAt(0).toUpperCase() + r.message.slice(1),
        h('span', { class: 'muted small-text' }, ' · ' + fmtTime(r.time))));
    }

    // Staged release ready to install.
    if (v.staged && !v.pending) {
      box.append(h('div', { class: 'card mt', id: 'upd-staged' }, h('h3', {}, `Version ${v.staged.version} is ready`),
        h('p', { class: 'muted' }, 'Downloaded and its signature checked. Calls in progress are dropped when SipDeck restarts (Asterisk keeps running, so phones stay registered).'),
        v.staged.notes ? h('div', { class: 'rel-notes' }, v.staged.notes) : null,
        h('div', { class: 'row mt' }, manual
          ? h('p', {}, 'To install, run ', h('code', {}, 'sudo /usr/local/bin/sipdeck install-update'), ' on the box.')
          : act('Install now', async () => {
            if (!await confirmBox(`Install SipDeck ${v.staged.version} and restart?`, 'Install')) return v;
            return api('POST', '/update/install');
          }, 'btn primary', 'upd-install'))));
    }

    // Latest on GitHub.
    if (v.keys) {
      const latest = h('div', { class: 'card mt', id: 'upd-latest' });
      latest.append(h('div', { class: 'section-head' }, h('h3', {}, 'Latest release'),
        act([icon('refresh'), 'Check now'], () => api('POST', '/update/check'), 'btn small', 'upd-check')));
      if (v.check_error) latest.append(h('div', { class: 'note warn' }, v.check_error));
      if (v.latest) {
        latest.append(h('p', {}, h('b', {}, v.latest.version), ' ', h('span', { class: 'muted' }, fmtTime(v.latest.date)), ' ',
          v.newer ? pill('New', 'ok') : pill('You’re up to date')));
        if (v.latest.notes) latest.append(h('div', { class: 'rel-notes' }, v.latest.notes));
        if (v.newer && !(v.staged && v.staged.version === v.latest.version)) {
          latest.append(h('div', { class: 'row mt' }, act('Download', () => api('POST', '/update/download'), 'btn primary', 'upd-download')));
        }
      } else if (!v.check_error) latest.append(h('p', { class: 'muted' }, v.checked ? 'No release found.' : 'Not checked yet.'));
      if (v.checked) latest.append(h('div', { class: 'muted small-text' }, 'Checked ' + fmtTime(v.checked)));
      box.append(latest);

      // Upload a release file instead (no internet on the box).
      const file = h('input', { type: 'file', accept: '.tar.gz,.tgz,application/gzip', id: 'upd-file', 'aria-label': 'Release file' });
      box.append(h('div', { class: 'card mt' }, h('h3', {}, 'Install from a file'),
        h('p', { class: 'muted' }, `For a box without internet: download sipdeck-<version>-${v.platform}.tar.gz from the release page on another computer and upload it here. It’s checked exactly like a download.`),
        h('div', { class: 'row' }, file, act('Upload', async () => {
          if (!file.files[0]) throw new Error('Choose the release file first');
          return api('POST', '/update/upload', file.files[0]);
        }, 'btn', 'upd-upload'))));
    }

    if (v.previous && !v.pending) {
      box.append(h('div', { class: 'row mt' }, act(`Go back to ${v.previous}`, async () => {
        if (!await confirmBox(`Put SipDeck ${v.previous} back and restart?`, 'Go back')) return v;
        return api('POST', '/update/rollback');
      }, 'btn', 'upd-rollback')));
    }
  }
  draw(await api('GET', '/update'));
}
