import { Toggle } from "@ui-sdk/react/toggle";
import { Check } from "lucide-react";
import { useId } from "react";
import {
  CHAT_FILTERS,
  filterCounts,
  useChatFilters,
  waitingNames,
} from "@/lib/chat-filters";
import { useStaff } from "@/lib/staff";
import { summaryStates } from "@/lib/thread-state";
import { cn } from "@/lib/utils";
import type { PanelContext } from "./context";

/** Which lines the main chat shows: one row per filter with a check while it is on and its count of tasks; several can be
 * on at once, kept per person. */
export function Filters({
  ctx,
  className,
}: {
  ctx: PanelContext;
  /** In the phone menu the rows line up with the menu's own (task fd-the user-phone-filters). */
  className?: string;
}) {
  const who = useStaff()?.email.toLowerCase().trim() ?? "";
  const filters = useChatFilters(who);
  const states = summaryStates(ctx.chat.conv.data?.pages ?? []);
  const counts = filterCounts(ctx.tasks, ctx.cardTasks, states);
  const waiting = waitingNames(ctx.tasks, ctx.cardTasks, states);
  // the phone menu shows a second list over the task list's, so each labels itself
  const heading = useId();
  return (
    <section
      aria-labelledby={heading}
      className={cn("px-2 py-2 max-md:px-[var(--phone-gutter)]", className)}
    >
      <h2
        id={heading}
        className="px-2 pb-1 text-[length:var(--fd-text-xs)] font-medium text-muted-foreground max-md:px-3 max-md:text-[length:var(--phone-small)]"
      >
        Show
      </h2>
      <ul className="flex flex-col gap-px">
        {CHAT_FILTERS.map((f) => {
          const on = filters.on(f.key);
          return (
            <li key={f.key}>
              <Toggle
                pressed={on}
                onPressedChange={(pressed) => filters.set(f.key, pressed)}
                className={cn(
                  "fd-press flex h-8 w-full items-center gap-2 rounded-md px-2 text-left text-[length:var(--fd-text-sm)] outline-none hover:bg-accent/50 focus-visible:ring-2 focus-visible:ring-ring max-md:h-[var(--phone-row)] max-md:gap-3 max-md:rounded-xl max-md:px-3 max-md:text-[length:var(--phone-ui)]",
                  on ? "text-foreground" : "text-muted-foreground",
                )}
              >
                <Check
                  aria-hidden
                  strokeWidth={2}
                  className={cn(
                    "size-4 shrink-0 transition-opacity duration-100 max-md:size-[var(--phone-icon)]",
                    on ? "opacity-100" : "opacity-0",
                  )}
                />
                <span className="min-w-0 flex-1 truncate">
                  {f.label}
                  {f.key === "others" && waiting.length ? (
                    <span className="text-muted-foreground">
                      {" · "}
                      {waiting.join(", ")}
                    </span>
                  ) : null}
                </span>
                <span className="shrink-0 tabular-nums text-muted-foreground">
                  {counts[f.key]}
                </span>
              </Toggle>
            </li>
          );
        })}
      </ul>
    </section>
  );
}
