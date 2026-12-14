import { factoryFileUrl } from "./factory-auth";
import { resolvePath } from "./resolve-path";

/** The notes viewer: one Markdown file under ~/factory-notes (blog drafts live in its content/ folder), opened from a
 * link in Front desk's chat and read or edited beside it. The Front desk service's /notes routes serve and save it, for
 * the user alone. */

export const notesPath = "/admin/factory/front-desk/notes";

/** A note as the service gives it; `unchanged` answers a poll at the time the page already has, without the text. */
export type Note = {
  path: string;
  text: string;
  modified: string;
  unchanged?: boolean;
};

export const noteKey = (path: string) => ["factory-note", path] as const;

/** A service time (UTC, as Go writes it) as text that sorts by time to the nanosecond: the fraction padded to nine digits. */
export const timeKey = (t: string) =>
  t.replace(/(?:\.(\d{1,9}))?Z$/, (_, f = "") => `.${f.padEnd(9, "0")}Z`);

/** How the chat names the notes folder. */
const ROOTS = ["~/factory-notes/", "/home/exedev/factory-notes/"];

/** The note a link or a code span in the chat names, as a path below ~/factory-notes, or null for anything else. The
 * service checks the path again; this only decides what opens in the viewer. */
export function notePathOf(s: string): string | null {
  let p = s.trim();
  try {
    p = decodeURI(p);
  } catch {
    return null;
  }
  const root = ROOTS.find((r) => p.startsWith(r));
  if (!root) return null;
  p = p.slice(root.length);
  if (p.length > 512 || !/\.md$/i.test(p) || /[\\\0?#]/.test(p)) return null;
  return p.split("/").some((seg) => seg === "" || seg.startsWith("."))
    ? null
    : p;
}

/** A picture a note shows, as a path below ~/factory-notes resolved against the note's folder: null for another site, an
 * absolute path, one that climbs out of the folder, or a type the service doesn't serve. */
export function noteImagePath(note: string, src: string): string | null {
  if (/^[a-z][a-z0-9+.-]*:/i.test(src) || /^[/\\]/.test(src)) return null;
  let rel: string;
  try {
    rel = decodeURIComponent(src.split(/[?#]/)[0]);
  } catch {
    return null;
  }
  if (rel.includes("\\")) return null;
  const p = resolvePath(rel, note.split("/").slice(0, -1));
  return p && /\.(svg|webp|png|jpe?g|gif)$/i.test(p) ? p : null;
}

/** A picture's address; the note's time names it, so a picture changed with the note shows again. */
export const noteImageUrl = (path: string, modified: string) =>
  factoryFileUrl(
    `${notesPath}/image?${new URLSearchParams({ path, v: modified })}`,
  );

/** The file's name, for a tab or a title. */
export const noteName = (path: string) => path.slice(path.lastIndexOf("/") + 1);

/** The part of `base` that `next` replaced, and what replaced it. */
function changed(base: string, next: string) {
  let start = 0;
  while (
    start < base.length &&
    start < next.length &&
    base[start] === next[start]
  )
    start++;
  let tail = 0;
  while (
    tail < base.length - start &&
    tail < next.length - start &&
    base[base.length - 1 - tail] === next[next.length - 1 - tail]
  )
    tail++;
  return {
    start,
    end: base.length - tail,
    text: next.slice(start, next.length - tail),
  };
}

/** Joins a change made on disk into the text being typed, both made from `base`: when they changed parts of it apart
 * from each other, both stay; when they touch, null, and the page asks which to keep. */
export function mergeNote(
  base: string,
  mine: string,
  disk: string,
): string | null {
  if (mine === base || mine === disk) return disk;
  if (disk === base) return mine;
  const a = changed(base, mine);
  const b = changed(base, disk);
  const [first, second] = a.start <= b.start ? [a, b] : [b, a];
  if (first.end < second.start)
    return (
      base.slice(0, first.start) +
      first.text +
      base.slice(first.end, second.start) +
      second.text +
      base.slice(second.end)
    );
  // the disk changed in several places around the typing: put the typing where its own words and their surroundings
  // are found, once, in the disk's text
  const before = base.slice(Math.max(0, a.start - ANCHOR), a.start);
  const old = base.slice(a.start, a.end);
  const after = base.slice(a.end, a.end + ANCHOR);
  const needle = before + old + after;
  const at = needle.trim() ? disk.indexOf(needle) : -1;
  if (at < 0 || disk.indexOf(needle, at + 1) >= 0) return null;
  const from = at + before.length;
  return disk.slice(0, from) + a.text + disk.slice(from + old.length);
}

/** How much text on each side places typing inside a text changed elsewhere. */
const ANCHOR = 40;

/** The service's answer with anything malformed refused. */
export function normalizeNote(body: unknown): Note {
  const b = (body ?? {}) as Partial<Note>;
  if (typeof b.path !== "string" || typeof b.modified !== "string")
    throw new Error("Malformed note");
  return {
    path: b.path,
    text: typeof b.text === "string" ? b.text : "",
    modified: b.modified,
    unchanged: b.unchanged === true,
  };
}
