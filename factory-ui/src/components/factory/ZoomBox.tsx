import { Minus, Plus } from "lucide-react";
import {
  type ReactNode,
  Suspense,
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { lazyPart } from "@/lib/stale-deploy";
import { HtmlPage } from "@/components/factory/HtmlPage";
import { OutlinedPage } from "@/components/factory/Outline";
import { TextFile } from "@/components/factory/TextFile";
import { usePageZoom } from "@/components/factory/usePageZoom";
import type { ViewKind } from "@/lib/front-desk";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

const PdfPages = lazyPart(() => import("@/components/factory/PdfPages"));

const MIN_ZOOM = 0.5;
const MAX_ZOOM = 5;
/** One press of a button or ⌘+/⌘−. */
const STEP = 1.25;
/** ⌘+ (with or without Shift), ⌘− and ⌘0. */
const KEYS = ["=", "+", "-", "0"];

/** A zoom level and the point on the screen it grew or shrank around. */
export type Zoom = { level: number; x: number; y: number };

/** One pinch step, Safari gesture or zoom key, from the dialog or from inside a page's frame, with where on the screen. */
export type ZoomInput = (
  | { wheel: number }
  | { start: true }
  | { scale: number }
  | { key: string }
) & { x: number; y: number };

/** The middle of a box on the screen, where keys and buttons zoom around. */
const middle = (el: HTMLElement | null) => {
  const r = el?.getBoundingClientRect();
  return r
    ? { x: r.left + r.width / 2, y: r.top + r.height / 2 }
    : { x: 0, y: 0 };
};

/** The zoomable boxes on screen, oldest first. ⌘+, ⌘− and ⌘0 zoom only the last: the one last pointed at, else the one
 * opened last (a viewer over a card). */
const boxes: { root: HTMLElement; press: (key: string) => void }[] = [];

/** Zooms the file most in view inside `within` as ⌘+ (key "+"), ⌘− ("-") or ⌘0 ("0") would: for a menu that offers zoom
 * in place of the buttons. */
export function zoomWithin(within: Element | null, key: "+" | "-" | "0") {
  const box = within?.getBoundingClientRect();
  if (!within || !box) return;
  const seen = (b: (typeof boxes)[number]) => {
    const r = b.root.getBoundingClientRect();
    return Math.max(
      0,
      Math.min(r.bottom, box.bottom) - Math.max(r.top, box.top),
    );
  };
  const mine = boxes.filter((b) => within.contains(b.root));
  mine.sort((a, b) => seen(b) - seen(a))[0]?.press(key);
}

/** Whether a key was typed into a field, where ⌘+ stays the browser's. */
const typing = (t: EventTarget | null) =>
  t instanceof Element && !!t.closest("input, textarea, [contenteditable]");

/** Safari's trackpad pinch, which DOM types leave out. */
type Gesture = UIEvent & { scale: number; clientX: number; clientY: number };

/** An image, PDF or page in a desktop dialog that zooms by itself: a pinch, ⌘+/⌘−/⌘0 or the buttons change only the file,
 * never the dialog or the page under it, and scrolling pans it. Callers key it by file, so a new file starts at 100%: the
 * fit for a page (HtmlPage), times the person's own level once they zoomed one (usePageZoom).
 * With `zoomable` false it is the plain file, and a pinch stays the device's own. `fill` lets an image grow to the
 * box, as a card shows it, instead of stopping at its own size inside a margin, as the viewer shows it. */
export function ZoomBox({
  kind,
  url,
  title,
  zoomable,
  fill = false,
  buttons = true,
  outline = true,
  fit = true,
  fallback,
}: {
  kind: ViewKind;
  url: string;
  title: string;
  zoomable: boolean;
  fill?: boolean;
  /** The zoom buttons over the file; without them ⌘+, ⌘−, ⌘0, a pinch and zoomWithin still zoom. */
  buttons?: boolean;
  /** A page's "On this page" row above it (OutlinedPage); a card's page carries its own section links. */
  outline?: boolean;
  /** A page opens fitted to a wide box and at the person's own level (HtmlPage, usePageZoom); off on a phone. */
  fit?: boolean;
  /** What a page shows when it can't be drawn (HtmlPage). */
  fallback?: ReactNode;
}) {
  const root = useRef<HTMLDivElement>(null);
  const scroller = useRef<HTMLDivElement>(null);
  // a page opens at the person's own level, kept from the last page they zoomed (usePageZoom); images and PDFs at 100%
  const remembers = zoomable && fit && kind === "html";
  const [kept, keep, ready] = usePageZoom();
  const [zoom, setZoom] = useState<Zoom>({
    level: remembers ? kept : 1,
    x: 0,
    y: 0,
  });
  const touched = useRef(false);
  // their layout may be read after the page opened: its level stands until they zoom this page themselves
  useEffect(() => {
    if (remembers && !touched.current)
      setZoom((z) => (z.level === kept ? z : { level: kept, x: 0, y: 0 }));
  }, [remembers, kept]);
  // a level they zoom to is kept once they stop, so a pinch saves once, and once their layout is read if it was not yet;
  // closing the page first keeps it at once
  const keepRef = useRef(keep);
  keepRef.current = keep;
  const unkept = useRef<number>(undefined);
  useEffect(() => {
    if (!remembers || !touched.current) return;
    unkept.current = zoom.level;
    if (!ready) return;
    const t = setTimeout(() => {
      unkept.current = undefined;
      keepRef.current(zoom.level);
    }, 800);
    return () => clearTimeout(t);
  }, [remembers, zoom.level, ready]);
  useEffect(
    () => () => {
      if (unkept.current !== undefined) keepRef.current(unkept.current);
    },
    [],
  );
  const gestureBase = useRef(1);
  const input = useCallback((i: ZoomInput) => {
    setZoom((z) => {
      if ("start" in i) {
        gestureBase.current = z.level;
        return z;
      }
      const next = Math.min(
        MAX_ZOOM,
        Math.max(
          MIN_ZOOM,
          "wheel" in i
            ? z.level * Math.exp(-Math.max(-50, Math.min(50, i.wheel)) / 100)
            : "scale" in i
              ? gestureBase.current * i.scale
              : i.key === "0"
                ? 1
                : i.key === "-"
                  ? z.level / STEP
                  : z.level * STEP,
        ),
      );
      if (next === z.level) return z;
      // only a real change makes this page theirs: a gesture start or a key at a limit leaves the kept level to come
      touched.current = true;
      return { level: next, x: i.x, y: i.y };
    });
  }, []);
  const press = (key: string) => input({ key, ...middle(scroller.current) });

  useEffect(() => {
    const el = root.current;
    if (!zoomable || !el) return;
    // Safari may send its gesture and a ctrl+wheel for one pinch; the gesture wins
    let gesture = false;
    const wheel = (e: WheelEvent) => {
      if (!e.ctrlKey) return;
      point();
      e.preventDefault();
      if (!gesture) input({ wheel: e.deltaY, x: e.clientX, y: e.clientY });
    };
    const pinch = (e: Event) => {
      const g = e as Gesture;
      e.preventDefault();
      gesture = e.type !== "gestureend";
      if (e.type === "gesturestart")
        input({ start: true, x: g.clientX, y: g.clientY });
      if (e.type === "gesturechange")
        input({ scale: g.scale, x: g.clientX, y: g.clientY });
    };
    const me = {
      root: el,
      press: (k: string) => input({ key: k, ...middle(scroller.current) }),
    };
    boxes.push(me);
    const point = () => {
      boxes.splice(boxes.indexOf(me), 1);
      boxes.push(me);
    };
    const key = (e: KeyboardEvent) => {
      if (
        boxes.at(-1) !== me ||
        !(e.metaKey || e.ctrlKey) ||
        e.altKey ||
        !KEYS.includes(e.key) ||
        typing(e.target)
      )
        return;
      e.preventDefault();
      me.press(e.key);
    };
    el.addEventListener("wheel", wheel, { passive: false });
    for (const t of ["gesturestart", "gesturechange", "gestureend"])
      el.addEventListener(t, pinch);
    window.addEventListener("keydown", key);
    el.addEventListener("pointerenter", point);
    return () => {
      boxes.splice(boxes.indexOf(me), 1);
      el.removeEventListener("pointerenter", point);
      el.removeEventListener("wheel", wheel);
      for (const t of ["gesturestart", "gesturechange", "gestureend"])
        el.removeEventListener(t, pinch);
      window.removeEventListener("keydown", key);
    };
  }, [zoomable, input]);

  // an image or PDF keeps the point under the pinch (or the middle, for keys and buttons) where it was; a page does
  // the same inside its frame
  const shown = useRef(1);
  useLayoutEffect(() => {
    const el = scroller.current;
    const was = shown.current;
    shown.current = zoom.level;
    if (!el || kind === "html" || was === zoom.level) return;
    const r = el.getBoundingClientRect();
    const x = zoom.x - r.left;
    const y = zoom.y - r.top;
    const k = zoom.level / was;
    el.scrollTo((el.scrollLeft + x) * k - x, (el.scrollTop + y) * k - y);
  }, [zoom, kind]);

  const htmlProps = {
    url,
    title,
    zoom: zoomable ? zoom : undefined,
    onZoomInput: zoomable ? input : undefined,
    fit,
    fallback,
  };
  return (
    <div ref={root} className="zoom-root group/zoom relative h-full">
      <div
        ref={scroller}
        className="h-full overflow-auto [container-type:size]"
      >
        {kind === "html" && !outline ? (
          <HtmlPage {...htmlProps} className="block size-full min-w-0" />
        ) : kind === "html" ? (
          <OutlinedPage {...htmlProps} />
        ) : kind === "markdown" || kind === "text" ? (
          <div style={{ zoom: zoom.level }}>
            <TextFile url={url} markdown={kind === "markdown"} />
          </div>
        ) : kind === "pdf" ? (
          <Suspense
            fallback={
              <p className="p-6 text-sm text-muted-foreground">
                Opening the PDF…
              </p>
            }
          >
            <PdfPages url={url} zoom={zoom.level} />
          </Suspense>
        ) : (
          <ZoomImage url={url} title={title} level={zoom.level} fill={fill} />
        )}
      </div>
      {/* the buttons never take the focus, so a dialog's own keys (Enter answers a card) and its first focus stay as
          they were; ⌘+, ⌘− and ⌘0 do the same from the keyboard */}
      {zoomable && buttons ? (
        <div
          className={cn(
            "zoom-pill absolute bottom-3 right-3 z-10 flex items-center rounded-full border border-border bg-background/90 p-0.5 text-muted-foreground opacity-0 shadow-sm backdrop-blur transition-opacity group-hover/zoom:opacity-100 [@media(any-pointer:coarse)]:opacity-100",
            zoom.level !== 1 && "opacity-100",
          )}
        >
          <Button
            variant="ghost"
            size="icon"
            aria-label="Zoom out"
            title="Zoom out (⌘−)"
            disabled={zoom.level <= MIN_ZOOM}
            tabIndex={-1}
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => press("-")}
            className="size-7 rounded-full"
          >
            <Minus strokeWidth={1.5} aria-hidden="true" />
          </Button>
          <button
            type="button"
            aria-label="Reset zoom"
            title="Reset zoom (⌘0)"
            tabIndex={-1}
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => press("0")}
            className="h-7 w-12 rounded-full font-mono text-xs tabular-nums hover:text-foreground"
          >
            {Math.round(zoom.level * 100)}%
          </button>
          <Button
            variant="ghost"
            size="icon"
            aria-label="Zoom in"
            title="Zoom in (⌘+)"
            disabled={zoom.level >= MAX_ZOOM}
            tabIndex={-1}
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => press("+")}
            className="size-7 rounded-full"
          >
            <Plus strokeWidth={1.5} aria-hidden="true" />
          </Button>
        </div>
      ) : null}
    </div>
  );
}

