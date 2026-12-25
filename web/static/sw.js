// SipDeck service worker: lets the Home Screen app open instantly and show
// a friendly offline screen. It never caches /api/ (live data, secrets) —
// those requests always go to the network.
const CACHE = 'sipdeck-shell-v46';
const SHELL = ['/', '/app.css', '/app.js', '/ui.js', '/voice.js', '/accounts.js', '/flow.js', '/outgoing.js', '/phonesettings.js', '/phonesetup.js', '/intercom.js', '/people.js', '/person.js', '/alerts.js', '/house.js', '/voicemail.js', '/doors.js', '/calls.js', '/backups.js', '/mail.js', '/security.js', '/activity.js', '/health.js', '/wizard.js', '/move.js', '/updates.js', '/music.js', '/assistants.js', '/connections.js', '/mapview.js', '/wakemap.js', '/messages.js', '/telnyxline.js', '/keymap.js', '/manifest.webmanifest', '/icons/icon.svg', '/icons/icon-192.png'];

self.addEventListener('install', (e) => {
  e.waitUntil(caches.open(CACHE).then((c) => c.addAll(SHELL)).then(() => self.skipWaiting()));
});

self.addEventListener('activate', (e) => {
  e.waitUntil(caches.keys().then((keys) => Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k)))).then(() => self.clients.claim()));
});

self.addEventListener('fetch', (e) => {
  const url = new URL(e.request.url);
  if (e.request.method !== 'GET' || url.origin !== location.origin || url.pathname.startsWith('/api/')) return;
  // Network first, so updates show up immediately; the cache is only a
  // fallback when the PBX can't be reached.
  e.respondWith(fetch(e.request).then((res) => {
    if (res.ok && SHELL.includes(url.pathname)) {
      const copy = res.clone();
      caches.open(CACHE).then((c) => c.put(e.request, copy));
    }
    return res;
  }).catch(() => caches.match(e.request).then((m) => m || caches.match('/'))));
});
