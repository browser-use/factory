import { type TaskImage, withFileAbout } from "@/lib/front-desk";
import { pageParams, parsePage, parseText } from "@/lib/paging";

/** The Artifacts page's tabs, as the Front desk service names them; a file can be in more than one. */
export const ARTIFACT_TABS = [
  ["all", "All"],
  ["approvals", "Approvals"],
  ["explainers", "Explainers and reports"],
  ["mockups", "Mock-ups"],
  ["pdfs", "PDFs"],
  ["media", "Media"],
] as const;
export type ArtifactTab = (typeof ARTIFACT_TABS)[number][0];

/** An approval's answer, as the page shows it. */
export type ArtifactState =
  | "open"
  | "approved"
  | "changes"
  | "replaced"
  | "closed"
  | "done"
  | "backlog";

/** One card of an artifact, or one re-posted file; n counts from 1. */
export type ArtifactVersion = {
  n: number;
  at: string;
  /** What the card says changed since the version before. */
  changes?: string;
  card?: string;
  files: TaskImage[];
};

/** One artifact: its newest version's first file, and every version, newest first. The bytes come from /task-images/{id}. */
export type Artifact = TaskImage & {
  task: string;
  task_title: string;
  /** The card's title, or the task's title and the file's label. */
  title: string;
  card?: string;
  state?: ArtifactState;
  versions: ArtifactVersion[];
};

export type ArtifactPage = {
  total: number;
  counts: Partial<Record<ArtifactTab, number>>;
  items: Artifact[];
};

// divides into rows of one, two, three and four
export const ARTIFACT_PAGE_SIZE = 48;
// the service caps a search at 200 bytes of UTF-8
const MAX_Q = 200;
const utf8 = new TextEncoder();

/** Cuts a search to the service's byte limit, never inside a character, in one pass. */
const capBytes = (q: string) => {
  let bytes = 0;
  let out = "";
  for (const ch of q) {
    bytes += utf8.encode(ch).length;
    if (bytes > MAX_Q) break;
    out += ch;
  }
  return out;
};

export type ArtifactSearch = {
  /** A file to open in the viewer: what a shared link carries. */
  a?: string;
  tab?: Exclude<ArtifactTab, "all">;
  q?: string;
  page?: number;
  view?: "list";
};

export type ArtifactQuery = {
  tab: ArtifactTab;
  q: string;
  page: number;
  view: "grid" | "list";
};

const FILE_ID = /^[\w.-]{1,64}$/;

export const parseArtifactSearch = (
  s: Record<string, unknown>,
): ArtifactSearch => {
  const q = capBytes(parseText(s.q));
  const tab = ARTIFACT_TABS.find(([t]) => t !== "all" && t === s.tab)?.[0];
  return {
    a: typeof s.a === "string" && FILE_ID.test(s.a) ? s.a : undefined,
    tab: tab === "all" ? undefined : tab,
    q: q || undefined,
    page: parsePage(s.page, 10_000),
    view: s.view === "list" ? "list" : undefined,
  };
};

export const artifactQuery = (s: ArtifactSearch): ArtifactQuery => ({
  tab: s.tab ?? "all",
  q: s.q ?? "",
  page: s.page ?? 1,
  view: s.view ?? "grid",
});

// the view is drawn from the same page, so it stays out of the key
export const artifactKey = (q: ArtifactQuery) =>
  ["factory-artifacts", q.tab, q.q, q.page] as const;

export const artifactParams = (q: ArtifactQuery) => {
  const p = new URLSearchParams({
    tab: q.tab,
    ...pageParams(q.page, ARTIFACT_PAGE_SIZE),
  });
  if (q.q) p.set("q", q.q);
  return p;
};

export const artifactsPath = (q: ArtifactQuery) =>
  `/admin/factory/front-desk/artifacts?${artifactParams(q)}`;

/** The artifact that holds a file, with every version. */
export const artifactPath = (id: string) =>
  `/admin/factory/front-desk/artifacts/${encodeURIComponent(id)}`;

/** The link that opens this file, at its version, for any signed-in teammate. */
export const artifactLink = (origin: string, id: string) =>
  `${origin}/factory/artifacts?a=${encodeURIComponent(id)}`;

/** An artifact as the service sent it; an older service sends no versions, so the file is its only one. */
export const normalizeArtifact = (a: Artifact): Artifact => {
  const file = withFileAbout(a);
  const versions = (Array.isArray(a.versions) ? a.versions : []).filter(
    (v) => Array.isArray(v?.files) && v.files.length,
  );
  return {
    ...file,
    versions: versions.length
      ? versions.map((v) => ({ ...v, files: v.files.map(withFileAbout) }))
      : [{ n: 1, at: a.at, card: a.card, files: [file] }],
  };
};

/** The service's reply, with anything missing filled, so an older service or an empty store still draws. */
export const normalizeArtifacts = (body: unknown): ArtifactPage => {
  const b = (body ?? {}) as Partial<ArtifactPage>;
  return {
    total: typeof b.total === "number" ? b.total : 0,
    counts: b.counts ?? {},
    items: Array.isArray(b.items) ? b.items.map(normalizeArtifact) : [],
  };
};
