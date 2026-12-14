import { WIDE } from "@/lib/phone-media";
import { DialogClose, DialogContent } from "@ui-sdk/react/dialog";
import { Toggle } from "@ui-sdk/react/toggle";
import { Toolbar, ToolbarButton } from "@ui-sdk/react/toolbar";
import { Dialog } from "@/components/ui/dialog";
// A picture attached to a chat message, opened large over the dimmed page with Markup and Crop. The message box stays
// in view and usable below it, and the toolbar floats just above the box. Each edit replaces the attachment at once, so
// what is sent is what is shown.
import {
  ChevronLeft,
  ChevronRight,
  Crop,
  GripVertical,
  Signature,
  Undo2,
  X,
} from "lucide-react";
import {
  type ComponentType,
  type PointerEvent,
  type RefObject,
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { createPortal } from "react-dom";
import { Button } from "@/components/ui/button";
import {
  type Corner,
  cornerAt,
  cropOf,
  type Edit,
  editedFile,
  inside,
  moveRect,
  dragCorner,
  type Point,
  paint,
  penWidth,
  type Rect,
  roundRect,
  sameRect,
  type Stroke,
  strokesOf,
} from "@/lib/image-edit";
import { useMedia } from "@/lib/use-media";
import { cn } from "@/lib/utils";

/** Markup's pens. */
const PENS = [
  ["Red", "#ff3b30"],
  ["Yellow", "#ffcc00"],
  ["Blue", "#0a84ff"],
  ["White", "#ffffff"],
] as const;

export type EditorItem = { key: number; file: File };

/** The overlay's size and where the message box sits in it: the dim leaves the box uncovered, the toolbar floats over it. */
type Frame = { w: number; h: number; box: Rect; radius: number };

/** The page dimmed everywhere but over the message box. */
const hole = ({ w, h, box: b, radius }: Frame) => {
  const r = Math.min(radius, b.w / 2, b.h / 2);
  const arc = (x: number, y: number) => `A${r} ${r} 0 0 1 ${x} ${y}`;
  return `path(evenodd, "M0 0H${w}V${h}H0Z M${b.x + r} ${b.y}H${b.x + b.w - r}${arc(b.x + b.w, b.y + r)}V${b.y + b.h - r}${arc(b.x + b.w - r, b.y + b.h)}H${b.x + r}${arc(b.x, b.y + b.h - r)}V${b.y + r}${arc(b.x + r, b.y)}Z")`;
};

export function AttachmentEditor({
  items,
  index,
  onIndex,
  onEdited,
  onRendering,
  onClose,
  anchor,
}: {
  /** The pictures among the draft's files. */
  items: EditorItem[];
  index: number;
  onIndex: (index: number) => void;
  /** An edit was made or undone: `next` replaces `old` in the draft. */
  /** An edit was made or undone: `next` takes the place of `old`; a reason it can't, such as the size limit, comes back. */
  onEdited: (old: File, next: File) => string | null;
  /** An edit's picture is being made (+1) or is done (-1): sending waits for it. */
  onRendering: (delta: number) => void;
  onClose: () => void;
  /** The message box. */
  anchor: RefObject<HTMLElement | null>;
}) {
  const phone = !useMedia(WIDE);
  const root = useRef<HTMLDivElement>(null);
  const [frame, setFrame] = useState<Frame | null>(null);
  useLayoutEffect(() => {
    const measure = () => {
      const o = root.current?.getBoundingClientRect();
      const box = anchor.current;
      if (!o || !box) return;
      const b = box.getBoundingClientRect();
      setFrame({
        w: o.width,
        h: o.height,
        box: { x: b.left - o.left, y: b.top - o.top, w: b.width, h: b.height },
        radius:
          Number.parseFloat(getComputedStyle(box).borderTopLeftRadius) || 0,
      });
    };
    measure();
    const seen = new ResizeObserver(measure);
    if (anchor.current) seen.observe(anchor.current);
    if (root.current) seen.observe(root.current);
    window.addEventListener("resize", measure);
    // a scrolled page moves the box without resizing it
    window.addEventListener("scroll", measure, true);
    return () => {
      seen.disconnect();
      window.removeEventListener("resize", measure);
      window.removeEventListener("scroll", measure, true);
    };
  }, [anchor]);
  const count = items.length;
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      // fields keep their keys, and so does a toolbar, whose arrows move between its tools
      const own =
        e.target instanceof HTMLElement &&
        e.target.closest(
          "input, textarea, [contenteditable], [role='toolbar']",
        );
      if (own || count < 2) return;
      if (e.key === "ArrowLeft") onIndex((index + count - 1) % count);
      if (e.key === "ArrowRight") onIndex((index + 1) % count);
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, [count, index, onIndex]);
  const item = items[index];
  // inside a card's dialog the overlay has to be in the dialog, which holds focus and pointer events
  const host = anchor.current?.closest('[role="dialog"]') ?? document.body;
  const top = phone ? 60 : 56;
  // under the toolbar (and on a phone the pens' row above it), between the picture and the box
  const below = phone ? 16 + 52 + 12 + 48 : 16 + 44 + 20;
  const area = frame
    ? { top, bottom: Math.max(top + 80, frame.box.y - below) }
    : null;
  const round =
    "pointer-events-auto absolute flex size-10 items-center justify-center rounded-full bg-white/15 text-white hover:bg-white/25 max-md:size-11";
  const editor = (
    <DialogContent
      inline
      initialFocus="content"
      ref={root}
      aria-label={`Edit ${item.file.name}`}
      className="pointer-events-none fixed inset-x-0 top-[env(safe-area-inset-top)] bottom-0 z-[60]"
    >
      {frame && area ? (
        <>
          <div
            aria-hidden="true"
            onClick={onClose}
            className="pointer-events-auto absolute inset-0 bg-black/55 backdrop-blur-[8px] dark:bg-black/70"
            style={{ clipPath: hole(frame) }}
          />
          {count > 1 ? (
            <p className="absolute inset-x-0 top-3.5 text-center text-[13px] tabular-nums text-white/85">
              {index + 1} of {count}
            </p>
          ) : null}
          <DialogClose
            aria-label="Close"
            className={cn(round, "top-2.5 left-2.5 md:hidden")}
          >
            <X strokeWidth={1.5} className="size-5 max-md:size-[22px]" />
          </DialogClose>
          {count > 1 && !phone
            ? (
                [
                  ["left-[18px]", ChevronLeft, "Previous", count - 1],
                  ["right-[18px]", ChevronRight, "Next", 1],
                ] as const
              ).map(([side, Icon, label, step]) => (
                <button
                  key={label}
                  type="button"
                  aria-label={label}
                  onClick={() => onIndex((index + step) % count)}
                  className={cn(round, side, "-translate-y-1/2")}
                  style={{ top: (area.top + area.bottom) / 2 }}
                >
                  <Icon strokeWidth={1.5} className="size-5" />
                </button>
              ))
            : null}
          <Editor
            key={item.key}
            file={item.file}
            frame={frame}
            area={area}
            phone={phone}
            onEdited={onEdited}
            onRendering={onRendering}
            onClose={onClose}
          />
        </>
      ) : null}
    </DialogContent>
  );
  return createPortal(
    <Dialog
      open
      modal="trap-focus"
      closeOnOutsidePress={false}
      persistentElements={() => (anchor.current ? [anchor.current] : [])}
      onOpenChange={(open) => !open && onClose()}
    >
      {editor}
    </Dialog>,
    host,
  );
}

