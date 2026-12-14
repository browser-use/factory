import { useSyncExternalStore } from "react";

// One list per query for the page's life: every chat line asks on every render, and a new matchMedia each time cost
// about half a second per reply on a slow phone (desk-stream-perf).
const lists = new Map<string, MediaQueryList>();
function list(query: string) {
  let m = lists.get(query);
  if (!m) {
    m = matchMedia(query);
    lists.set(query, m);
  }
  return m;
}

/** Live result of a CSS media query; false during server render. */
/** Whether the query matches; server says what the server's page and the first client render assume. */
export function useMedia(query: string, server = false) {
  return useSyncExternalStore(
    (changed) => {
      const m = list(query);
      m.addEventListener("change", changed);
      return () => m.removeEventListener("change", changed);
    },
    () => list(query).matches,
    () => server,
  );
}
