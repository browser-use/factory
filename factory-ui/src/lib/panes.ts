import type { PostedFiles } from "@/lib/posted-files";

/**
 * The panes open beside the chat: any number of side chats and files, each its own tab, kept until he
 * closes it, after a refresh and in any browser. One list, in tab order, with the one on show and where each was
 * scrolled; the service keeps it per person and desk (factory_panes.go), this browser a copy for the first draw.
 */
export type Pane = { id: string; scroll?: number } & (
  | { kind: "side"; chat: string; title?: string }
  | { kind: "file"; files: PostedFiles }
  | { kind: "note"; path: string }
  /** File preview's recent files */
  | { kind: "recent" }
);

export type Panes = { open: Pane[]; focus: string };

export const MAX_PANES = 30;

/** Nothing saved: File preview, as before. */
export const RECENT: Pane = { id: "recent", kind: "recent" };
export const NO_PANES: Panes = { open: [RECENT], focus: RECENT.id };

const ID = /^[A-Za-z0-9_-]{1,64}$/;
const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

const str = (v: unknown, max = 500): v is string =>
  typeof v === "string" && v.length > 0 && v.length <= max;

function parsePane(v: unknown): Pane | null {
  if (!v || typeof v !== "object") return null;
  const p = v as Record<string, unknown>;
  if (!str(p.id) || !ID.test(p.id)) return null;
  const scroll =
    typeof p.scroll === "number" && Number.isFinite(p.scroll) && p.scroll > 0
      ? Math.round(p.scroll)
      : undefined;
  const base = { id: p.id, ...(scroll ? { scroll } : {}) };
  switch (p.kind) {
    case "side":
      return str(p.chat) && UUID.test(p.chat)
        ? {
            ...base,
            kind: "side",
            chat: p.chat,
            ...(str(p.title, 200) ? { title: p.title } : {}),
          }
        : null;
    case "file": {
      const f = p.files as Partial<PostedFiles> | undefined;
      return f &&
        str(f.key) &&
        typeof f.task === "string" &&
        typeof f.title === "string" &&
        typeof f.at === "string" &&
        Array.isArray(f.files)
        ? { ...base, kind: "file", files: f as PostedFiles }
        : null;
    }
    case "note":
      return str(p.path) ? { ...base, kind: "note", path: p.path } : null;
    case "recent":
      return { ...base, kind: "recent" };
  }
  return null;
}

/** What was saved, kept only where it still reads as panes: an unknown or broken one is left out, never shown. */
export function parsePanes(v: unknown): Panes | null {
  if (!v || typeof v !== "object") return null;
  const raw = v as { open?: unknown; focus?: unknown };
  if (!Array.isArray(raw.open)) return null;
  const seen = new Set<string>();
  const open: Pane[] = [];
  for (const item of raw.open) {
    const p = parsePane(item);
    if (!p || seen.has(p.id) || open.length === MAX_PANES) continue;
    seen.add(p.id);
    open.push(p);
  }
  const focus =
    typeof raw.focus === "string" && seen.has(raw.focus)
      ? raw.focus
      : (open[0]?.id ?? "");
  return { open, focus };
}

/** The same pane open already: a file by its chat line, a note by its path. */
const same = (a: Pane, b: Pane) =>
  a.kind === b.kind &&
  (a.kind === "recent" ||
    (a.kind === "file" && b.kind === "file" && a.files.key === b.files.key) ||
    (a.kind === "note" && b.kind === "note" && a.path === b.path) ||
    (a.kind === "side" && b.kind === "side" && a.chat === b.chat));

/** Opens a pane at the end, or shows the one already open. Past MAX_PANES tabs the oldest closes, as a browser with too
 * many would: thirty tabs is more than the bar can show. */
export function openPane(panes: Panes, pane: Pane): Panes {
  const had =
    panes.open.find((p) => same(p, pane)) ??
    // the same id: a pane taking new content in place, as the thread tab does for another task
    panes.open.find((p) => p.id === pane.id);
  if (had) {
    // a file opened again shows what it holds now; a pane given new content keeps its place
    const open =
      pane.kind === "file" || had.id === pane.id
        ? panes.open.map((p) => (p === had ? { ...pane, id: had.id } : p))
        : panes.open;
    return { open, focus: had.id };
  }
  let open = [...panes.open, pane];
  if (open.length > MAX_PANES) open = open.slice(open.length - MAX_PANES);
  return { open, focus: pane.id };
}

/** Closes a pane; the one on show goes to its right-hand neighbour, else its left. */
export function closePane(panes: Panes, id: string): Panes {
  const at = panes.open.findIndex((p) => p.id === id);
  if (at < 0) return panes;
  const open = panes.open.filter((p) => p.id !== id);
  const focus =
    panes.focus === id
      ? (open[Math.min(at, open.length - 1)]?.id ?? "")
      : panes.focus;
  return { open, focus };
}

export function focusPane(panes: Panes, id: string): Panes {
  return panes.open.some((p) => p.id === id) && panes.focus !== id
    ? { ...panes, focus: id }
    : panes;
}

export function setScroll(panes: Panes, id: string, scroll: number): Panes {
  const top = Math.max(0, Math.round(scroll));
  return {
    ...panes,
    open: panes.open.map((p) =>
      p.id === id ? { ...p, scroll: top || undefined } : p,
    ),
  };
}

export function setTitle(panes: Panes, id: string, title: string): Panes {
  const t = title.trim().slice(0, 200);
  return {
    ...panes,
    open: panes.open.map((p) =>
      p.id === id && p.kind === "side" && t && p.title !== t
        ? { ...p, title: t }
        : p,
    ),
  };
}

/** The service keeps each pane to this many bytes, and the whole list to MAX_SAVE_BYTES (factory_panes.go). */
export const MAX_PANE_BYTES = 8 << 10;
const MAX_SAVE_BYTES = 60 << 10;
const bytes = (p: Pane) => new TextEncoder().encode(JSON.stringify(p)).length;

/** What is saved: a file pane without its report's words (its chat row shows them), and any pane still too big for the
 * service left out, so one never stops the rest from being kept. */
export function forSaving(panes: Panes): Panes {
  const open = panes.open
    .map((p): Pane => {
      if (p.kind !== "file" || p.files.body === undefined) return p;
      const { body: _, ...files } = p.files;
      return { ...p, files };
    })
    .filter((p) => bytes(p) <= MAX_PANE_BYTES);
  // and the whole list within what the service takes, the oldest left out first (the one on show stays)
  let total = open.reduce((n, p) => n + bytes(p) + 1, 64);
  while (total > MAX_SAVE_BYTES && open.length > 1) {
    const at = open.findIndex((p) => p.id !== panes.focus);
    total -= bytes(open[at]) + 1;
    open.splice(at, 1);
  }
  const focus = open.some((p) => p.id === panes.focus)
    ? panes.focus
    : (open[0]?.id ?? "");
  return { open, focus };
}

export const newPaneId = () => crypto.randomUUID().replaceAll("-", "");