/** A crop being dragged; `to` is where it is now, read on release before the page has drawn it. */
type Drag = (
  | { kind: "corner"; corner: Corner; rect: Rect }
  | { kind: "move"; start: Point; rect: Rect }
) & { to?: Rect };

/** One picture: the canvas, its crop frame and the toolbar. Its edits live as long as the viewer shows it. */
function Editor({
  file,
  frame,
  area,
  phone,
  onEdited,
  onRendering,
  onClose,
}: {
  file: File;
  frame: Frame;
  area: { top: number; bottom: number };
  phone: boolean;
  onEdited: (old: File, next: File) => string | null;
  onRendering: (delta: number) => void;
  onClose: () => void;
}) {
  // edits are always redrawn on the picture as it was when opened
  const [original] = useState(file);
  const latest = useRef(file);
  latest.current = file;
  const [img, setImg] = useState<HTMLImageElement | null>(null);
  useEffect(() => {
    const url = URL.createObjectURL(original);
    const i = new Image();
    i.onload = () => setImg(i);
    i.src = url;
    return () => URL.revokeObjectURL(url);
  }, [original]);
  const [mode, setMode] = useState<"markup" | "crop" | null>(null);
  const [edits, setEdits] = useState<Edit[]>([]);
  const [pen, setPen] = useState<string>(PENS[0][1]);
  const [live, setLive] = useState<Rect | null>(null);
  const [problem, setProblem] = useState<string | null>(null);
  const [moved, setMoved] = useState({ x: 0, y: 0 });
  const canvas = useRef<HTMLCanvasElement>(null);
  const stroke = useRef<Stroke | null>(null);
  const drag = useRef<Drag | null>(null);
  const grip = useRef<{ x: number; y: number } | null>(null);
  const saving = useRef(0);

  const W = img?.naturalWidth ?? 1;
  const H = img?.naturalHeight ?? 1;
  const crop = cropOf(edits, W, H);
  // while cropping the whole picture shows, with the frame on it; otherwise only what is kept
  const view = mode === "crop" ? { x: 0, y: 0, w: W, h: H } : crop;
  const room = { w: frame.w - (phone ? 24 : 144), h: area.bottom - area.top };
  const scale = Math.min(room.w / view.w, room.h / view.h, 1);

  const redraw = useCallback(() => {
    const ctx = canvas.current?.getContext("2d");
    if (!ctx || !img) return;
    const strokes = strokesOf(edits);
    paint(
      ctx,
      img,
      view,
      stroke.current ? [...strokes, stroke.current] : strokes,
    );
  }, [img, edits, view.x, view.y, view.w, view.h]);
  useLayoutEffect(redraw, [redraw]);

  const save = async (next: Edit[]) => {
    if (!img) return;
    const turn = ++saving.current;
    onRendering(1);
    try {
      const out = next.length
        ? await editedFile(img, next, original.name)
        : original;
      // only the newest edit's picture replaces the attachment
      if (turn === saving.current) setProblem(onEdited(latest.current, out));
    } catch {
      if (turn === saving.current) setProblem("This edit could not be saved");
    } finally {
      onRendering(-1);
    }
  };
  const commit = (edit: Edit) => {
    const next = [...edits, edit];
    setEdits(next);
    void save(next);
  };
  const undo = () => {
    const next = edits.slice(0, -1);
    setEdits(next);
    void save(next);
  };

  const at = (e: PointerEvent): Point => {
    const r = e.currentTarget.getBoundingClientRect();
    return {
      x: view.x + (e.clientX - r.left) / scale,
      y: view.y + (e.clientY - r.top) / scale,
    };
  };
  const down = (e: PointerEvent) => {
    if (!img || !mode) return;
    e.currentTarget.setPointerCapture(e.pointerId);
    const p = at(e);
    if (mode === "markup") {
      stroke.current = { color: pen, width: penWidth(W, H), points: [p] };
      redraw();
      return;
    }
    const corner = cornerAt(crop, p, 24 / scale);
    drag.current = corner
      ? { kind: "corner", corner, rect: crop }
      : inside(crop, p)
        ? { kind: "move", start: p, rect: crop }
        : // a press outside the frame starts a new one there
          {
            kind: "corner",
            corner: "se",
            rect: { x: p.x, y: p.y, w: 0, h: 0 },
          };
  };
  const move = (e: PointerEvent) => {
    const p = at(e);
    if (stroke.current) {
      stroke.current.points.push(p);
      redraw();
      return;
    }
    const d = drag.current;
    if (!d) return;
    d.to =
      d.kind === "corner"
        ? dragCorner(d.rect, d.corner, p, W, H)
        : moveRect(d.rect, p.x - d.start.x, p.y - d.start.y, W, H);
    setLive(d.to);
  };
  const up = () => {
    if (stroke.current) {
      commit({ kind: "stroke", stroke: stroke.current });
      stroke.current = null;
    }
    const to = drag.current?.to;
    drag.current = null;
    setLive(null);
    if (to && !sameRect(roundRect(to), crop))
      commit({ kind: "crop", rect: roundRect(to) });
  };

  const shown = live ?? crop;
  const pens = (
    <>
      {PENS.map(([name, color]) => (
        <Toggle
          key={color}
          aria-label={name}
          pressed={pen === color}
          onPressedChange={() => setPen(color)}
          className="mx-[3px] size-[18px] rounded-full [--hit:24px] max-md:[--hit:28px] border border-foreground/30 data-pressed:shadow-[0_0_0_2px_var(--popover),0_0_0_3.5px_var(--foreground)] max-md:size-[22px]"
          style={{ background: color }}
        />
      ))}
    </>
  );
  const sep = <span className="mx-1 h-5 w-px bg-border" />;
  const barTop = frame.box.y - 16 - (phone ? 52 : 44);
  return (
    <>
      <div
        className="absolute inset-x-0 flex items-center justify-center"
        style={{ top: area.top, height: area.bottom - area.top }}
      >
        {img ? (
          <div
            className={cn(
              "pointer-events-auto relative overflow-hidden rounded-[10px] shadow-[0_20px_60px_rgb(0_0_0/0.35)]",
              mode && "touch-none",
              mode === "markup" && "cursor-crosshair",
            )}
            style={{ width: view.w * scale, height: view.h * scale }}
            onPointerDown={down}
            onPointerMove={move}
            onPointerUp={up}
            onPointerCancel={up}
          >
            <canvas
              ref={canvas}
              width={view.w}
              height={view.h}
              aria-label={file.name}
              className="block size-full"
            />
            {mode === "crop" ? (
              <div
                className="absolute cursor-move outline outline-[1.5px] outline-white shadow-[0_0_0_9999px_rgb(0_0_0/0.55)]"
                style={{
                  left: shown.x * scale,
                  top: shown.y * scale,
                  width: shown.w * scale,
                  height: shown.h * scale,
                }}
              >
                {(["nw", "ne", "sw", "se"] as const).map((c) => (
                  <span
                    key={c}
                    className={cn(
                      // inside the frame, so a crop that still covers the whole picture shows its handles too
                      "absolute size-6 border-white drop-shadow-[0_0_2px_rgb(0_0_0/0.8)]",
                      c[0] === "n" ? "top-0 border-t-4" : "bottom-0 border-b-4",
                      c[1] === "w" ? "left-0 border-l-4" : "right-0 border-r-4",
                      c === "nw" || c === "se"
                        ? "cursor-nwse-resize"
                        : "cursor-nesw-resize",
                    )}
                  />
                ))}
              </div>
            ) : null}
          </div>
        ) : null}
      </div>
      {phone && mode === "markup" ? (
        <Toolbar
          aria-label="Pen colors"
          className="pointer-events-auto absolute flex -translate-x-1/2 items-center rounded-[var(--fd-r-18)] border border-border bg-popover px-2 py-[7px] shadow-[0_10px_30px_rgb(0_0_0/0.28)]"
          style={{
            left: frame.box.x + frame.box.w / 2 + moved.x,
            top: barTop - 46 + moved.y,
          }}
        >
          {pens}
        </Toolbar>
      ) : null}
      {problem ? (
        <p
          role="status"
          className="absolute -translate-x-1/2 rounded-full bg-destructive px-3 py-1 text-[13px] text-white"
          style={{
            left: frame.box.x + frame.box.w / 2 + moved.x,
            top: barTop - (phone && mode === "markup" ? 82 : 36) + moved.y,
          }}
        >
          {problem}
        </p>
      ) : null}
      <Toolbar
        aria-label="Edit picture"
        className="pointer-events-auto absolute flex -translate-x-1/2 items-center gap-0.5 rounded-[var(--fd-r-14)] border border-border bg-popover p-[5px] text-popover-foreground shadow-[0_10px_30px_rgb(0_0_0/0.28)] max-md:rounded-[var(--fd-r-18)]"
        style={{
          left: frame.box.x + frame.box.w / 2 + moved.x,
          top: barTop + moved.y,
        }}
      >
        <span
          aria-hidden="true"
          className="flex cursor-grab touch-none items-center self-stretch px-1 text-muted-foreground active:cursor-grabbing"
          onPointerDown={(e) => {
            e.currentTarget.setPointerCapture(e.pointerId);
            grip.current = { x: e.clientX - moved.x, y: e.clientY - moved.y };
          }}
          onPointerMove={(e) => {
            if (grip.current)
              setMoved({
                x: e.clientX - grip.current.x,
                y: e.clientY - grip.current.y,
              });
          }}
          onPointerUp={() => {
            grip.current = null;
          }}
        >
          <GripVertical strokeWidth={1.5} className="size-4" />
        </span>
        <Tool
          icon={Signature}
          label="Markup"
          on={mode === "markup"}
          onClick={() => setMode((m) => (m === "markup" ? null : "markup"))}
        />
        <Tool
          icon={Crop}
          label="Crop"
          on={mode === "crop"}
          onClick={() => setMode((m) => (m === "crop" ? null : "crop"))}
        />
        {sep}
        {mode === "markup" && !phone ? (
          <>
            {pens}
            {sep}
          </>
        ) : null}
        <ToolbarButton
          render={<Button variant="ghost" size="icon" />}
          aria-label="Undo"
          disabled={edits.length === 0}
          focusableWhenDisabled={false}
          onClick={undo}
          className="size-[var(--fd-tool)] rounded-[var(--fd-r-9)] max-md:size-[var(--phone-tool)] max-md:rounded-xl [&_svg]:size-[17px] max-md:[&_svg]:size-5"
        >
          <Undo2 strokeWidth={1.5} />
        </ToolbarButton>
        {phone ? null : (
          <ToolbarButton
            render={<Button variant="ghost" />}
            onClick={onClose}
            className="h-[var(--fd-tool)] rounded-[var(--fd-r-9)] px-3 font-normal"
          >
            Close
          </ToolbarButton>
        )}
        <ToolbarButton
          render={<Button />}
          onClick={onClose}
          className="h-[var(--fd-tool)] rounded-[var(--fd-r-9)] bg-foreground px-3.5 font-semibold text-background hover:bg-foreground/90 max-md:h-[var(--phone-tool)] max-md:rounded-xl max-md:text-[length:var(--fd-t-15)]"
        >
          Done
        </ToolbarButton>
      </Toolbar>
    </>
  );
}

function Tool({
  icon: Icon,
  label,
  on,
  onClick,
}: {
  icon: ComponentType<{ strokeWidth?: number; className?: string }>;
  label: string;
  on: boolean;
  onClick: () => void;
}) {
  return (
    <Toggle
      pressed={on}
      onPressedChange={onClick}
      className="flex h-[var(--fd-tool)] items-center gap-1.5 rounded-[var(--fd-r-9)] px-2.5 text-sm font-medium hover:bg-accent/60 data-pressed:bg-accent data-pressed:text-accent-foreground max-md:h-[var(--phone-tool)] max-md:rounded-xl max-md:text-[length:var(--fd-t-15)]"
    >
      <Icon strokeWidth={1.5} className="size-[17px] max-md:size-5" />
      {label}
    </Toggle>
  );
}
