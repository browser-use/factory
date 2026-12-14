/** The control of the click being handled right now. Safari doesn't focus a button it clicks, so the focused element
 * can't say what a click opened; this can, for a mouse, a key or assistive technology alike, as each sends a click. */
let clicked: HTMLElement | null = null;
if (typeof window !== "undefined")
  window.addEventListener(
    "click",
    (e) => {
      clicked =
        e.target instanceof Element
          ? e.target.closest<HTMLElement>("button, a, [role='button']")
          : null;
      // only for this click's own handlers, which run before this
      queueMicrotask(() => {
        clicked = null;
      });
    },
    { capture: true },
  );

/** What is opening something right now, for the focus to go back to once it closes: the control being clicked, else the
 * focused element, else nothing (nobody opened it, such as a link or a new message). */
export function openerNow(): HTMLElement | null {
  if (clicked?.isConnected) return clicked;
  const on = document.activeElement;
  return on instanceof HTMLElement && on !== document.body ? on : null;
}
