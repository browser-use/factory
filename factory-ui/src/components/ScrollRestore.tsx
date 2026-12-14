import { useLocation } from "@tanstack/react-router";
import { useEffect } from "react";

const key = () => `scroll:${location.pathname}${location.search}`;
let popped = false;
// Registered at import, before the router's own listener, so the flag is set before the restored page renders.
if (typeof window !== "undefined")
  addEventListener("popstate", () => {
    popped = true;
  });

/** Restores a page's scroll on Back/Forward after the router renders it; the browser would restore against the previous page's height. */
export default function ScrollRestore() {
  const path = useLocation({ select: (l) => l.pathname });
  const search = useLocation({ select: (l) => l.searchStr });
  useEffect(() => {
    history.scrollRestoration = "manual";
    let t: ReturnType<typeof setTimeout> | undefined;
    const onScroll = () => {
      clearTimeout(t);
      t = setTimeout(() => {
        try {
          sessionStorage.setItem(key(), String(Math.round(scrollY)));
        } catch {}
      }, 100);
    };
    addEventListener("scroll", onScroll, { passive: true });
    return () => {
      removeEventListener("scroll", onScroll);
    };
  }, []);
  useEffect(() => {
    if (!popped) return;
    popped = false;
    let y = 0;
    try {
      y = Number(sessionStorage.getItem(key())) || 0;
    } catch {}
    // Data-driven pages can grow for a moment after render; keep trying until the target fits or a second passes.
    const until = Date.now() + 1000;
    const go = () => {
      scrollTo(0, y);
      if (Math.abs(scrollY - y) > 1 && Date.now() < until)
        requestAnimationFrame(go);
    };
    go();
  }, [path, search]);
  return null;
}
