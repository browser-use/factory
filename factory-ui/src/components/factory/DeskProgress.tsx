import {
  AlertTriangle,
  ChevronDown,
  ChevronRight,
  ExternalLink,
} from "lucide-react";
import { type ReactNode, useEffect, useState } from "react";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import { ApiError, apiService } from "@/lib/api";
import { useDashboardRead } from "@/lib/dashboard-query";
import { type Approval, type Desk, cardTitle } from "@/lib/front-desk";
import { cn } from "@/lib/utils";
import { useApprovals } from "./Approvals";

export const ITEM_STATES = [
  "found",
  "prepared",
  "approved",
  "merged",
  "deployed",
  "verified",
  "waiting",
  "blocked",
  "done",
  "info",
] as const;
type ItemState = (typeof ITEM_STATES)[number];

export type Counter = {
  id: string;
  label: string;
  today: number | null;
  week: number | null;
  note: string | null;
};
export type ProgressItem = {
  id: string;
  at: string;
  title: string;
  state: ItemState;
  link: string | null;
  before: string | null;
  after: string | null;
  metric: string | null;
};
export type Progress = {
  updated_at: string | null;
  last_success_at: string | null;
  current_action: string | null;
  source_cutoff: string | null;
  blocked: string | null;
  counters: Counter[];
  items: ProgressItem[];
};
export type Schedule = {
  at: string | null;
  tz: string;
  /** Null means the service sent no flag. */
  enabled: boolean | null;
  next_run: string | null;
};
export type DeskProgress = {
  id: string;
  loop: string | null;
  schedule: Schedule | null;
  progress: Progress | null;
};

const PT = "America/Los_Angeles";

// The page validates documents from agents.
const obj = (v: unknown): Record<string, unknown> | null =>
  v && typeof v === "object" && !Array.isArray(v)
    ? (v as Record<string, unknown>)
    : null;
const text = (v: unknown, max: number) =>
  typeof v === "string" &&
  v.length > 0 &&
  v.length <= max &&
  // biome-ignore lint/suspicious/noControlCharactersInRegex: This pattern rejects control characters.
  !/[\u0000-\u001f\u007f\u200e\u200f\u202a-\u202e\u2066-\u2069]/.test(v)
    ? v
    : null;
const time = (v: unknown) =>
  typeof v === "string" && v.length <= 40 && Number.isFinite(Date.parse(v))
    ? v
    : null;
const num = (v: unknown) =>
  typeof v === "number" && Number.isFinite(v) && v >= 0 ? v : null;
export const httpsLink = (v: unknown) => {
  if (typeof v !== "string" || v.length > 500) return null;
  try {
    const u = new URL(v);
    // Links with user information hide their destinations.
    return u.protocol === "https:" && !u.username && !u.password ? v : null;
  } catch {
    return null;
  }
};
const list = <T extends { id: string }>(
  v: unknown,
  max: number,
  each: (o: Record<string, unknown>) => T | null,
) =>
  Array.isArray(v)
    ? v
        .slice(0, max)
        .map((x) => {
          const o = obj(x);
          return o ? each(o) : null;
        })
        .filter((x): x is T => x !== null)
        .filter((x, i, all) => all.findIndex((y) => y.id === x.id) === i)
    : [];

function parseProgress(v: unknown): Progress | null {
  const p = obj(v);
  if (!p) return null;
  return {
    updated_at: time(p.updated_at),
    last_success_at: time(p.last_success_at),
    current_action: text(p.current_action, 200),
    source_cutoff: time(p.source_cutoff),
    blocked: text(p.blocked, 200),
    counters: list(p.counters, 12, (c) => {
      const id = text(c.id, 40);
      const label = text(c.label, 60);
      return id && label
        ? {
            id,
            label,
            today: num(c.today),
            week: num(c.week),
            note: text(c.note, 120),
          }
        : null;
    }),
    items: list(p.items, 40, (i) => {
      const id = text(i.id, 80);
      const at = time(i.at);
      const title = text(i.title, 200);
      const state = ITEM_STATES.find((s) => s === i.state);
      return id && at && title && state
        ? {
            id,
            at,
            title,
            state,
            link: httpsLink(i.link),
            before: httpsLink(i.before),
            after: httpsLink(i.after),
            metric: text(i.metric, 80),
          }
        : null;
    }),
  };
}

