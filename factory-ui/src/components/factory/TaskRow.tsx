import { Search } from "lucide-react";
import type { RefObject } from "react";
import { Input } from "@/components/ui/input";
import { proseAgo, shortAgo } from "@/lib/ago";
import { nowLine, type Task } from "@/lib/front-desk";
import { localDate } from "@/lib/time-zone";
import { cn } from "@/lib/utils";
import { glyphState, TaskGlyph } from "./TaskGlyph";
import { CrossFade, rowMotion } from "./TaskListMotion";

export function TaskRow({
  task: t,
  onSelect,
  waiting,
  now,
  entering,
  leaving,
  clamp = false,
}: {
  task: Task;
  onSelect: (task: Task) => void;
  waiting: ReadonlyMap<string, string>;
  now: Date;
  entering: boolean;
  leaving: boolean;
  /** In a card: the heading keeps two lines instead of one. */
  clamp?: boolean;
}) {
  const needsYou = waiting.has(t.id);
  // a task waiting on this person reads as its card's question, with the task's name below it (its folder says Waiting on
  // you)
  const question = waiting.get(t.id) || undefined;
  const closed = t.state === "done" || t.state === "cancelled";
  const updated = Date.parse(t.updated);
  // after a week the date reads better than a count of days; the year shows only when it is not this year
  const updatedLabel = !updated
    ? ""
    : now.getTime() - updated >= 7 * 86_400_000
      ? localDate(updated, now)
      : shortAgo(updated, now.getTime());
  const finished = Date.parse(t.timing?.done_at ?? t.updated);
  const step = { building: "Building", testing: "Testing", deployed: "Live" }[
    t.step
  ];
  const status =
    nowLine(t) ||
    (closed
      ? `${t.state === "cancelled" ? "Cancelled" : "Finished"} ${finished ? proseAgo(finished, now.getTime()) : "never"}`
      : t.state === "running" && t.thread !== "waiting"
        ? step
        : "");
  // the line says the state itself only for a closed task with no status of its own (Finished, Cancelled)
  const stateWritten = closed && !nowLine(t) && !question;
  // words, not pills: on a phone P1 stays because it means a customer is hit; a computer leaves priority to the list's
  // area folders and order. P2 to P5 are left to the list order everywhere
  const p1 = t.priority === "P1";
  // the step shows on every running task, before its own line (the user: Progress shows each task's state and step)
  const stepShown =
    !closed && t.state === "running" && step && status !== step ? step : "";
  const rest = question
    ? t.title
    : [stepShown, status].filter(Boolean).join(" · ");
  const line = [p1 ? "P1" : "", rest].filter(Boolean).join(" · ");
  return (
    <button
      type="button"
      onClick={() => onSelect(t)}
      // the row reads as its title and state; what a tap does is its description
      title="Ask Front desk about it"
      className={cn(
        "flex w-full min-w-0 flex-col gap-[var(--fd-task-row-gap)] rounded-[var(--fd-radius-md)] px-3 py-[var(--fd-task-row-py)] text-left fd-press hover:bg-sidebar-accent/60 active:bg-sidebar-accent",
        rowMotion(entering, leaving),
      )}
    >
      <span className="flex w-full min-w-0 items-center gap-2.5">
        {/* named only where the line below doesn't already say it */}
        <TaskGlyph
          id={t.id}
          state={glyphState(t, needsYou)}
          needsYou={needsYou}
          decorative={stateWritten}
        />
        <span
          dir="auto"
          title={question ?? t.title}
          className={cn(
            "min-w-0 flex-1 text-[length:var(--fd-task-title)] font-medium text-foreground",
            clamp ? "line-clamp-2 min-h-[2lh]" : "truncate",
          )}
        >
          {question ?? t.title}
        </span>
        <span className="shrink-0 text-[length:var(--fd-text-xs)] tabular-nums text-muted-foreground">
          {updatedLabel}
        </span>
      </span>
      <span className="w-full min-w-0 pl-[1.625rem]">
        <CrossFade
          value={line}
          className="w-full text-[length:var(--fd-task-status)] text-muted-foreground"
          innerClassName="min-w-0 truncate"
        >
          <span dir="auto" title={line || undefined}>
            {p1 ? (
              <span className="md:hidden">{rest ? "P1 · " : "P1"}</span>
            ) : null}
            {rest || "\u00a0"}
          </span>
        </CrossFade>
      </span>
    </button>
  );
}

export function TaskTools({
  query,
  onQuery,
  inputRef,
  className,
}: {
  query: string;
  onQuery: (value: string) => void;
  inputRef?: RefObject<HTMLInputElement | null>;
  className?: string;
}) {
  return (
    <div
      className={cn(
        "flex flex-col gap-2 border-b border-border px-4 pb-3",
        className,
      )}
    >
      <div className="relative">
        <Search
          aria-hidden="true"
          className="pointer-events-none absolute left-3 top-1/2 size-4 -translate-y-1/2 text-muted-foreground"
        />
        <Input
          ref={inputRef}
          value={query}
          onChange={(e) => onQuery(e.target.value)}
          type="search"
          enterKeyHint="search"
          autoCapitalize="none"
          autoCorrect="off"
          placeholder="Search tasks"
          aria-label="Search tasks"
          className="pl-9"
        />
      </div>
    </div>
  );
}
