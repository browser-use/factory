import { Meter, MeterIndicator, MeterTrack } from "@ui-sdk/react/meter";
import { Toggle, ToggleGroup } from "@ui-sdk/react/toggle";
import { type ReactNode, useEffect, useState } from "react";
import type { IssueFlow, IssueWaits } from "@/lib/factory";
import {
  type Aged,
  days,
  FLOW_STATES,
  flowWeeks,
  STUCK_DAYS,
  type StateAges,
  stateAges,
  waitingList,
  waitTally,
} from "@/lib/issue-flow";
import { dayMonth } from "@/lib/ist";
import { EmptyLine, ReadState } from "./Card";
import { Columns, FlowLines, type FlowWeek, ShareBar } from "./charts";
import { ScrollList } from "./ScrollList";

// The issue rows of Stats (task stats-cleanup): every open issue in progress or in review with what it waits on, in a
// card that scrolls; beside it the decisions. Below, days in state and the weekly flow, side by side at one height.
// Every chart is shadcn's (Recharts); colours are the page's tokens.

const STATE_WORDS = { in_progress: "In progress", in_review: "In review" };

/** What a wait is, on its chip and its filter. */
const WAIT_WORDS: Record<string, string> = {
  nobody: "Nobody",
  you: "Your card",
  teammate: "Teammate",
  wait: "Named wait",
  release: "Release",
  pr: "Open PR",
  worker: "Worker",
};
/** Status, not series: red when nobody is on it, purple when it waits on the user, one grey for every other hand. */
const waitColour = (on: string) =>
  on === "nobody"
    ? "var(--neg)"
    : on === "you"
      ? "var(--stage-6)"
      : "var(--t4)";

/** One query as this section takes it. */
type Q<T> = {
  data?: T;
  isError: boolean;
  error: Error | null;
  refetch?: () => void;
};

function WaitRow({ r, known }: { r: Aged; known: boolean }) {
  const on = r.wait?.on ?? "nobody";
  const state = r.state === "in_review" ? "review" : "progress";
  return (
    <>
      <span className="if-id">{r.id}</span>
      <span className="if-t">
        <span className="t" title={r.title}>
          {r.title}
        </span>
        <span className="if-sub">
          {/* a phone has no column for the wait: it leads the second line */}
          {known ? (
            <b className={`if-on-sub on-${on}`}>{WAIT_WORDS[on]} </b>
          ) : null}
          {r.wait?.detail ?? ""}
        </span>
      </span>
      {known ? (
        <span className={`if-on on-${on}`}>{WAIT_WORDS[on]}</span>
      ) : (
        <span className="if-on" />
      )}
      <span className="if-st">
        {r.state === "in_review" ? "Review" : "Progress"}
      </span>
      <Meter
        className="if-meter"
        value={r.unknown ? 0 : Math.min(r.days, r.limit)}
        max={r.limit}
        aria-label={
          r.unknown
            ? `time in ${state} unknown`
            : `${r.days.toFixed(1)} of ${r.limit} days in ${state}`
        }
      >
        <MeterTrack className="if-track">
          <MeterIndicator />
        </MeterTrack>
      </Meter>
      <span className="if-dv">
        {r.unknown ? "unknown" : `${r.days.toFixed(1)} / ${r.limit} d`}
      </span>
    </>
  );
}

/** Every issue in progress or in review, stuck first, with what each waits on; a chip per wait filters the list. */
function Waits({
  flow,
  waits,
  waitsNote,
  waitsStale,
  at,
}: {
  flow: IssueFlow;
  waits?: IssueWaits;
  waitsNote: ReactNode;
  waitsStale?: string;
  at: number;
}) {
  const [picked, setOn] = useState("all");
  const tally = waits ? waitTally(flow, waits).filter((k) => k.n) : null;
  // a wait that no issue has after a refresh loses its chip, so the list falls back to all of them, and stays there
  const on = tally?.some((k) => k.on === picked) ? picked : "all";
  useEffect(() => {
    if (tally && on !== picked) setOn("all");
  }, [tally, on, picked]);
  const all = waitingList(flow, waits, at);
  const stuck = all.filter((r) => !r.unknown && r.days > r.limit).length;
  const rows =
    on === "all" ? all : all.filter((r) => (r.wait?.on ?? "nobody") === on);
  return (
    <>
      <h2 className="st-hh">
        Waiting on
        <span className="hs">
          {all.length} open {all.length === 1 ? "issue" : "issues"}
        </span>
        <span className={`st-chip ${stuck ? "neg" : "pos"} st-push`}>
          {stuck ? `${stuck} stuck` : "none stuck"}
        </span>
      </h2>
      {waitsStale ? (
        <span className="st-stale neg">Not updated: {waitsStale}</span>
      ) : null}
      {tally ? (
        <>
          <ShareBar
            parts={tally.map((k) => ({
              label: WAIT_WORDS[k.on],
              color: waitColour(k.on),
              v: k.n,
            }))}
            fmt={(v) => `${v} ${v === 1 ? "issue" : "issues"}`}
          />
          <ToggleGroup
            className="if-filters"
            aria-label="Show issues waiting on"
            value={[on]}
            deselectable={false}
            onValueChange={(v: string[]) => setOn(v[0] ?? "all")}
          >
            <Toggle value="all" className="st-chip">
              All {all.length}
            </Toggle>
            {tally.map((k) => (
              <Toggle key={k.on} value={k.on} className="st-chip">
                <i style={{ background: waitColour(k.on) }} />
                {WAIT_WORDS[k.on]} {k.n}
              </Toggle>
            ))}
          </ToggleGroup>
        </>
      ) : (
        waitsNote
      )}
      {rows.length ? (
        <ScrollList
          label="Open issues and what they wait on"
          rows={rows}
          rowKey={(r) => r.id}
          rowClass={(r) =>
            !r.unknown && r.days > r.limit ? "if-row stuck" : "if-row"
          }
          row={(r) => <WaitRow r={r} known={waits != null} />}
        />
      ) : (
        <EmptyLine className="empty">
          No issue in progress or in review.
        </EmptyLine>
      )}
    </>
  );
}

