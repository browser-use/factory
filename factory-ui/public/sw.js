// Front desk's service worker: native notifications, and the built files kept on this device (below). Every other request,
// the pages included, still goes to the network, so a deploy is never hidden behind a stale page.
self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", (event) =>
  event.waitUntil(self.clients.claim()),
);

const message = (event) => {
  try {
    return event.data?.json() ?? {};
  } catch {
    return {};
  }
};

// The app icon's number while the app is closed; a browser without badges, or one that refuses, still gets the notification.
const setBadge = async (count) => {
  if (typeof count !== "number" || !("setAppBadge" in navigator)) return;
  try {
    await (count ? navigator.setAppBadge(count) : navigator.clearAppBadge());
  } catch {
    // no permission, for one; the number just stays as it was
  }
};

self.addEventListener("push", (event) => {
  const { title, body, url, tag, open_cards } = message(event);
  // iOS drops the subscription of a page that takes a push without showing anything, so there is always a notification
  event.waitUntil(
    Promise.all([
      self.registration.showNotification(title || "Front desk", {
        body,
        tag,
        icon: "/icons/factory.svg",
        data: { url: url || "/factory" },
      }),
      setBadge(open_cards),
    ]),
  );
});

async function openPage(url) {
  const windows = await self.clients.matchAll({
    type: "window",
    includeUncontrolled: true,
  });
  // only a Factory page is steered; another dashboard page may hold unsaved work
  const open = windows.find((w) =>
    new URL(w.url).pathname.startsWith("/factory"),
  );
  if (open) {
    try {
      await open.focus();
      await open.navigate(url);
      return;
    } catch {
      // a page this worker can't steer gets a window of its own
    }
  }
  await self.clients.openWindow(url);
}

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  event.waitUntil(openPage(event.notification.data?.url || "/factory"));
});

// The built files kept on this device (web-desk-light): /assets/ files are named by their content, so a kept one never
// changes and an open takes them from here, even after the browser dropped its own cache (iOS does, often, for apps on
// the home screen). They hold no one's data. The pages themselves always come from the network: the server writes the
// person's identity and cards into each, so a kept page could be drawn for the wrong person. The cache name carries a
// version; a new one drops the others.
const ASSETS = "factory-assets-v1";
// the oldest go past this many
const MAX_ASSETS = 150;

self.addEventListener("activate", (event) =>
  event.waitUntil(
    caches
      .keys()
      .then((names) =>
        Promise.all(
          names
            .filter((n) => n.startsWith("factory-") && n !== ASSETS)
            .map((n) => caches.delete(n)),
        ),
      ),
  ),
);

// Keeping a file is best effort: a full or broken store never fails or holds up the answer.
async function keep(request, res) {
  try {
    const cache = await caches.open(ASSETS);
    await cache.put(request, res);
    const keys = await cache.keys();
    for (const old of keys.slice(0, Math.max(0, keys.length - MAX_ASSETS)))
      await cache.delete(old);
  } catch {}
}

async function asset(event) {
  const { request } = event;
  try {
    const kept = await caches.match(request, { cacheName: ASSETS });
    if (kept) return kept;
  } catch {}
  const res = await fetch(request);
  if (res.ok && res.type === "basic")
    event.waitUntil(keep(request, res.clone()));
  return res;
}

self.addEventListener("fetch", (event) => {
  const { request } = event;
  if (request.method !== "GET" || request.mode === "navigate") return;
  const url = new URL(request.url);
  if (
    url.origin === self.location.origin &&
    url.pathname.startsWith("/assets/")
  )
    event.respondWith(asset(event));
});
