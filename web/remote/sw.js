// Oberon remote service worker. It keeps the remote's own files so the app
// opens instantly and shows its "can't reach the TV" state when offline.
// The API is never cached: state and input always go to the daemon.
const CACHE = 'oberon-remote-v8';
const SHELL = ['/', '/app.js', '/style.js', '/store.js', '/system.js', '/terminal.js', '/scripts.js', '/screens.js', '/typing.js', '/xterm/xterm.css', '/jobs.js', '/theme.js', '/style.css', '/theme.css', '/icons.js', '/fonts/fonts.css', '/fonts/geist.woff2', '/manifest.json', '/icon.svg', '/icon-192.png', '/icon-512.png'];

self.addEventListener('install', (e) => {
  e.waitUntil(caches.open(CACHE).then((c) => c.addAll(SHELL)).then(() => self.skipWaiting()));
});

self.addEventListener('activate', (e) => {
  e.waitUntil(
    caches.keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k))))
      .then(() => self.clients.claim()),
  );
});

self.addEventListener('fetch', (e) => {
  const url = new URL(e.request.url);
  if (e.request.method !== 'GET' || url.origin !== location.origin || url.pathname.startsWith('/api/') || url.pathname.startsWith('/tv/')) {
    return;
  }
  // The stylesheet of the style in use has its revision in the address; keep one.
  const key = url.pathname === '/theme.css' ? '/theme.css' : e.request;
  // Network first, so a daemon update shows up at once; the cache is the fallback.
  e.respondWith(
    fetch(e.request)
      .then((res) => {
        if (res.ok) {
          const copy = res.clone();
          caches.open(CACHE).then((c) => c.put(key, copy));
        }
        return res;
      })
      .catch(() => caches.match(e.request, { ignoreSearch: true }).then((r) => r || caches.match('/'))),
  );
});
