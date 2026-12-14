/** Links that leave the Factory, in a Safari web app (Add to Dock on a Mac). There a new tab or window (target=_blank,
 * window.open) opens inside the app, in a web view of its own; only a plain navigation to another site is handed to the
 * person's default browser, and the app stays on its page. So in that app a link to another site navigates instead of
 * opening a tab. Links inside the Factory, iOS home-screen apps (whose own viewer keeps the app's state) and every
 * browser, Chrome's installed apps included, are unchanged. A card page whose frame may run no scripts (it holds a
 * frame, a meta refresh or a shadow root: frameScripts) keeps its new tab, as loosening its sandbox would cost more. */

/** Whether this page runs as a Safari web app on a Mac. */
export function inSafariWebApp(): boolean {
  if (typeof window === "undefined" || typeof navigator === "undefined")
    return false;
  const ua = navigator.userAgent;
  return (
    /Macintosh/.test(ua) &&
    // an iPad asks for the desktop site with a Mac's name but has touch points
    navigator.maxTouchPoints < 2 &&
    /Safari\//.test(ua) &&
    !/Chrome|Chromium|CriOS|Edg|Firefox|FxiOS|OPR/.test(ua) &&
    matchMedia("(display-mode: standalone)").matches
  );
}

/** The web address a link leads to when it leaves this site, else null. */
export function leavingUrl(href: string, base = window.location.href) {
  let url: URL;
  try {
    url = new URL(href, base);
  } catch {
    return null;
  }
  if (!/^https?:$/.test(url.protocol)) return null;
  return url.origin === new URL(base).origin ? null : url.href;
}

/** Hands a link that leaves the Factory to the default browser when this is a Safari web app; false when it didn't. */
export function handOff(href: string, webApp = inSafariWebApp()): boolean {
  const url = webApp ? leavingUrl(href) : null;
  if (!url) return false;
  window.location.assign(url);
  return true;
}

/** Opens a link in a new tab, or in the default browser from a Safari web app. */
export function openLink(href: string, features = "noopener,noreferrer") {
  if (!handOff(href)) window.open(href, "_blank", features);
}

/** A click on a link nothing else took (React's handlers run first and cancel what they open in place). A modified
 * click is left alone only where it means something of its own: in the web app every way of opening a link that leaves
 * the Factory goes to the browser. */
function onClick(e: MouseEvent) {
  if (e.defaultPrevented || e.button > 1) return;
  const link =
    e.target instanceof Element
      ? e.target.closest("a[href], area[href]")
      : null;
  if (!link || link.hasAttribute("download")) return;
  if (handOff(link.getAttribute("href") ?? "")) e.preventDefault();
}

/** A card page's frame can't navigate this window (its sandbox), so it sends its links here (FRAME_LINKS). */
function onFrameLink(e: MessageEvent) {
  const href = e.data?.frameLink;
  if (typeof href !== "string" || !e.source) return;
  const fromFrame = [...document.querySelectorAll("iframe")].some(
    (f) => f.contentWindow === e.source,
  );
  if (fromFrame) handOff(href);
}

/** Starts the rule for the whole page; returns its undo. Nothing happens outside a Safari web app. */
export function watchLinks() {
  if (!inSafariWebApp()) return () => {};
  document.addEventListener("click", onClick);
  document.addEventListener("auxclick", onClick);
  window.addEventListener("message", onFrameLink);
  return () => {
    document.removeEventListener("click", onClick);
    document.removeEventListener("auxclick", onClick);
    window.removeEventListener("message", onFrameLink);
  };
}
