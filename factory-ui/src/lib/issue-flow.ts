import type { IssueFlow, IssueWait, IssueWaits } from "@/lib/factory";

// The Issue flow section of Stats: how long open issues have been in progress or
// in review, which are stuck and what they wait on, and the weekly flow. Ages are days.

const DAY = 86_400_000;

/** Days without a state change after which an issue is stuck. */
export const STUCK_DAYS = { in_progress: 3, in_review: 2 } as const;
export type FlowState = keyof typeof STUCK_DAYS;
export const FLOW_STATES: FlowState[] = ["in_progress", "in_review"];

/** One bar of an age chart: its label, the days it starts at, and how many issues it holds. */
export type Bucket = { label: string; from: number; n: number };

const STATE_BUCKETS: Record<FlowState, number[]> = {
  in_progress: [0, 1, 2, 3],
  in_review: [0, 1, 2],
};

const label = (edges: number[], i: number) =>
  i === 0
    ? `<${edges[1]} d`
    : i === edges.length - 1
      ? `${edges[i]} d +`
      : `${edges[i]}–${edges[i + 1]} d`;

function buckets(edges: number[], days: number[]): Bucket[] {
  const out = edges.map((from, i) => ({ label: label(edges, i), from, n: 0 }));
  for (const d of days) {
    let i = edges.length - 1;
    while (i > 0 && d < edges[i]) i--;
    out[i].n++;
  }
  return out;
}

export const daysSince = (at: string, now: number) =>
  (now - Date.parse(at)) / DAY;

/** One state's ages: days in the state, unknown for issues only shown in review by an open PR. */
export type StateAges = {
  state: FlowState;
  count: number;
  stuck: number;
  inState: Bucket[];
  unknown: number;
};

export function stateAges(
  f: IssueFlow,
  state: FlowState,
  now: number,
): StateAges {
  const xs = f.active.filter((i) => i.state === state);
  const inState = xs.flatMap((i) =>
    i.state_at ? [daysSince(i.state_at, now)] : [],
  );
  return {
    state,
    count: xs.length,
    stuck: inState.filter((d) => d > STUCK_DAYS[state]).length,
    inState: buckets(STATE_BUCKETS[state], inState),
    unknown: xs.length - inState.length,
  };
}

/** An issue with its time in its state against the state's limit; unknown when only an open PR shows it in review. */
export type Aged = {
  id: string;
  title: string;
  state: FlowState;
  days: number;
  limit: number;
  unknown?: boolean;
  wait?: IssueWait;
};

/** Every issue in progress or in review, furthest past its limit first; those with no known time in the state last. */
export function waitingList(
  f: IssueFlow,
  waits: IssueWaits | undefined,
  now: number,
): Aged[] {
  const aged = f.active.flatMap((i): Aged[] => {
    if (!(i.state in STUCK_DAYS)) return [];
    const state = i.state as FlowState;
    return [
      {
        id: i.id,
        title: i.title,
        state,
        days: i.state_at ? daysSince(i.state_at, now) : 0,
        limit: STUCK_DAYS[state],
        unknown: !i.state_at || undefined,
        wait: waits?.[i.id],
      },
    ];
  });
  return aged.sort(
    (a, b) =>
      Number(!!a.unknown) - Number(!!b.unknown) ||
      b.days / b.limit - a.days / a.limit,
  );
}

/** What open issues can wait on, in the order the bar shows them, with their legend words. */
export const WAIT_KINDS = [
  { on: "nobody", label: "Nobody" },
  { on: "you", label: "Your card" },
  { on: "teammate", label: "A teammate's card" },
  { on: "wait", label: "A named wait" },
  { on: "release", label: "Production release" },
  { on: "pr", label: "Open PR" },
  { on: "worker", label: "Worker" },
] as const;

/** How many of the issues in progress or in review wait on each kind; an issue no task works on waits on nobody. */
export function waitTally(f: IssueFlow, waits: IssueWaits) {
  const n = new Map<string, number>(WAIT_KINDS.map((k) => [k.on, 0]));
  for (const i of f.active) {
    const on = waits[i.id]?.on ?? "nobody";
    n.set(on, (n.get(on) ?? 0) + 1);
  }
  return WAIT_KINDS.map((k) => ({ ...k, n: n.get(k.on) ?? 0 }));
}

/** The weeks to draw: from the first with any issue opened or closed. Each says whether it starts before the history (its
 * changes are known only from each issue's latest state). */
export function flowWeeks(f: IssueFlow) {
  const first = f.weeks.findIndex((w) => w.opened || w.closed);
  const from = f.history_from ? Date.parse(f.history_from) : null;
  return (first < 0 ? [] : f.weeks.slice(first)).map((w) => ({
    ...w,
    noHistory: from == null || weekStartAt(w.start) < from,
  }));
}

/** The moment an IST week starts, from its Monday. */
const weekStartAt = (start: string) => Date.parse(`${start}T00:00:00+05:30`);

/** "1.7 d" for days. */
export const days = (d: number | null) =>
  d == null ? "-" : `${d.toFixed(1)} d`;
