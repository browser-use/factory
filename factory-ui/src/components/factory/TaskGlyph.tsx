import type { Task } from "@/lib/front-desk";
import { cn } from "@/lib/utils";

/** What a task's icon says, from its state and whether it waits for this person. */
export type GlyphState =
  | "needs"
  | "working"
  | "shipping"
  | "done"
  | "cancelled"
  | "waiting";

// six quiet hues (globals.css --fd-hue-0..5, darker on paper so the marks keep 3:1), one per task, so a task keeps its
// colour everywhere it shows
export function taskHue(id: string): string {
  let h = 0;
  for (let i = 0; i < id.length; i++) h = (h * 31 + id.charCodeAt(i)) >>> 0;
  return `var(--fd-hue-${h % 6})`;
}

export function glyphState(
  task: Pick<Task, "state" | "step" | "thread">,
  needsYou: boolean,
): GlyphState {
  // a closed task says so first, even with a card still open (its line still says Needs you)
  if (task.state === "cancelled") return "cancelled";
  if (task.state === "done") return "done";
  if (needsYou) return "needs";
  // a task row follows its folder: one waiting on others shows the waiting ring, whatever its step
  if (task.thread === "waiting" || task.state !== "running") return "waiting";
  return task.step === "building" ? "working" : "shipping";
}

const LABEL: Record<GlyphState, string> = {
  needs: "Needs you",
  working: "Working",
  shipping: "Shipping",
  done: "Done",
  cancelled: "Cancelled",
  waiting: "Waiting",
};

/**
 * A task's icon: a pebble in the task's own hue whose inner mark is its state. Still, like every icon in a row; orange
 * marks only a task that needs this person.
 */
export function TaskGlyph({
  id,
  state,
  needsYou = false,
  decorative = false,
  className,
}: {
  id: string;
  state: GlyphState;
  /** A card still waits on this person: the orange dot, even on a closed task. */
  needsYou?: boolean;
  /** The state is written beside it: hidden from screen readers. */
  decorative?: boolean;
  className?: string;
}) {
  // a cancelled task fades to grey: it no longer needs to be told apart
  const hue = state === "cancelled" ? "var(--muted-foreground)" : taskHue(id);
  return (
    <svg
      viewBox="0 0 16 16"
      aria-hidden={decorative || undefined}
      role={decorative ? undefined : "img"}
      aria-label={decorative ? undefined : LABEL[state]}
      data-glyph={state}
      className={cn("size-4 shrink-0 overflow-visible", className)}
      style={{ color: hue }}
      fill="none"
      stroke="currentColor"
      strokeWidth={1.5}
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      <circle
        cx="8"
        cy="8"
        r="6.25"
        opacity={state === "working" ? 0.35 : 1}
        fill={state === "needs" ? "currentColor" : "none"}
        fillOpacity={state === "needs" ? 0.22 : undefined}
      />
      {state === "working" ? (
        <path d="M8 1.75a6.25 6.25 0 0 1 6.25 6.25" />
      ) : null}
      {state === "shipping" ? (
        <path d="M8 10.8V5.4M5.7 7.6 8 5.3l2.3 2.3" />
      ) : null}
      {state === "done" ? <path d="m5.5 8.2 1.8 1.8 3.3-3.6" /> : null}
      {state === "cancelled" ? <path d="M5.5 8h5" /> : null}
      {state === "needs" || needsYou ? (
        <circle
          cx="14"
          cy="2"
          r="2.8"
          fill="var(--primary)"
          stroke="var(--sidebar)"
          strokeWidth={2}
        />
      ) : null}
    </svg>
  );
}