/** An image fitted to its box at 100%, `level` times that when zoomed, centred while it is smaller than the box. Its size is
 * worked out by the browser from the box (a size container) and the picture's own shape, so a resize needs no code. */
function ZoomImage({
  url,
  title,
  level,
  fill,
}: {
  url: string;
  title: string;
  level: number;
  fill: boolean;
}) {
  const [size, setSize] = useState<{ w: number; h: number }>();
  // a picture that fails keeps the browser's own box, so its name still shows
  const [failed, setFailed] = useState(false);
  const pad = fill ? "0px" : "0.75rem";
  const fit =
    size &&
    `min(${fill ? "" : `${size.w}px, `}100cqw - 2 * ${pad}, (100cqh - 2 * ${pad}) * ${size.w / size.h})`;
  return (
    <div className="flex min-h-full w-max min-w-full" style={{ padding: pad }}>
      <img
        src={url}
        alt={title}
        draggable={false}
        onLoad={(e) =>
          setSize({
            w: e.currentTarget.naturalWidth || 300,
            h: e.currentTarget.naturalHeight || 150,
          })
        }
        onError={() => setFailed(true)}
        className={cn("m-auto", !failed && "max-w-none")}
        style={
          failed ? undefined : { width: fit ? `calc(${level} * ${fit})` : 0 }
        }
      />
    </div>
  );
}
