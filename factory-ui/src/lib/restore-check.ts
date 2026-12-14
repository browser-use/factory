/**
 * A signed-in page is stored (start.ts sends it "private, no-cache"), so Back and Forward can restore it at once from
 * the back-forward cache, or load it from the disk cache without asking the server. Either copy shows only after the
 * gate says the same person's session still stands. Anything else reloads, and the server then decides: sign-in for a
 * session that ended, the browser's own error while the gate can't be reached. Sign-out itself wipes the stored copies
 * (Clear-Site-Data, start.ts). No router or Query hook runs before the first paint of a restored page, so this is a
 * script in the page's head (ScriptOnce, __root.tsx).
 *
 * Runs as plain source in the browser: no imports, no closures over module scope.
 */
export function restoreCheck(session: string, email: string) {
  const root = document.documentElement;
  // the hiding rule travels with this script, so a stored page needs no other file to stay hidden
  const hide = document.createElement("style");
  hide.textContent = "html[data-restore-check] body{visibility:hidden}";
  document.head.append(hide);
  // only the latest check may show the page: storing it again or a newer restore makes any pending one stale
  let latest = 0;
  const check = () => {
    const mine = ++latest;
    root.setAttribute("data-restore-check", "");
    // a gate that doesn't answer in 5 s fails the check like any other answer but this person's live session
    fetch(session, {
      cache: "no-store",
      credentials: "same-origin",
      signal: AbortSignal.timeout(5000),
    })
      .then((r) => (r.ok ? r.json() : null))
      .catch(() => null)
      .then((s: { state?: string; email?: string } | null) => {
        if (mine !== latest) return;
        const same =
          s?.state === "ok" &&
          !!email &&
          s.email?.toLowerCase() === email.toLowerCase();
        if (same) root.removeAttribute("data-restore-check");
        // a reload is a fresh request (navigation type reload), which this never checks again, so it cannot loop
        else location.reload();
      });
  };
  // hidden as it is stored, so a restore never paints it before the check
  addEventListener("pagehide", (e) => {
    if (!e.persisted) return;
    latest++;
    root.setAttribute("data-restore-check", "");
  });
  addEventListener("pageshow", (e) => {
    if (e.persisted) check();
  });
  const nav = performance.getEntriesByType?.("navigation")[0] as
    | PerformanceNavigationTiming
    | undefined;
  // a Back or Forward load the disk cache answered (the server checked any other)
  if (nav?.type === "back_forward" && nav.transferSize === 0) check();
}

/** JSON inside a script element: "<" escaped, so no value can close the element. */
const literal = (v: string) => JSON.stringify(v).replace(/</g, "\\u003c");

export const restoreCheckScript = (session: string, email: string) =>
  `(${restoreCheck.toString()})(${literal(session)},${literal(email)})`;
