/* global self, caches, fetch, Request, Response, URL */
// Shows offline.html when a page of the console cannot be loaded. Nothing else is
// stored: the console is always loaded from the control plane, so it is never an
// old version, and no data of the servers stays on the device.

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
