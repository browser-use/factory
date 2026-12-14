import {
  type DehydratedState,
  dehydrate,
  hydrate,
  type Query,
  type QueryClient,
} from "@tanstack/react-query";
import { loadedEntry } from "./reload-on-deploy";

// Serialized size per payload object; refetches that change nothing keep the same object, so each is measured once.
const measured = new WeakMap<object, number>();
function sizeOf(data: unknown) {
  if (typeof data !== "object" || !data) return JSON.stringify(data).length;
  const known = measured.get(data);
  if (known !== undefined) return known;
  const n = JSON.stringify(data).length;
  measured.set(data, n);
  return n;
}

// An infinite read is kept as its first page, so a restore refetches one page, not every page scrolled through.
export function firstPage(data: unknown) {
  const d = data as { pages?: unknown; pageParams?: unknown } | null;
  return d && Array.isArray(d.pages) && Array.isArray(d.pageParams)
    ? { pages: d.pages.slice(0, 1), pageParams: d.pageParams.slice(0, 1) }
    : data;
}

/** Queries still showing the copy restored from IndexedDB; a fresh read or seed removes them (nav "updating" mark). */
export const fromDisk = new WeakSet<Query>();

const DB = "kx-query-cache";
const STORE = "q";
export const PERSIST_MAX_AGE = 24 * 3600_000;
// The Front desk shows its last task list at once while the refresh runs; an older list is not worth showing.
const TASKS_KEY = "front-desk-tasks";
const TASKS_MAX_AGE = 3600_000;
// The chat's newest page (an infinite read keeps its first page): an open draws the last chat at once (web-desk-light)
const CHAT_KEY = "front-desk-conversation";
// Restore deserializes every record on the main thread before a cached page paints, so the total stays small.
const BUDGET = 12 << 20;
const MAX_RECORD = 2 << 20;
// A new client build drops the store, so new code never renders a payload shape it was not built for.
const BUSTER = loadedEntry() ?? "dev";

type Rec = {
  hash: string;
  who: string;
  buster: string;
  at: number;
  size: number;
  q: DehydratedState["queries"][number];
};

let opening: Promise<IDBDatabase> | undefined;
function db() {
  opening ??= new Promise<IDBDatabase>((resolve, reject) => {
    const r = indexedDB.open(DB, 1);
    r.onupgradeneeded = () =>
      r.result.createObjectStore(STORE, { keyPath: "hash" });
    r.onsuccess = () => resolve(r.result);
    r.onerror = () => reject(r.error);
    r.onblocked = () => reject(new Error("IndexedDB blocked"));
  });
  opening.catch(() => {
    opening = undefined;
  });
  return opening;
}

async function run<T>(
  mode: IDBTransactionMode,
  fn: (s: IDBObjectStore) => IDBRequest<T> | undefined,
): Promise<T | undefined> {
  const d = await db();
  return new Promise((resolve, reject) => {
    const t = d.transaction(STORE, mode);
    const req = fn(t.objectStore(STORE));
    t.oncomplete = () => resolve(req?.result);
    t.onerror = t.onabort = () => reject(t.error);
  });
}

const readAll = async () =>
  ((await run("readonly", (s) => s.getAll())) ?? []) as Rec[];
// Started when the bundle loads, so the read overlaps hydration instead of following it.
let early =
  typeof window === "undefined" ? undefined : readAll().catch(() => []);

// Set by a clear (sign-out, quota) here or in another tab, so no tab writes the old session's reads back.
let frozen = false;
const peers =
  typeof BroadcastChannel === "undefined"
    ? undefined
    : new BroadcastChannel(DB);
if (peers)
  peers.onmessage = () => {
    frozen = true;
  };

// Bounded, so a stuck IndexedDB can never hold up sign-out.
export async function clearPersisted(everyTab = true) {
  frozen = true;
  if (everyTab) peers?.postMessage("clear");
  await Promise.race([
    run("readwrite", (s) => s.clear()).catch(() => {}),
    new Promise((r) => setTimeout(r, 500)),
  ]);
}

// Only the KPI reads, /u lookups, the Front desk's task list and chat's newest page, the factory's docs and reads marked meta.persist (instant.ts); admin panels (keys, members, sessions) never touch disk. The ~15 MB search
// index is left out: measuring it alone would stall the main thread. A live read lands in the page's own reads, which persist.
export function persistable(q: Query, who: string) {
  const k = q.queryKey;
  return (
    q.state.status === "success" &&
    q.state.data !== undefined &&
    k[1] === who &&
    ((k[2] === "kpi" && k[3] !== "user-search" && k[3] !== "search-index") ||
      k[2] === "user-page" ||
      k[2] === "factory-docs" ||
      k[2] === "factory-doc" ||
      k[2] === TASKS_KEY ||
      k[2] === CHAT_KEY ||
      q.meta?.persist === true)
  );
}