export function parseDeskProgress(v: unknown): DeskProgress[] {
  return list(v, 50, (r) => {
    const id = text(r.id, 80);
    if (!id) return null;
    const s = obj(r.schedule);
    return {
      id,
      loop: text(r.loop, 60),
      schedule: s
        ? {
            at: text(s.at, 5),
            tz: text(s.tz, 60) ?? PT,
            enabled: typeof s.enabled === "boolean" ? s.enabled : null,
            next_run: time(s.next_run),
          }
        : null,
      progress: parseProgress(r.progress),
    };
  });
}

/** The hook returns null while the service has no progress route. */
export function useDeskProgress(enabled: boolean) {
  return useDashboardRead(
    ["front-desk-desk-progress", 1],
    async (signal) => {
      try {
        return parseDeskProgress(
          await apiService.getFrontDeskDeskProgress(signal),
        );
      } catch (e) {
        if (e instanceof ApiError && e.status === 404) return null;
        throw e;
      }
    },
    enabled,
  ).data;
}

/** The result names the zone, for example "Nov 15, 06:00 PST". */
export function zoned(at: string | null, tz = PT) {
  if (!at) return "unknown";
  try {
    return new Intl.DateTimeFormat("en-US", {
      timeZone: tz,
      month: "short",
      day: "numeric",
      hour: "2-digit",
      minute: "2-digit",
      hourCycle: "h23",
      timeZoneName: "short",
    }).format(new Date(at));
  } catch {
    return "unknown";
  }
}

export function nextRun(s: Schedule | null) {
  if (!s) return "not scheduled";
  if (s.enabled === false) return "paused";
  if (s.enabled === null) return "unknown";
  return zoned(s.next_run, s.tz);
}

const small = "text-xs max-md:text-[length:var(--phone-small)]";
const body = "text-sm max-md:text-[length:var(--phone-ui)]";

function Unknown() {
  return <span className="text-muted-foreground italic">unknown</span>;
}

function Value({ v }: { v: string | number | null }) {
  return v === null ? <Unknown /> : v;
}

function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="min-w-0">
      <dt className={cn("text-muted-foreground", small)}>{label}</dt>
      <dd className={cn("tabular-nums", body)}>{children}</dd>
    </div>
  );
}

function Link({ href, children }: { href: string; children: ReactNode }) {
  return (
    <a
      href={href}
      target="_blank"
      rel="noreferrer noopener"
      className="inline-flex items-center gap-1 underline decoration-muted-foreground/40 underline-offset-2 hover:decoration-foreground"
    >
      {children}
    </a>
  );
}

const STATE_TONE: Partial<Record<ItemState, string>> = {
  verified: "border-green-500/40 text-green-600 dark:text-green-400",
  deployed: "border-blue-500/40 text-blue-600 dark:text-blue-400",
  merged: "border-violet-500/40 text-violet-600 dark:text-violet-400",
  waiting: "border-amber-500/40 text-amber-600 dark:text-amber-400",
  blocked: "border-red-500/40 text-red-600 dark:text-red-400",
};

function StateChip({ state }: { state: ItemState }) {
  return (
    <span
      className={cn(
        "inline-flex h-5 w-[4.75rem] shrink-0 items-center justify-center rounded-full border border-border text-[length:var(--fd-t-11)] font-medium",
        STATE_TONE[state] ?? "text-muted-foreground",
      )}
    >
      {state}
    </span>
  );
}

function Blocked({ reason }: { reason: string }) {
  return (
    <p
      className={cn(
        "flex items-start gap-2 text-amber-700 dark:text-amber-400",
        body,
      )}
    >
      <AlertTriangle className="mt-0.5 size-4 shrink-0" />
      <span className="min-w-0 break-words">{reason}</span>
    </p>
  );
}

const SHOWN_ITEMS = 5;

