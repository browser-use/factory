// Markup and Crop on a picture attached to a chat message. Every edit is kept, in the picture's own pixels, and redrawn
// on the untouched original, so Undo is only dropping the last one.

export type Point = { x: number; y: number };
export type Rect = { x: number; y: number; w: number; h: number };
export type Stroke = { color: string; width: number; points: Point[] };
export type Edit =
  | { kind: "stroke"; stroke: Stroke }
  | { kind: "crop"; rect: Rect };
export type Corner = "nw" | "ne" | "sw" | "se";

/** The smallest crop, in the picture's pixels. */
const MIN_CROP = 16;

const clamp = (v: number, lo: number, hi: number) =>
  Math.min(Math.max(v, lo), hi);

/** The crop in force: the last one made, or the whole picture. */
export function cropOf(edits: Edit[], w: number, h: number): Rect {
  for (let i = edits.length - 1; i >= 0; i--) {
    const e = edits[i];
    if (e.kind === "crop") return e.rect;
  }
  return { x: 0, y: 0, w, h };
}

export const strokesOf = (edits: Edit[]): Stroke[] =>
  edits.flatMap((e) => (e.kind === "stroke" ? [e.stroke] : []));

/** A pen that reads the same on a small and a large screenshot. */
export const penWidth = (w: number, h: number) =>
  Math.max(3, Math.round(Math.max(w, h) / 250));

/** A crop corner dragged to p, kept inside the picture and at least MIN_CROP each way; the opposite corner stays. */
export function dragCorner(
  r: Rect,
  corner: Corner,
  p: Point,
  w: number,
  h: number,
): Rect {
  let [x0, y0, x1, y1] = [r.x, r.y, r.x + r.w, r.y + r.h];
  const px = clamp(p.x, 0, w);
  const py = clamp(p.y, 0, h);
  if (corner[1] === "w") x0 = Math.min(px, x1 - MIN_CROP);
  else x1 = Math.max(px, x0 + MIN_CROP);
  if (corner[0] === "n") y0 = Math.min(py, y1 - MIN_CROP);
  else y1 = Math.max(py, y0 + MIN_CROP);
  // kept inside the picture, still at least MIN_CROP each way (a frame started at the far edge grows inwards)
  x0 = Math.max(0, Math.min(x0, w - MIN_CROP));
  y0 = Math.max(0, Math.min(y0, h - MIN_CROP));
  x1 = Math.min(w, Math.max(x1, x0 + MIN_CROP));
  y1 = Math.min(h, Math.max(y1, y0 + MIN_CROP));
  return { x: x0, y: y0, w: x1 - x0, h: y1 - y0 };
}

/** A crop moved by (dx, dy), kept inside the picture. */
export const moveRect = (
  r: Rect,
  dx: number,
  dy: number,
  w: number,
  h: number,
): Rect => ({
  ...r,
  x: clamp(r.x + dx, 0, w - r.w),
  y: clamp(r.y + dy, 0, h - r.h),
});

/** The corner of r within reach of p, if any. */
export function cornerAt(r: Rect, p: Point, reach: number): Corner | null {
  for (const c of ["nw", "ne", "sw", "se"] as const) {
    const cx = c[1] === "w" ? r.x : r.x + r.w;
    const cy = c[0] === "n" ? r.y : r.y + r.h;
    if (Math.abs(p.x - cx) <= reach && Math.abs(p.y - cy) <= reach) return c;
  }
  return null;
}

export const inside = (r: Rect, p: Point) =>
  p.x >= r.x && p.x <= r.x + r.w && p.y >= r.y && p.y <= r.y + r.h;

export const roundRect = (r: Rect): Rect => ({
  x: Math.round(r.x),
  y: Math.round(r.y),
  w: Math.round(r.w),
  h: Math.round(r.h),
});

export const sameRect = (a: Rect, b: Rect) =>
  a.x === b.x && a.y === b.y && a.w === b.w && a.h === b.h;

/** Draws the part `view` of the picture with the strokes on it, on a canvas of view's size. */
export function paint(
  ctx: CanvasRenderingContext2D,
  img: CanvasImageSource,
  view: Rect,
  strokes: Stroke[],
) {
  ctx.clearRect(0, 0, view.w, view.h);
  ctx.drawImage(img, view.x, view.y, view.w, view.h, 0, 0, view.w, view.h);
  ctx.save();
  ctx.translate(-view.x, -view.y);
  ctx.lineCap = "round";
  ctx.lineJoin = "round";
  for (const s of strokes) {
    ctx.strokeStyle = s.color;
    ctx.lineWidth = s.width;
    ctx.beginPath();
    const [first, ...rest] = s.points;
    ctx.moveTo(first.x, first.y);
    // a tap is a dot
    if (rest.length === 0) ctx.lineTo(first.x + 0.01, first.y);
    for (const p of rest) ctx.lineTo(p.x, p.y);
    ctx.stroke();
  }
  ctx.restore();
}

/** The edited file's name: the same name, with the type it was saved as. */
export const editedName = (name: string, type: string) =>
  `${name.replace(/\.[^./]+$/, "")}.${type === "image/webp" ? "webp" : "png"}`;

/** The picture with its edits, as a WebP file (PNG where the browser can't write WebP; the service converts it). */
export async function editedFile(
  img: HTMLImageElement,
  edits: Edit[],
  name: string,
): Promise<File> {
  const crop = cropOf(edits, img.naturalWidth, img.naturalHeight);
  const canvas = document.createElement("canvas");
  canvas.width = crop.w;
  canvas.height = crop.h;
  const ctx = canvas.getContext("2d");
  if (!ctx) throw new Error("no canvas");
  paint(ctx, img, crop, strokesOf(edits));
  const blob = await new Promise<Blob | null>((done) =>
    canvas.toBlob(done, "image/webp", 0.9),
  );
  if (!blob) throw new Error("the picture could not be saved");
  return new File([blob], editedName(name, blob.type), { type: blob.type });
}
