import { useCallback, useRef } from "react";

/** Marks a sideways scroller with data-fade-start / data-fade-end while more content lies past that edge, so CSS
 * (.fd-scroll-x) fades only an edge that hides something; a row that fits gets neither. */
export function useScrollEdges<T extends HTMLElement>() {
  const stop = useRef<() => void>(undefined);
  return useCallback((el: T | null) => {
    stop.current?.();
    stop.current = undefined;
    if (!el) return;
    const mark = () => {
      const end = el.scrollWidth - el.clientWidth;
      el.toggleAttribute("data-fade-start", el.scrollLeft > 1);
      el.toggleAttribute("data-fade-end", el.scrollLeft < end - 1);
    };
    // the row's own size, and what it holds: a desk added or renamed changes how far it scrolls without resizing it
    const resized = new ResizeObserver(mark);
    resized.observe(el);
    const changed = new MutationObserver(mark);
    changed.observe(el, {
      childList: true,
      subtree: true,
      characterData: true,
    });
    el.addEventListener("scroll", mark, { passive: true });
    mark();
    stop.current = () => {
      resized.disconnect();
      changed.disconnect();
      el.removeEventListener("scroll", mark);
    };
  }, []);
}