/** A desk's progress; cards are its open cards, the ones waiting on its owner. */
export function DeskProgressPanel({
  row,
  cards = [],
}: {
  row: DeskProgress;
  cards?: Approval[];
}) {
  const p = row.progress;
  const tz = row.schedule?.tz;
  const [all, setAll] = useState(false);
  const items = [...(p?.items ?? [])].sort(
    (a, b) => Date.parse(b.at) - Date.parse(a.at),
  );
  return (
    <div className="space-y-4">
      <dl className="grid grid-cols-2 gap-x-4 gap-y-3">
        <Fact label="Last good run">
          {zoned(p?.last_success_at ?? null, tz)}
        </Fact>
        <Fact label="Next run">{nextRun(row.schedule)}</Fact>
        <Fact label="Sources read up to">
          {zoned(p?.source_cutoff ?? null, tz)}
        </Fact>
        <Fact label="Updated">{zoned(p?.updated_at ?? null, tz)}</Fact>
      </dl>
      <div className={body}>
        <span className="text-muted-foreground">Now: </span>
        <Value v={p?.current_action ?? null} />
      </div>
      {p?.blocked ? <Blocked reason={p.blocked} /> : null}
      {p?.counters.length ? (
        <table className={cn("w-full tabular-nums", body)}>
          <thead>
            <tr className={cn("text-left text-muted-foreground", small)}>
              <th className="pb-1 font-normal">Counter</th>
              <th className="w-20 pb-1 text-right font-normal">Today</th>
              <th className="w-20 pb-1 text-right font-normal">7 days</th>
            </tr>
          </thead>
          <tbody>
            {p.counters.map((c) => (
              <tr key={c.id} className="border-t border-border/60">
                <td className="py-1 pr-2">
                  {c.label}
                  {c.note ? (
                    <span className={cn("block text-muted-foreground", small)}>
                      {c.note}
                    </span>
                  ) : null}
                </td>
                <td className="py-1 text-right align-top">
                  <Value v={c.today} />
                </td>
                <td className="py-1 text-right align-top">
                  <Value v={c.week} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      ) : null}
      {cards.length ? (
        <section>
          <h3 className={cn("mb-1 font-medium", body)}>
            Waiting on you · {cards.length}
          </h3>
          <ul className={cn("space-y-1", body)}>
            {cards.map((c) => (
              <li key={c.id} className="break-words">
                <a
                  href={`/factory?card=${c.id}`}
                  className="underline decoration-muted-foreground/40 underline-offset-2 hover:decoration-foreground"
                >
                  {cardTitle(c)}
                </a>
              </li>
            ))}
          </ul>
        </section>
      ) : null}
      {items.length ? (
        <section>
          <h3 className={cn("mb-1 font-medium", body)}>Results</h3>
          <ul className="space-y-1.5">
            {(all ? items : items.slice(0, SHOWN_ITEMS)).map((i) => (
              <li key={i.id} className={cn("flex items-start gap-2", body)}>
                <StateChip state={i.state} />
                <div className="min-w-0 flex-1 break-words">
                  {i.link ? <Link href={i.link}>{i.title}</Link> : i.title}
                  <span className={cn("block text-muted-foreground", small)}>
                    {[zoned(i.at, tz), i.metric].filter(Boolean).join(" · ")}
                    {i.before ? (
                      <>
                        {" · "}
                        <Link href={i.before}>Before</Link>
                      </>
                    ) : null}
                    {i.after ? (
                      <>
                        {" · "}
                        <Link href={i.after}>After</Link>
                      </>
                    ) : null}
                  </span>
                </div>
              </li>
            ))}
          </ul>
          {items.length > SHOWN_ITEMS ? (
            <button
              type="button"
              onClick={() => setAll(!all)}
              className={cn(
                "mt-1 text-muted-foreground hover:text-foreground",
                small,
              )}
            >
              {all ? "Show fewer" : `Show all ${items.length}`}
            </button>
          ) : null}
        </section>
      ) : null}
      {p ? null : (
        <p className={cn("text-muted-foreground", body)}>
          No progress reported yet.
        </p>
      )}
    </div>
  );
}

export function DesksOverview({
  rows,
  desks,
  cards,
  onPick,
}: {
  rows: DeskProgress[];
  desks: Desk[];
  /** Every open card, counted on its desk's row. */
  cards: Approval[];
  onPick: (id: string) => void;
}) {
  return (
    <ul className="divide-y divide-border/60">
      {rows.map((r) => {
        const p = r.progress;
        const desk = desks.find((d) => d.id === r.id);
        const waiting = cards.filter((c) => c.desk === r.id).length;
        const line = (
          <>
            <span className="flex items-baseline gap-2">
              <span className={cn("min-w-0 flex-1 truncate font-medium", body)}>
                {desk?.name ?? r.loop ?? r.id}
              </span>
              {waiting ? (
                <span
                  className={cn(
                    "shrink-0 text-amber-700 dark:text-amber-400",
                    small,
                  )}
                >
                  {waiting} waiting on you
                </span>
              ) : null}
            </span>
            <span className={cn("block text-muted-foreground", small)}>
              Last good run {zoned(p?.last_success_at ?? null, r.schedule?.tz)}{" "}
              · Next {nextRun(r.schedule)}
            </span>
            {p?.blocked ? (
              <span
                className={cn(
                  "block truncate text-amber-700 dark:text-amber-400",
                  small,
                )}
              >
                Blocked: {p.blocked}
              </span>
            ) : (
              <span className={cn("block truncate", small)}>
                {p ? (
                  <Value v={p.current_action} />
                ) : (
                  <span className="text-muted-foreground">
                    No progress reported yet
                  </span>
                )}
              </span>
            )}
          </>
        );
        return (
          <li key={r.id}>
            {desk ? (
              <button
                type="button"
                onClick={() => onPick(desk.id)}
                className="flex w-full items-center gap-2 py-2 text-left hover:bg-accent/40"
              >
                <span className="min-w-0 flex-1">{line}</span>
                <ChevronRight className="size-4 shrink-0 text-muted-foreground" />
              </button>
            ) : (
              <div className="py-2">{line}</div>
            )}
          </li>
        );
      })}
    </ul>
  );
}

const OPEN_KEY = "front-desk-progress";

/** The strip shows the overview on the own desk and the panel on a loop desk. */
export function DeskProgressStrip({
  desk,
  mine,
  onPick,
}: {
  desk: Desk;
  mine: Desk[];
  onPick: (id: string) => void;
}) {
  const rows = useDeskProgress(true);
  const cards = useApprovals();
  const [open, setOpen] = useState(true);
  useEffect(() => {
    try {
      if (localStorage.getItem(OPEN_KEY) === "closed") setOpen(false);
    } catch {}
  }, []);
  const toggle = (next: boolean) => {
    setOpen(next);
    try {
      if (next) localStorage.removeItem(OPEN_KEY);
      else localStorage.setItem(OPEN_KEY, "closed");
    } catch {}
  };
  if (!rows) return null;
  const own = desk.id === mine[0]?.id;
  const row = rows.find((r) => r.id === desk.id);
  if (own ? !rows.length : !row) return null;
  const onDesks = cards.filter((c) =>
    own ? rows.some((r) => r.id === c.desk) : c.desk === desk.id,
  );
  const waiting = onDesks.length;
  return (
    <Collapsible
      open={open}
      onOpenChange={toggle}
      className="shrink-0 border-b border-border"
    >
      <CollapsibleTrigger className="flex w-full items-center gap-2 px-4 py-2 text-left max-md:px-[var(--phone-gutter)]">
        <ChevronDown
          className={cn(
            "size-4 shrink-0 text-muted-foreground transition-transform duration-200",
            !open && "-rotate-90",
          )}
        />
        <span className={cn("font-medium", body)}>
          {own ? "Your loop desks" : "Progress"}
        </span>
        <span
          className={cn("min-w-0 flex-1 truncate text-muted-foreground", small)}
        >
          {own
            ? `${rows.length} ${rows.length === 1 ? "desk" : "desks"}`
            : `Next run ${nextRun(row?.schedule ?? null)}`}
          {waiting ? ` · ${waiting} waiting on you` : ""}
        </span>
      </CollapsibleTrigger>
      <CollapsibleContent className="max-h-[45vh] overflow-y-auto overscroll-contain px-4 pb-3 max-md:px-[var(--phone-gutter)]">
        {own ? (
          <DesksOverview
            rows={rows}
            desks={mine}
            cards={cards}
            onPick={onPick}
          />
        ) : row ? (
          <DeskProgressPanel row={row} cards={onDesks} />
        ) : null}
      </CollapsibleContent>
    </Collapsible>
  );
}
