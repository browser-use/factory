import { finished, working } from "@/components/factory/TaskFilter";
import { inConversation } from "@/lib/chat-rows";
import type { ChatItem, Task } from "@/lib/front-desk";
import { useFolder } from "@/lib/folders";
import { waitingName } from "@/lib/thread-state";

/** The filter list's filters, worked out from each line's task, never from a state a desk sets: Waiting for
 * me only while the task has an open card, then Working, Waiting on others and Done as the task list groups them;
 * a line with no task is Uncategorized. */
export type ChatFilter =
  | "waiting"
  | "working"
  | "others"
  | "loop"
  | "done"
  | "uncategorized";

export const CHAT_FILTERS: { key: ChatFilter; label: string }[] = [
  { key: "waiting", label: "Waiting for me" },
  { key: "working", label: "Working" },
  { key: "others", label: "Waiting on others" },
  { key: "loop", label: "Loops" },
  { key: "done", label: "Done" },
  { key: "uncategorized", label: "Uncategorized" },
];

/** Whether a filter is on: the person's own choice, else everything but Done. */
export const filterOn = (key: ChatFilter, chosen: boolean | undefined) =>
  chosen ?? key !== "done";

/** The filter a task falls under; a task the tracker no longer lists is done; a loop is one its desk tagged so (summary,
 * the desk's [state: loop]). */
export function taskFilter(
  task: Task | undefined,
  openCard: boolean,
  summary?: string,
): Exclude<ChatFilter, "uncategorized"> {
  if (openCard) return "waiting";
  if (!task || finished(task)) return "done";
  if (summary === "loop") return "loop";
  return working(task) ? "working" : "others";
}

/** The filter of each line, from the tasks and the tasks with an open card. */
export function lineFilter(
  tasks: Task[],
  cardTasks: ReadonlySet<string>,
  states: ReadonlyMap<string, string> = new Map(),
): (it: Pick<ChatItem, "task">) => ChatFilter {
  const byId = new Map(tasks.map((t) => [t.id, t]));
  return (it) =>
    it.task
      ? taskFilter(
          byId.get(it.task),
          cardTasks.has(it.task),
          states.get(it.task),
        )
      : "uncategorized";
}

/** Conversation messages always show; filters pick the remaining service lines and tidied replies. */
export const filterShows = (
  it: ChatItem,
  on: (key: ChatFilter) => boolean,
  filterOf: (it: ChatItem) => ChatFilter,
) => inConversation(it) || on(filterOf(it));

/** Each filter's count of tasks; Uncategorized counts none. */
export function filterCounts(
  tasks: Task[],
  cardTasks: ReadonlySet<string>,
  states: ReadonlyMap<string, string> = new Map(),
): Partial<Record<ChatFilter, number>> {
  const n: Partial<Record<ChatFilter, number>> = {
    waiting: 0,
    working: 0,
    others: 0,
    loop: 0,
    done: 0,
  };
  for (const t of tasks) {
    const key = taskFilter(t, cardTasks.has(t.id), states.get(t.id));
    n[key] = (n[key] ?? 0) + 1;
  }
  return n;
}

/** Which filters this person has on, kept per person in this browser (lib/folders.ts). */
export function useChatFilters(who: string) {
  const chosen = {
    waiting: useFolder(who, "filter:waiting"),
    working: useFolder(who, "filter:working"),
    others: useFolder(who, "filter:others"),
    loop: useFolder(who, "filter:loop"),
    done: useFolder(who, "filter:done"),
    uncategorized: useFolder(who, "filter:uncategorized"),
  };
  return {
    on: (key: ChatFilter) => filterOn(key, chosen[key][0]),
    set: (key: ChatFilter, o: boolean) => chosen[key][1](o),
  };
}

/** Whom the tasks under Waiting on others wait on, each once, as their desks tagged it: the filter names them ("Waiting on
 * others · the user"). */
export function waitingNames(
  tasks: Task[],
  cardTasks: ReadonlySet<string>,
  states: ReadonlyMap<string, string>,
) {
  const names = tasks
    .filter(
      (t) => taskFilter(t, cardTasks.has(t.id), states.get(t.id)) === "others",
    )
    .map((t) => waitingName(states.get(t.id)))
    .filter((n): n is string => !!n);
  return [...new Set(names)];
}

const NO_MORE: Record<ChatFilter, string> = {
  waiting: "No more waiting threads",
  working: "No more working threads",
  others: "No more threads waiting on others",
  loop: "No more loops",
  done: "No more done threads",
  uncategorized: "No more uncategorized messages",
};

/** What the chat says once every match is loaded, named for the one filter on. */
export function noMoreLabel(on: (key: ChatFilter) => boolean): string {
  const keys = CHAT_FILTERS.filter((f) => on(f.key));
  return keys.length === 1 ? NO_MORE[keys[0].key] : "No more matching threads";
}
