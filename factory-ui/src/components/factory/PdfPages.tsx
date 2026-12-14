import * as pdfjs from "pdfjs-dist";
import workerUrl from "pdfjs-dist/build/pdf.worker.min.mjs?url";
import { type CSSProperties, useEffect, useRef, useState } from "react";

pdfjs.GlobalWorkerOptions.workerSrc = workerUrl;

/** The most pixels one page's canvas may hold, Safari's canvas limit. */
const MAX_PIXELS = 16_777_216;

type Slot = HTMLDivElement & {
  /** Whether the page is on or near the screen. */
  near?: boolean;
  /** The zoom level it was last drawn for. */
  drawnAt?: number;
  /** The drawing in progress, cancelled when a newer one starts so only one large canvas waits at a time. */
  rendering?: { cancel: () => void };
  draw?: () => void;
};

/** Every page of a PDF, one under the other so the dialog scrolls through the document. A page is drawn when it nears the
 * screen, at most twice the device pixel ratio and 2800 px wide, so a long document does not fill a phone's memory. At
 * `zoom` the pages grow at once and the ones in view are drawn again, sharper, once the zoom settles. */
export default function PdfPages({
  url,
  zoom = 1,
}: {
  url: string;
  zoom?: number;
}) {
  const host = useRef<HTMLDivElement>(null);
  const [state, setState] = useState<"loading" | "ready" | "failed">("loading");
  const level = useRef(zoom);
  level.current = zoom;
  const sharpen = useRef(() => {});
  useEffect(() => {
    const t = setTimeout(() => sharpen.current(), 150);
    return () => clearTimeout(t);
    // sharpen reads the level through its ref; the zoom only restarts the wait
  }, [zoom]);
  useEffect(() => {
    const el = host.current;
    if (!el) return;
    const task = pdfjs.getDocument({ url, withCredentials: true });
    let gone = false;
    const slots: Slot[] = [];
    const drawIfDue = (s: Slot) => {
      if (s.near && (s.drawnAt ?? 0) < level.current) s.draw?.();
    };
    sharpen.current = () => {
      for (const s of slots) drawIfDue(s);
    };
    const seen = new IntersectionObserver(
      (entries) => {
        for (const e of entries) {
          const s = e.target as Slot;
          s.near = e.isIntersecting;
          drawIfDue(s);
        }
      },
      { root: el.parentElement?.parentElement, rootMargin: "800px 0px" },
    );
    (async () => {
      try {
        const doc = await task.promise;
        const width = Math.max(el.clientWidth, 200);
        const ratio = Math.max(
          1,
          Math.min(window.devicePixelRatio || 1, 2, 2800 / width),
        );
        for (let n = 1; n <= doc.numPages && !gone; n++) {
          const page = await doc.getPage(n);
          const own = page.getViewport({ scale: 1 });
          const scale = width / own.width;
          const css = page.getViewport({ scale });
          const slot = document.createElement("div") as Slot;
          slot.className =
            "mx-auto mb-3 rounded-[var(--fd-r-4)] border border-border bg-white";
          slot.style.width = `calc(${css.width}px * var(--zoom))`;
          slot.style.height = `calc(${css.height}px * var(--zoom))`;
          slot.draw = () => {
            const at = level.current;
            slot.drawnAt = at;
            const view = page.getViewport({
              scale: Math.min(
                scale * ratio * at,
                Math.sqrt(MAX_PIXELS / (own.width * own.height)),
              ),
            });
            const canvas = document.createElement("canvas");
            canvas.width = view.width;
            canvas.height = view.height;
            canvas.style.width = "100%";
            canvas.style.height = "100%";
            // the first drawing shows as it goes; a sharper one replaces the old once it is done
            const first = !slot.firstChild;
            if (first) slot.appendChild(canvas);
            slot.rendering?.cancel();
            const rendering = page.render({
              canvasContext: canvas.getContext(
                "2d",
              ) as CanvasRenderingContext2D,
              viewport: view,
            });
            slot.rendering = rendering;
            void rendering.promise
              .then(() => {
                if (first) return;
                // the old canvas's memory goes at once, not when it is collected
                for (const old of slot.querySelectorAll("canvas"))
                  old.width = 0;
                slot.replaceChildren(canvas);
              })
              .catch(() => {
                if (!first) canvas.width = 0;
              });
          };
          slots.push(slot);
          el.appendChild(slot);
          seen.observe(slot);
          if (n === 1) setState("ready");
        }
      } catch {
        if (!gone) setState("failed");
      }
    })();
    return () => {
      gone = true;
      seen.disconnect();
      void task.destroy();
      el.replaceChildren();
    };
  }, [url]);
  return (
    <div className="p-3">
      {state === "loading" ? (
        <p className="text-sm text-muted-foreground">Opening the pages…</p>
      ) : null}
      {state === "failed" ? (
        <p className="text-sm text-muted-foreground">
          This PDF can't be shown here.
        </p>
      ) : null}
      <div ref={host} style={{ "--zoom": zoom } as CSSProperties} />
    </div>
  );
}
