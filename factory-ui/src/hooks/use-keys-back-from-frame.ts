import { type RefObject, useEffect } from "react";

/** A click in a page's frame takes the keyboard to a page with none of the app's keys, so Esc and the shortcuts stop
 * working; this brings it back to `box` (a focusable element holding the frame), whose own keys then apply. Text selected
 * in a frame that says so (FRAME_SELECT) takes the keyboard back into the frame, so ⌘C copies it; once nothing is
 * selected there (another click, or Esc) it returns to `box`. Scrolling the frame doesn't need its focus. `skip` leaves a
 * frame that another box brings back to itself. */
export function useKeysBackFromFrame(
  box: RefObject<HTMLElement | null>,
  skip?: string,
) {
  useEffect(() => {
    const ours = (f: Element | null): f is HTMLIFrameElement =>
      f instanceof HTMLIFrameElement &&
      !!box.current?.contains(f) &&
      !(skip && f.closest(skip));
    // the frames that last said text is selected in them
    const selecting = new WeakSet<HTMLIFrameElement>();
    // Safari moves the focus just after this event
    const back = () =>
      setTimeout(() => {
        const on = document.activeElement;
        if (ours(on) && !selecting.has(on)) box.current?.focus();
      });
    const onMessage = (e: MessageEvent) => {
      if (typeof e.data?.frameSelected !== "boolean") return;
      const frame = [...(box.current?.querySelectorAll("iframe") ?? [])].find(
        (f) => f.contentWindow === e.source,
      );
      if (!frame || !ours(frame)) return;
      if (e.data.frameSelected) {
        selecting.add(frame);
        frame.focus();
      } else {
        selecting.delete(frame);
        if (document.activeElement === frame) box.current?.focus();
      }
    };
    // a new page in a frame starts with nothing selected, whatever the last one said (it may not run our scripts)
    const loaded = (e: Event) => {
      if (!(e.target instanceof HTMLIFrameElement)) return;
      selecting.delete(e.target);
      if (ours(e.target) && document.activeElement === e.target)
        box.current?.focus();
    };
    const el = box.current;
    window.addEventListener("blur", back);
    window.addEventListener("message", onMessage);
    el?.addEventListener("load", loaded, true);
    return () => {
      window.removeEventListener("blur", back);
      window.removeEventListener("message", onMessage);
      el?.removeEventListener("load", loaded, true);
    };
  }, [box, skip]);
}
