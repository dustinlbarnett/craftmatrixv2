/* global self, clients, caches, fetch, Request, Response, URL */
// Shows offline.html when a page of the console cannot be loaded. Nothing else is
// stored: the console is always loaded from the control plane, so it is never an
// old version, and no data of the servers stays on the device. It also shows the
// alerts that the control plane sends, while the console is closed.

// Change the number when offline.html changes.
const cacheName = "craftmatrix-offline-1";
const offlinePage = "/offline.html";

self.addEventListener("install", (event) => {
  self.skipWaiting();
  event.waitUntil(caches.open(cacheName).then((cache) => cache.add(new Request(offlinePage, { cache: "reload" }))));
});

self.addEventListener("activate", (event) => {
  event.waitUntil(
    caches.keys()
      .then((names) => Promise.all(names.filter((name) => name !== cacheName).map((name) => caches.delete(name))))
      .then(() => self.clients.claim()),
  );
});

self.addEventListener("fetch", (event) => {
  // The API, with its live updates and large downloads, stays between the page and the control plane.
  if (event.request.mode !== "navigate" || new URL(event.request.url).pathname.startsWith("/api/")) return;
  event.respondWith(fetch(event.request).catch(async () => (await caches.match(offlinePage)) ?? Response.error()));
});

self.addEventListener("push", (event) => {
  // Safari ends the permission of a page that receives a message and shows nothing.
  let alert = { title: "CraftMatrix has an alert", body: "Open the console to see it.", link: "/alerts" };
  try {
    alert = { ...alert, ...event.data.json() };
  } catch {
    // The text above is shown.
  }
  event.waitUntil(self.registration.showNotification(alert.title, {
    body: alert.body, icon: "/icon-192.png", badge: "/badge-96.png", tag: alert.tag, renotify: !!alert.tag,
    timestamp: Date.parse(alert.time) || Date.now(), data: { link: alert.link },
  }));
});

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  const url = new URL(event.notification.data?.link ?? "/alerts", self.location.origin);
  if (url.origin !== self.location.origin) return;
  event.waitUntil((async () => {
    const [open] = await clients.matchAll({ type: "window" });
    if (!open) return clients.openWindow(url.href);
    await open.focus();
    // Without loading the console again.
    open.postMessage({ open: url.pathname });
  })());
});
