// Shows what the computer sends while the page is closed.
self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('push', e => {
  let m = {}; try { m = e.data.json() } catch {}
  e.waitUntil(self.registration.showNotification(m.title || 'Axon', {body: m.body || '', icon: '/phone/icon.png', data: m.open || '/board'}));
});
self.addEventListener('notificationclick', e => {
  e.notification.close();
  e.waitUntil(clients.matchAll({type: 'window', includeUncontrolled: true}).then(all => {
    const open = all.find(c => new URL(c.url).pathname === '/board');
    return open ? open.focus() : clients.openWindow(e.notification.data);
  }));
});