/** One state's days in it as columns, the stuck range in the alarm colour. */
function Ages({ a }: { a: StateAges }) {
  const limit = STUCK_DAYS[a.state];
  return (
    <div className="if-age">
      <span className="lbl">
        {STATE_WORDS[a.state]} · {a.count}
        <span className={`st-chip ${a.stuck ? "neg" : "pos"}`}>
          {a.stuck} stuck
        </span>
      </span>
      <Columns
        name="Issues"
        className="if-chart"
        rows={a.inState.map((b) => ({
          label: b.label,
          v: b.n,
          fill: b.from >= limit ? "var(--neg)" : undefined,
          tip: `${b.label} ${STATE_WORDS[a.state].toLowerCase()}`,
        }))}
      />
      {a.unknown ? (
        <span className="st-note">
          {a.unknown} shown in review by an open PR, time unknown
        </span>
      ) : null}
    </div>
  );
}

/** Opened against closed per week; a week whose closed count runs past the scale is held at the top with its figure. */
function Weekly({ flow }: { flow: IssueFlow }) {
  const w = flowWeeks(flow);
  const peak = Math.max(1, ...w.map((x) => x.opened));
  const cap = Math.max(
    ...w.map((x) => x.closed).filter((c) => c <= peak * 1.5),
    peak,
  );
  const scale = Math.ceil((cap * 1.1) / 50) * 50;
  const weeks: FlowWeek[] = w.map((v) => ({
    label: dayMonth(v.start),
    opened: v.opened,
    closed: v.closed,
    shown: Math.min(v.closed, scale),
    over:
      v.closed > scale
        ? `${v.closed} ↑ · ${v.closed - v.done} cancelled`
        : undefined,
    below: v.closed > scale ? undefined : String(v.closed),
    shade: v.noHistory,
    sub: days(v.median_done_hours == null ? null : v.median_done_hours / 24),
  }));
  return (
    <>
      <h2 className="st-hh">
        Weekly flow
        <span className="hs">opened against closed · median days to done</span>
      </h2>
      {weeks.length ? (
        <FlowLines weeks={weeks} scale={scale} className="if-chart" />
      ) : (
        <EmptyLine className="empty">No issues yet.</EmptyLine>
      )}
      <div className="fx-legend">
        <span>
          <i style={{ background: "var(--t5)" }} />
          Opened
        </span>
        <span>
          <i style={{ background: "var(--stage-6)" }} />
          Closed
        </span>
        <span className="st-note">
          Shaded: before{" "}
          {flow.history_from ? dayMonth(flow.history_from) : "the history"},
          only each issue's latest state is known
        </span>
      </div>
    </>
  );
}

/** The issue rows: what the open issues wait on beside the decisions (side), then days in state beside the weekly flow. */
export function IssueFlowView({
  flow,
  waits,
  waitsNote = <EmptyLine>Reading the waits…</EmptyLine>,
  waitsStale,
  at,
  side,
}: {
  flow?: Q<IssueFlow>;
  waits?: IssueWaits;
  /** what the waits say while they are not read: loading, the read's error, or that the service is older */
  waitsNote?: ReactNode;
  /** the failed refresh's error while the waits shown are an older copy */
  waitsStale?: string;
  at: number;
  /** the card beside the waits */
  side?: ReactNode;
}) {
  const f = flow?.data;
  const pending = (
    <ReadState q={flow} what="Issue flow" reading="Reading issue flow…" />
  );
  return (
    <>
      <div className="st-row st-row-list">
        <section className="card st-card st-list-card if-waits">
          {flow?.isError && f ? (
            <span className="st-stale neg">
              Not updated: {flow.error?.message ?? "the last read failed"}
            </span>
          ) : null}
          {f ? (
            <Waits
              flow={f}
              waits={waits}
              waitsNote={waitsNote}
              waitsStale={waitsStale}
              at={at}
            />
          ) : (
            <>
              <h2 className="st-hh">Waiting on</h2>
              {pending}
            </>
          )}
        </section>
        {side}
      </div>
      <div className="st-row st-row-charts">
        <section className="card st-card">
          <h2 className="st-hh">Days in state</h2>
          {f ? (
            <div className="if-ages">
              {FLOW_STATES.map((s) => (
                <Ages key={s} a={stateAges(f, s, at)} />
              ))}
            </div>
          ) : (
            pending
          )}
        </section>
        <section className="card st-card">
          {f ? (
            <Weekly flow={f} />
          ) : (
            <>
              <h2 className="st-hh">Weekly flow</h2>
              {pending}
            </>
          )}
        </section>
      </div>
    </>
  );
}
