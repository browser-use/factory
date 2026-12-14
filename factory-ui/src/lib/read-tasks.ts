import { useSyncExternalStore } from "react";
import { createPersonStore } from "./person-store";

// The finished tasks each person has opened, with the update they were opened at, kept in this browser apart for each
// signed-in person, so the task list can hide the done tasks they have read. A task that
// changes after it was opened counts as unread again. A private window or blocked storage reads as nothing read.
/** The most tasks kept per person; the oldest marks go first. */
const KEEP = 500;
const none: Record<string, string> = {};
const { read, write, subscribe } = createPersonStore({
  prefix: "fd-read-tasks:",
  empty: none,
  parse(value) {
    const marks: Record<string, string> = {};
    if (value && typeof value === "object" && !Array.isArray(value))
      for (const [id, at] of Object.entries(value))
        if (typeof at === "string") marks[id] = at;
    return marks;
  },
});

/** The person's marks, task id to the update it was opened at. */
export const readAll = (who: string) => (who ? read(who) : none);

/** Whether the person has opened the task since its last update. */
export const taskRead = (
  read: Record<string, string>,
  t: { id: string; updated: string },
) => Object.hasOwn(read, t.id) && later(read[t.id], t.updated) >= 0;

/** Orders two service times: as instants, then by the nanoseconds a millisecond hides (Go trims trailing zeros, so
 * "…:00Z" and "…:00.1Z" don't order as text). */
const later = (a: string, b: string) => {
  const d = Date.parse(a) - Date.parse(b);
  // a mark or update that is not a time never reads as read
  if (Number.isNaN(d)) return -1;
  return d || nanos(a).localeCompare(nanos(b));
};
const nanos = (at: string) => (at.match(/\.(\d+)/)?.[1] ?? "").padEnd(9, "0");

/** Marks the task read at its update; on a page that can't store it, the mark lasts until a reload. */
export function markTaskRead(who: string, id: string, updated: string) {
  const was = readAll(who);
  if (!who || was[id] === updated) return;
  const { [id]: _, ...rest } = was;
  const next = Object.fromEntries(
    [...Object.entries(rest), [id, updated] as const].slice(-KEEP),
  );
  write(who, next);
}

/** The person's read marks; the server renders none. */
export const useReadTasks = (who: string) =>
  useSyncExternalStore(
    subscribe,
    () => readAll(who),
    () => none,
  );