/** Restores who's cached reads from IndexedDB, then mirrors every successful read back; returns the unsubscribe. */
export function persistQueries(
  qc: QueryClient,
  who: string,
  onRestored: () => void,
) {
  frozen = false;
  let live = true;
  let restored = false;
  const finish = () => {
    if (live && !restored) onRestored();
    restored = true;
  };
  // A hung IndexedDB must not hold queries back; a late restore still only fills older entries.
  const guard = setTimeout(finish, 400);
  const sizes = new Map<string, { at: number; size: number }>();
  const dirty = new Set<string>();
  let timer: ReturnType<typeof setTimeout> | undefined;

  const flush = async () => {
    timer = undefined;
    if (!dirty.size || frozen) return;
    const hashes = new Set(dirty);
    dirty.clear();
    const recs: Rec[] = [];
    const evict: string[] = [];
    for (const q of dehydrate(qc, {
      shouldDehydrateQuery: (x) =>
        hashes.has(x.queryHash) && persistable(x, who),
    }).queries) {
      const data = firstPage(q.state.data);
      const size = sizeOf(data);
      // too big to keep: the copy on disk is older than what the page shows, so it goes too
      if (size > MAX_RECORD) {
        sizes.delete(q.queryHash);
        evict.push(q.queryHash);
        continue;
      }
      recs.push({
        hash: q.queryHash,
        who,
        buster: BUSTER,
        at: q.state.dataUpdatedAt,
        size,
        q: { ...q, state: { ...q.state, data } },
      });
      sizes.set(q.queryHash, { at: q.state.dataUpdatedAt, size });
    }
    // Newest first; whatever falls past the budget is evicted.
    let total = 0;
    for (const [h, m] of [...sizes].sort((a, b) => b[1].at - a[1].at)) {
      total += m.size;
      if (total > BUDGET) evict.push(h);
    }
    for (const h of evict) sizes.delete(h);
    try {
      await run("readwrite", (s) => {
        // Re-checked once the transaction opens: awaiting the database can let a clear land first.
        if (frozen) return undefined;
        for (const r of recs) if (sizes.has(r.hash)) s.put(r);
        for (const h of evict) s.delete(h);
        return undefined;
      });
    } catch {
      // Quota or a broken store: drop it rather than keep a half-written cache.
      sizes.clear();
      await clearPersisted(false);
    }
  };
  const mark = (hash: string) => {
    dirty.add(hash);
    timer ??= setTimeout(() => void flush(), 1000);
  };
  const onHide = () => {
    if (timer) clearTimeout(timer);
    void flush();
  };

  let unsub = () => {};
  void (async () => {
    try {
      const all = await (early ?? readAll());
      early = undefined;
      const now = Date.now();
      const keep: Rec[] = [];
      const drop: string[] = [];
      let total = 0;
      // Newest first, so several tabs writing past the budget cannot grow the next restore.
      for (const r of all.sort((a, b) => b.at - a.at)) {
        const ok =
          r.who === who &&
          r.buster === BUSTER &&
          now - r.at <
            (r.q.queryKey[2] === TASKS_KEY ? TASKS_MAX_AGE : PERSIST_MAX_AGE) &&
          total + r.size <= BUDGET;
        if (ok) {
          total += r.size;
          keep.push(r);
        } else drop.push(r.hash);
      }
      // Another account's or another build's records are deleted, never shown.
      if (drop.length)
        void run("readwrite", (s) => {
          for (const h of drop) s.delete(h);
          return undefined;
        }).catch(() => {});
      if (!live) return;
      hydrate(
        qc,
        { mutations: [], queries: keep.map((r) => r.q) },
        { defaultOptions: { queries: { gcTime: PERSIST_MAX_AGE } } },
      );
      for (const r of keep) {
        sizes.set(r.hash, { at: r.at, size: r.size });
        const q = qc.getQueryCache().get(r.hash);
        // Only copies over a minute old earn the mark; seconds-old live counters refresh silently.
        if (q?.state.dataUpdatedAt === r.at && now - r.at > 60_000)
          fromDisk.add(q);
        // however young, a copy from disk is read again when the page mounts it: a reload always refreshes
        if (q?.state.dataUpdatedAt === r.at) q.invalidate();
      }
    } catch {}
    if (!live) return;
    clearTimeout(guard);
    finish();
    // Reads that landed before the restore (server-rendered seeds) are written now.
    for (const q of qc.getQueryCache().getAll())
      if (
        persistable(q, who) &&
        (sizes.get(q.queryHash)?.at ?? 0) < q.state.dataUpdatedAt
      )
        mark(q.queryHash);
    unsub = qc.getQueryCache().subscribe((e) => {
      if (e.type === "updated" && e.action.type === "success")
        fromDisk.delete(e.query);
      if (
        (e.type === "added" ||
          (e.type === "updated" && e.action.type === "success")) &&
        persistable(e.query, who)
      )
        mark(e.query.queryHash);
    });
    addEventListener("pagehide", onHide);
  })();

  return () => {
    live = false;
    clearTimeout(guard);
    if (timer) clearTimeout(timer);
    unsub();
    removeEventListener("pagehide", onHide);
  };
}
