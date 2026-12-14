import { useEffect } from "react";

const MISSED = "factory:card-link-missed";

/** Tells the page a card link named no card. `ask --fyi` prints its report's id, and the factory links it as
 * /factory?card=<id> like a card's, so the page (FrontDesk) looks for a report with that id. */
export function cardLinkMissed(id: string) {
  window.dispatchEvent(new CustomEvent<string>(MISSED, { detail: id }));
}

/** What the page opens for a card link that named no card. */
export function useCardLinkMissed(open: (id: string) => void) {
  useEffect(() => {
    const on = (e: Event) => open((e as CustomEvent<string>).detail);
    window.addEventListener(MISSED, on);
    return () => window.removeEventListener(MISSED, on);
  }, [open]);
}

/** Brings a report into view once its chat line is on screen and lights it up for a moment. */
export function flashLine(id: string) {
  const selector = `[data-message-id="${CSS.escape(id)}"]`;
  const until = Date.now() + 10_000;
  const find = () =>
    [...document.querySelectorAll<HTMLElement>(selector)].find(
      (el) => el.getClientRects().length > 0,
    );
  // the part of the screen the line scrolls in: its nearest scrolling box, or the window
  const viewOf = (line: HTMLElement) => {
    for (let el = line.parentElement; el; el = el.parentElement)
      if (
        el.scrollHeight > el.clientHeight + 1 &&
        /(auto|scroll)/.test(getComputedStyle(el).overflowY)
      ) {
        const r = el.getBoundingClientRect();
        return { top: r.top, bottom: r.bottom };
      }
    return { top: 0, bottom: window.innerHeight };
  };
  const tall = (line: HTMLElement) => {
    const view = viewOf(line);
    return line.getBoundingClientRect().height > view.bottom - view.top;
  };
  // its top on screen: a report taller than the view starts at its top, so it is in view once its top is there
  const inView = (line: HTMLElement) => {
    const view = viewOf(line);
    const top = line.getBoundingClientRect().top;
    return top >= view.top - 1 && top < view.bottom;
  };
  const lit = { line: undefined as HTMLElement | undefined };
  const timers: number[] = [];
  const show = (line: HTMLElement) => {
    // at once: a smooth scroll is still near the end while the chat settles, which pulls it back there
    line.scrollIntoView({
      block: tall(line) ? "start" : "center",
      behavior: "instant",
    });
    lit.line = line;
    line.animate(
      [
        {
          backgroundColor: "color-mix(in oklab, var(--ring) 22%, transparent)",
          boxShadow: "0 0 0 2px var(--ring)",
        },
        {
          backgroundColor: "color-mix(in oklab, var(--ring) 22%, transparent)",
          boxShadow: "0 0 0 2px var(--ring)",
          offset: 0.6,
        },
        { backgroundColor: "transparent", boxShadow: "0 0 0 2px transparent" },
      ],
      { duration: 2600, easing: "ease-out" },
    );
  };
  // the reader taking over, while it waits for the line or puts it back, leaves the view where they put it
  const inputs = ["wheel", "touchstart", "keydown", "pointerdown"] as const;
  let reading = false;
  const read = () => {
    reading = true;
  };
  for (const e of inputs)
    window.addEventListener(e, read, { capture: true, passive: true });
  const done = () => {
    for (const e of inputs)
      window.removeEventListener(e, read, { capture: true });
    for (const timer of timers) window.clearTimeout(timer);
  };
  const look = () => {
    if (reading) return done();
    const line = find();
    if (!line) {
      if (Date.now() < until) timers.push(window.setTimeout(look, 100));
      else done();
      return;
    }
    show(line);
    timers.push(window.setTimeout(done, 3300));
    for (const after of [400, 1200, 3200])
      timers.push(
        window.setTimeout(() => {
          const again = find();
          if (!reading && again && (again !== lit.line || !inView(again)))
            show(again);
        }, after),
      );
  };
  look();
  return done;
}
