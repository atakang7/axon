// Shows what the computer sends while the page is closed.
self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('push', e => {
  let m = {}; try { m = e.data.json() } catch {}
  e.waitUntil(self.registration.showNotification(m.title || 'Axon', {body: m.body || '', silent: !!m.silent, icon: '/phone/icon.png', data: {open: m.open || '/board', caller: m.caller}}));
});
self.addEventListener('notificationclick', e => {
  e.notification.close();
  e.waitUntil(answer(e.notification.data));
});

// The computer this page came from may be off: then the one that called opens.
async function answer({open, caller}) {
  if (caller && !await fetch('/phone/icon.png', {cache: 'no-store', signal: AbortSignal.timeout(2500)}).then(r => r.ok, () => false)) {
    return clients.openWindow(caller);
  }
  const all = await clients.matchAll({type: 'window', includeUncontrolled: true});
  const page = all.find(c => new URL(c.url).pathname === '/board');
  return page ? page.focus() : clients.openWindow(open);
}
