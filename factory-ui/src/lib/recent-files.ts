import { useReadExplainer } from "@/lib/explainers";
import { useCallback, useSyncExternalStore } from "react";
import { FILE_KINDS, type ViewKind } from "@/lib/front-desk";
import { notePathOf } from "@/lib/notes";
import { useStaff } from "@/lib/staff";
import { createPersonStore } from "./person-store";

/** A file opened on the Front desk page: a note in the notes viewer, or a posted card file in the media viewer. */
export type RecentFile =
  | { kind: "note"; path: string; at: string }
  | {
      kind: "file";
      id: string;
      name: string;
      media: ViewKind;
      at: string;
    };

// kept in this browser, apart for each signed-in person, so whoever signs in here next never sees another's list: the
// service never learns what was opened, and the list is a convenience, so a private window or blocked storage shows none
const MAX = 20;
const none: RecentFile[] = [];

export const recentKey = (f: RecentFile) =>
  f.kind === "note" ? `note:${f.path}` : `file:${f.id}`;

const MEDIA = new Set<string>(FILE_KINDS);
// a posted file's id, as the service names it; never "." or ".."
const FILE_ID = /^[\w-][\w.-]{0,63}$/;

function valid(f: unknown): f is RecentFile {
  if (!f || typeof f !== "object") return false;
  const r = f as Record<string, unknown>;
  if (typeof r.at !== "string") return false;
  // only what the page itself could have opened: a note path the chat's links allow, a posted file's id
  if (r.kind === "note")
    return (
      typeof r.path === "string" &&
      notePathOf(`~/factory-notes/${r.path}`) === r.path
    );
  return (
    r.kind === "file" &&
    typeof r.id === "string" &&
    FILE_ID.test(r.id) &&
    typeof r.name === "string" &&
    MEDIA.has(r.media as string)
  );
}

const { read, write, subscribe } = createPersonStore({
  prefix: "fd-recent-files:",
  empty: none,
  keepUnstored: false,
  parse: (value) =>
    Array.isArray(value) ? value.filter(valid).slice(0, MAX) : [],
});

/** Puts a file at the top of this person's list, once. */
export function addRecent(who: string, f: RecentFile) {
  const k = recentKey(f);
  if (!valid(f)) return;
  write(who, [f, ...read(who).filter((x) => recentKey(x) !== k)].slice(0, MAX));
}

/** A person's list as stored now. */
export const readRecentFiles = read;

/** The signed-in person's files opened lately in this browser, newest first; none while the page renders on the server. */
export function useRecentFiles() {
  const who = useStaff()?.email;
  return useSyncExternalStore(
    subscribe,
    () => (who ? read(who) : none),
    () => none,
  );
}

/** Adds a file to the signed-in person's list; nothing on the sign-in pages. */
export function useAddRecent() {
  const who = useStaff()?.email;
  const readExplainer = useReadExplainer();
  return useCallback(
    (f: RecentFile) => {
      if (!who) return;
      addRecent(who, f);
      // every opening of a posted file passes here, so this is where an explainer counts as opened
      if (f.kind === "file") readExplainer(f.id, f.media);
    },
    [who, readExplainer],
  );
}
