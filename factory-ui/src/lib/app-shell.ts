// The Front desk's code kept on this device by its service worker (public/sw.js, web-desk-light), so an open takes it from
// here; the last chat and tasks come from the device store (query-persist). The pages themselves always come from the
// network, as the server writes the person's identity and cards into each.

/** Installs the worker (it also shows notifications) for a signed-in page. */
export function keepCode() {
  if (import.meta.env.DEV || !("serviceWorker" in navigator)) return;
  void navigator.serviceWorker.register("/sw.js").catch(() => {});
}
