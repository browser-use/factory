import { ArrowDown } from "lucide-react";
import { type RefObject, useEffect, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

/** How close to the end, in pixels, still counts as reading the end. */
const NEAR = 8;
/** How long after the reader's own press a change in the chat's height is theirs (a fold opening), not an arrival. */
const OWN_CHANGE_MS = 1000;

/** The chat line (or closed run) an element belongs to: itself, or the line around it. */
const lineOf = (el: Element) => {
  const line = el.closest("[data-message-id]");
  return line && typeof line === "object" ? line : el;
};
const lineId = (el: Element) => lineOf(el).getAttribute("data-message-id");

/**
 * The first row that still reaches below `top`. Rows that are not inside another row run top to bottom in document
 * order, so it is found by halving, not by measuring every row above the view: a long chat read at its end measured
 * hundreds of rows on every change (desk-stream-perf). A run's lines sit inside its row while it closes, so only rows
 * outside any other row are searched.
 */
export function firstRowBelow(rows: ArrayLike<Element>, top: number) {
  let lo = 0;
  let hi = rows.length;
  while (lo < hi) {
    const mid = (lo + hi) >> 1;
    if (rows[mid].getBoundingClientRect().bottom <= top) lo = mid + 1;
    else hi = mid;
  }
  return lo;
}

export function readChatAnchor(viewport: HTMLElement) {
  const box = viewport.getBoundingClientRect();
  const hit = viewport.ownerDocument.elementFromPoint(
    box.left + box.width / 2,
    box.top + 1,
  );
  const candidates = new Set<Element>();
  if (hit?.closest("[data-message-id]") && viewport.contains(hit))
    candidates.add(hit);
  const rows = [...viewport.querySelectorAll("[data-message-id]")].filter(
    (row) => !row.parentElement?.closest("[data-message-id]"),
  );
  for (let i = firstRowBelow(rows, box.top); i < rows.length; i++) {
    const row = rows[i];
    const rect = row.getBoundingClientRect();
    if (rect.bottom <= box.top || !rect.height) continue;
    candidates.add(row);
    if (candidates.size >= 3) break;
  }
  const scrollTop = viewport.scrollTop;
  const at = (el: Element) =>
    el.getBoundingClientRect().top - box.top + scrollTop;
  const anchors = [...candidates].map((el) => ({
    el,
    id: lineId(el),
    // a closed run is found by its run first, as opening it gives its id to its first line under the run's header
    run: lineOf(el).getAttribute("data-run-ids") !== null,
    top: at(el),
    // where its whole line began, for when the line comes back as another element
    lineTop: at(lineOf(el)),
  }));
  return () => {
    const current = viewport.scrollTop;
    for (const { el, id, run, top, lineTop } of anchors) {
      // the same element while it still shows the same line (React reuses a run's element for older lines when a page
      // loads above it), else the line drawn again, or the closed run it joined, kept where the line began
      const same = viewport.contains(el) && lineId(el) === id;
      const was = same ? top : lineTop;
      const line =
        !same && id
          ? viewport.querySelector(`[data-message-id="${CSS.escape(id)}"]`)
          : null;
      const inRun =
        !same && id
          ? viewport.querySelector(`[data-run-ids~="${CSS.escape(id)}"]`)
          : null;
      const row = same ? el : run ? (inRun ?? line) : (line ?? inRun);
      const rect = row?.getBoundingClientRect();
      if (!rect?.height) continue;
      const moved =
        rect.top - viewport.getBoundingClientRect().top + current - was;
      if (Math.abs(moved) > 1) viewport.scrollTop = current + moved;
      return;
    }
  };
}

/** Takes the chat to its end. A smooth trip can stop short in Safari: the lines it passes take their real height
 * (content-visibility) and the place keeper holds the line in view, so once the scrolling goes quiet away from the end
 * the trip finishes at once, unless the reader took over (a wheel, a touch, a key). Returns a stop for the trip. */
export function toChatEnd(
  v: HTMLElement,
  go: (behavior: ScrollBehavior) => void,
  behavior: ScrollBehavior = "smooth",
) {
  go(behavior);
  if (behavior !== "smooth") return () => {};
  // the reader takes over with a wheel or touch on the chat (a code block in it included), or a press or a key
  // anywhere: the chat stays where it is now and goes on from there; a wheel over another panel leaves the trip going
  const onChat = ["wheel", "touchstart"] as const;
  const anywhere = ["pointerdown", "keydown"] as const;
  const doc = v.ownerDocument;
  let quiet: ReturnType<typeof setTimeout> | undefined;
  const stop = () => {
    clearTimeout(quiet);
    v.removeEventListener("scroll", wait);
    for (const name of onChat) v.removeEventListener(name, take);
    for (const name of anywhere) doc.removeEventListener(name, take, true);
  };
  function take() {
    stop();
    v.scrollTo({ top: v.scrollTop, behavior: "instant" });
  }
  function wait() {
    clearTimeout(quiet);
    quiet = setTimeout(() => {
      stop();
      if (v.scrollHeight - v.scrollTop - v.clientHeight > NEAR) go("instant");
    }, 300);
  }
  v.addEventListener("scroll", wait);
  for (const name of onChat) v.addEventListener(name, take);
  for (const name of anywhere) doc.addEventListener(name, take, true);
  wait();
  return stop;
}
/**
 * New messages never move a chat: whether the reader is at its end or not, what they are reading stays where it is and
 * a pill offers the end instead. Only the reader's own message takes the view to the end. A chat
 * that has just loaded settles at its end (images, fonts) for a second after it first fills the view, while the reader
 * is still there and has not scrolled.
 *
 * `sent` changes each time the reader sends (undefined: nothing being sent). `on` is false while the viewport is not on
 * the page. `end` scrolls to the end where the chat's scroller has its own way to. `newest` is the newest message's id:
 * one that changes while the reader is away counts as something arriving, though the chat's height may not have changed.
 */
export function useStickToEnd(
  viewport: RefObject<HTMLElement | null>,
  sent: string | number | undefined,
  {
    on = true,
    end,
    newest,
    trackLayout = false,
    settle = true,
    writing = false,
    untilQuiet = false,
  }: {
    on?: boolean;
    end?: (behavior: ScrollBehavior) => void;
    newest?: string;
    trackLayout?: boolean;
    settle?: boolean;
    /** The newest reply is still being written: its growing text is new, so the chat settles only its first second. */
    writing?: boolean;
    /** Keeps to the end while the chat opens (images, cards, code drawn late; ten seconds at most), not only its first
     * second, until the reader's input, a newer message or a reply being written ends it. Others settle as before. */
    untilQuiet?: boolean;
  } = {},
) {
  // away: not at the end; unseen: something arrived below
  // only a chat that names its newest message counts its own presses out: an arrival then is still caught by `newest`
  const tracksNewest = useRef(false);
  tracksNewest.current = newest !== undefined;
  const newestNow = useRef(newest);
  newestNow.current = newest;
  const writingNow = useRef(writing);
  writingNow.current = writing;
  // the first newest message drawn, for a chat whose lines arrive after it starts settling
  const firstNewest = useRef<string | undefined>(undefined);
  if (firstNewest.current === undefined && newest !== undefined)
    firstNewest.current = newest;
  // when the newest message last changed, and whether the reader is away right now (state lags a render behind)
  const arrivedAt = useRef(Number.NEGATIVE_INFINITY);
  const awayNow = useRef(false);
  const [away, setAway] = useState(false);
  const [unseen, setUnseen] = useState(false);
  const trip = useRef(() => {});
  const toEnd = (behavior: ScrollBehavior = "smooth") => {
    const v = viewport.current;
    if (!v) return;
    setUnseen(false);
    trip.current();
    trip.current = toChatEnd(
      v,
      (b) => (end ? end(b) : v.scrollTo({ top: v.scrollHeight, behavior: b })),
      behavior,
    );
  };
  useEffect(() => () => trip.current(), []);
  useEffect(() => {
    const v = viewport.current;
    if (!v || !on) return;
    const gap = () => v.scrollHeight - v.scrollTop - v.clientHeight;
    // the chat's rows: the content's children when one element wraps them
    const rows = () =>
      v.children.length === 1 && v.firstElementChild
        ? v.firstElementChild.children
        : v.children;
    // what is at the top of the view and where it sits, so a change above it (a fold opening, an image loading) leaves
    // it in place even where the browser does not keep it there itself (Safari): the innermost element there, or its row
    let anchor: { el: Element; top: number } | null = null;
    let restoreAnchor: (() => void) | undefined;
    const mark = () => {
      if (trackLayout) {
        restoreAnchor = readChatAnchor(v);
        return;
      }
      const box = v.getBoundingClientRect();
      const hit = document.elementFromPoint(
        box.left + box.width / 2,
        box.top + 1,
      );
      const el =
        hit && hit !== v && v.contains(hit)
          ? hit
          : [...rows()].find((r) => r.getBoundingClientRect().bottom > box.top);
      anchor = el
        ? { el, top: el.getBoundingClientRect().top - box.top }
        : null;
    };
    // settling: until a second after the chat first fills the view (three at most for one that never does), or the
    // reader's first scroll or key
    let settling = settle;
    const stop = () => {
      settling = false;
    };
    let settled = 0;
    // the newest message when the chat first had one: a later one arrived while it settled
    let settleBase = newestNow.current;
    // with untilQuiet the chat keeps to its end while it opens, up to ten seconds, until the reader's first input, a newer
    // message or a reply being written ends it: one second after the first fill left it a few px short (native-long-chat)
    const backstop = window.setTimeout(stop, untilQuiet ? 10_000 : 3000);
    let was = gap();
    let height = v.clientHeight;
    // when the reader last pressed or tapped in the chat
    let touched = Number.NEGATIVE_INFINITY;
    const touch = () => {
      touched = performance.now();
    };
    const place = () => {
      was = gap();
      height = v.clientHeight;
      if (was <= NEAR) setUnseen(false);
      awayNow.current = was > NEAR;
      // the newest message changed just before the view left the end (a chat's own place put back after a task view):
      // it arrived while the reader was not looking
      if (was > NEAR && performance.now() - arrivedAt.current < OWN_CHANGE_MS)
        setUnseen(true);
      setAway(was > NEAR);
      mark();
    };
    const grow = () => {
      // a message that arrived while it settles is new: it never moves the chat (the user’s rule below). The newest id is
      // read as drawn, as the arrival's own effect runs after this
      if (settling && newestNow.current !== undefined) {
        if (settleBase === undefined) settleBase = firstNewest.current;
        if (newestNow.current !== settleBase) stop();
      }
      // a reply still being written settles only its first second, so its text is not followed
      if (
        settling &&
        v.scrollHeight > v.clientHeight &&
        !settled &&
        (!untilQuiet || writingNow.current)
      )
        settled = window.setTimeout(stop, 1000);
      if (settling && was <= NEAR) v.scrollTop = v.scrollHeight;
      else {
        if (trackLayout) restoreAnchor?.();
        else if (anchor?.el.isConnected) {
          const moved =
            anchor.el.getBoundingClientRect().top -
            v.getBoundingClientRect().top -
            anchor.top;
          if (Math.abs(moved) > 1) v.scrollTop += moved;
        }
        // more below while the view kept its size: something arrived, unless the reader just opened something (a fold,
        // a run of updates); a message that arrives then is still caught by `newest`
        if (
          gap() > was + 1 &&
          v.clientHeight === height &&
          (!tracksNewest.current ||
            performance.now() - touched > OWN_CHANGE_MS ||
            performance.now() - arrivedAt.current < OWN_CHANGE_MS)
        )
          setUnseen(true);
      }
      place();
    };
    const sizes = new ResizeObserver(grow);
    const watch = () => {
      sizes.disconnect();
      sizes.observe(v);
      for (const child of v.children) sizes.observe(child);
    };
    const children = new MutationObserver((records) => {
      if (records.some(({ target }) => target === v)) watch();
      grow();
    });
    watch();
    children.observe(v, {
      childList: true,
      subtree: trackLayout,
      characterData: trackLayout,
    });
    place();
    const onScroll = () => {
      // a scroll the reader made, not one this hook made while settling
      if (gap() > NEAR && !(settling && was <= NEAR)) stop();
      place();
    };
    v.addEventListener("scroll", onScroll, { passive: true });
    const input = ["wheel", "touchstart", "keydown", "pointerdown"] as const;
    // the reader's hand anywhere on the page (the message box included) ends it
    for (const name of input)
      document.addEventListener(name, stop, { passive: true, capture: true });
    for (const name of ["pointerdown", "keydown"] as const)
      v.addEventListener(name, touch, { passive: true, capture: true });
    return () => {
      clearTimeout(settled);
      clearTimeout(backstop);
      sizes.disconnect();
      children.disconnect();
      v.removeEventListener("scroll", onScroll);
      for (const name of input)
        document.removeEventListener(name, stop, { capture: true });
      for (const name of ["pointerdown", "keydown"] as const)
        v.removeEventListener(name, touch, { capture: true });
    };
  }, [viewport, on, trackLayout, settle, untilQuiet]);
  useEffect(() => {
    if (sent !== undefined) toEnd("instant");
  }, [sent]);
  const lastNewest = useRef(newest);
  useEffect(() => {
    // a view that names none (a task picked) keeps the chat's last one, so what arrived meanwhile still counts on return
    if (newest === undefined) return;
    if (lastNewest.current !== undefined && newest !== lastNewest.current) {
      arrivedAt.current = performance.now();
      if (awayNow.current) setUnseen(true);
    }
    lastNewest.current = newest;
  }, [newest]);
  return { away, unseen, toEnd };
}

/** The way back to the end of a chat: a pill when new messages came in while scrolled up, otherwise a small arrow. */
export function EndPill({
  stick,
  className,
}: {
  stick: ReturnType<typeof useStickToEnd>;
  className?: string;
}) {
  if (!stick.away) return null;
  return (
    <div className="pointer-events-none absolute inset-x-0 bottom-3 z-10 flex justify-center">
      {stick.unseen ? (
        <Button
          size="sm"
          onClick={() => stick.toEnd()}
          className="pointer-events-auto rounded-full shadow-lg max-md:h-[var(--phone-btn)] max-md:text-[length:var(--phone-ui)]"
        >
          New messages
          <ArrowDown aria-hidden="true" />
        </Button>
      ) : (
        <Button
          variant="outline"
          size="icon"
          onClick={() => stick.toEnd()}
          aria-label="Scroll to end"
          className={cn(
            "pointer-events-auto size-8 rounded-full bg-background",
            className,
          )}
        >
          <ArrowDown aria-hidden="true" />
        </Button>
      )}
    </div>
  );
}
