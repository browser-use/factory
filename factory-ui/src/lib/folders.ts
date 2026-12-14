import { useCallback, useSyncExternalStore } from "react";
import { createPersonStore } from "./person-store";

// the Front desk choices each person makes in their own layout (which of the chat's filters they keep on, whether the task
// list shows the done tasks they have read), kept in this browser apart for each
// signed-in person, so a desk switch or a reload keeps them and whoever signs in here next starts from the defaults;
// a private window or blocked storage just shows the defaults
const none: Record<string, boolean> = {};
const { read, write, subscribe } = createPersonStore({
  prefix: "fd-folders:",
  empty: none,
  parse(value) {
    const open: Record<string, boolean> = {};
    if (value && typeof value === "object" && !Array.isArray(value))
      for (const [key, choice] of Object.entries(value))
        if (typeof choice === "boolean") open[key] = choice;
    return open;
  },
});

/** Whether this person last left the folder open; undefined when they never chose, or nobody is signed in. */
export const folderOpen = (who: string, title: string): boolean | undefined =>
  (who ? read(who) : none)[title];

/** Keeps this person's choice for the folder; on a page that can't store it, the choice lasts until a reload. */
export function keepFolder(who: string, title: string, open: boolean) {
  if (!who) return;
  write(who, { ...read(who), [title]: open });
}

/** The person's choice for one folder, and a way to change it; the server renders no choice. */
export function useFolder(who: string, title: string) {
  const open = useSyncExternalStore(
    subscribe,
    () => folderOpen(who, title),
    () => undefined,
  );
  const keep = useCallback(
    (o: boolean) => keepFolder(who, title, o),
    [who, title],
  );
  return [open, keep] as const;
}
