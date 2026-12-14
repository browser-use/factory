import { Link } from "@tanstack/react-router";
import { CheckIcon, InfoIcon, Undo2Icon } from "lucide-react";
import { type ReactNode, useState } from "react";
import { Bar, BarChart, XAxis } from "recharts";
import {
  ChartContainer,
  ChartTooltip,
  ChartTooltipContent,
} from "@/components/ui/chart";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { shortAgo } from "@/lib/ago";
import { ApiError } from "@/lib/api";
import { useDashboardRead } from "@/lib/dashboard-query";
import type {
  IssueFlow,
  IssuesNow,
  IssueWaits,
  Shipped,
  ShippedChange,
} from "@/lib/factory";
import { count, usd } from "@/lib/format";
import type {
  DecidedReport,
  FrontDeskApprovals,
  IncidentsReport,
  SpendReport,
} from "@/lib/front-desk";
import { instant, statsTopReads } from "@/lib/instant";
import {
  cardsWaiting,
  hours,
  perHour,
  type ReportToLive,
  reportToLive,
  shippedToday,
  splitTotal,
  tokenRows,
} from "@/lib/stats-top";
import { localTime } from "@/lib/time-zone";
import { Tab, Tabs } from "./ViewPicker";
import { EmptyLine, ErrorLine, ReadState } from "./Card";
import { IssueFlowView } from "./IssueFlow";
import { ShareBar, TickBars, TipRow, Trend } from "./charts";
import { ScrollList } from "./ScrollList";

// The top of Stats: five tiles of one height, then rows of cards that share a
// height, so nothing leaves an empty column; long lists scroll inside their card. Every chart is shadcn's (Recharts).

const HOUR = 3_600_000;
const DAY = 24 * HOUR;
const hh = (h: number) => String(h).padStart(2, "0");

/** Where a read comes from: the dashboard backend ships with a release, the factory service with its own deploy. */
type From = "backend" | "service";
const SHOWS_AFTER: Record<From, string> = {
  backend: "Shows after the next backend release.",
  service: "Shows after the next service deploy.",
};

// what each card says while its read runs: what it reads, in words
const READING: Record<string, string> = {
  "Report → live": "Reading delivery times…",
  "Open issues": "Reading open issues…",
  "Shipped today": "Reading today's releases…",
  "Needs you": "Reading your cards…",
  Incidents: "Reading incidents…",
  "Decided without you": "Reading decisions…",
  "Issue flow": "Reading issue flow…",
  "Tokens today": "Reading token use…",
};
const READ_SUBJECT: Record<string, string> = {
  "Needs you": "Cards",
  "Report → live": "Delivery times",
  "Decided without you": "Decisions",
};

/** One read as the top uses it. */
type Q<T> = {
  data?: T;
  isError: boolean;
  error: Error | null;
  refetch?: () => void;
};

/** A read's body once in, else its label and its loading or error line. A 404 is a backend or service from before the
 * route, so it says when it shows instead of an error. A failed refresh keeps the last copy and says so. */
function Read<T>({
  q,
  label,
  from,
  children,
}: {
  q: Q<T>;
  label: string;
  from: From;
  children: (d: T) => ReactNode;
}) {
  const missing = q.error instanceof ApiError && q.error.status === 404;
  if (q.data)
    return (
      <>
        {q.isError ? (
          <span className="st-stale neg">
            Not updated: {q.error?.message ?? "the last read failed"}
          </span>
        ) : null}
        {children(q.data)}
      </>
    );
  return (
    <>
      <span className="lbl">{label}</span>
      {missing ? (
        <EmptyLine className="empty">{SHOWS_AFTER[from]}</EmptyLine>
      ) : (
        <ReadState
          q={q}
          what={READ_SUBJECT[label] ?? label}
          reading={READING[label] ?? `Reading ${label.toLowerCase()}…`}
        />
      )}
    </>
  );
}

/** A mark whose words open on hover, focus or tap (a sheet on a phone). */
function Tip({
  label,
  name = label,
  className,
  children,
  content,
}: {
  label: string;
  /** The trigger's accessible name, when its own words say more than the label. */
  name?: string;
  className?: string;
  children?: ReactNode;
  content: ReactNode;
}) {
  return (
    <Popover openOnHover delay={80} presentation="auto">
      <PopoverTrigger aria-label={name} className={className}>
        {children}
      </PopoverTrigger>
      <PopoverContent className="st-tip max-h-(--available-height) w-72 overflow-y-auto overscroll-contain p-3 text-xs">
        <b className="st-tip-h">{label}</b>
        {content}
      </PopoverContent>
    </Popover>
  );
}

function Delta({ good, fmt }: { good: boolean; fmt: string }) {
  return <span className={`st-d ${good ? "pos" : "neg"}`}>{fmt}</span>;
}

/** A tile: one height for all five, whatever its read says. */
function Tile({ children }: { children: ReactNode }) {
  return <section className="card st-tile">{children}</section>;
}

function NeedsYou({ d, at }: { d: FrontDeskApprovals; at: number }) {
  const w = cardsWaiting(d.approvals, at);
  const oldest = w.open[0];
  return (
    <>
      <Link to="/factory" className="lbl st-lbl-link">
        Needs you
      </Link>
      <span className={w.open.length ? "big neg" : "big"}>
        {count(w.open.length)}
        <span className="st-m">
          {w.today} new · {w.older} over 3 d
        </span>
      </span>
      {oldest ? (
        <Link
          className="st-foot"
          to="/factory"
          search={oldest.task ? { task: oldest.task } : {}}
        >
          <span className="t">
            Oldest: {oldest.title || oldest.text.split("\n")[0]}
          </span>
          <span className="r">{shortAgo(oldest.at, at)}</span>
        </Link>
      ) : (
        <span className="st-foot">
          <span className="t">Nothing waits for you.</span>
        </span>
      )}
    </>
  );
}

const KIND: Record<string, string> = {
  bug: "Fix",
  feature: "Feature",
  improvement: "Improvement",
  investigation: "Investigation",
};
const tagOf = (c: ShippedChange) =>
  c.customer
    ? "Customer"
    : (KIND[c.type] ?? (c.segment === "factory" ? "Factory" : "Change"));

/** Today's changes per IST hour, product under factory, as shadcn's stacked columns; the list below names them. */
function PerHour({ live }: { live: ShippedChange[] }) {
  const rows = perHour(live).map((h, i) => {
    const product = h.filter((c) => c.segment === "product").length;
    return { label: hh(i), product, factory: h.length - product };
  });
  return (
    <>
      <ChartContainer
        config={{
          // the popover sits outside the page, so its colours are the app's, not the KPI tokens
          product: { label: "Product", color: "var(--muted-foreground)" },
          factory: {
            label: "Factory",
            color:
              "color-mix(in srgb, var(--muted-foreground) 45%, transparent)",
          },
        }}
        className="aspect-auto h-20 w-full"
      >
        <BarChart data={rows} margin={{ top: 4, right: 0, bottom: 0, left: 0 }}>
          <XAxis
            dataKey="label"
            tickLine={false}
            axisLine={false}
            ticks={["00", "06", "12", "18"]}
          />
          <ChartTooltip
            cursor={false}
            content={
              <ChartTooltipContent
                labelFormatter={(l) => `${l}:00–${hh(Number(l) + 1)}:00`}
                formatter={(v, n, item) => (
                  <TipRow
                    color={item.color}
                    name={n === "product" ? "Product" : "Factory"}
                    value={String(v)}
                  />
                )}
              />
            }
          />
          <Bar
            dataKey="product"
            stackId="h"
            fill="var(--color-product)"
            isAnimationActive={false}
          />
          <Bar
            dataKey="factory"
            stackId="h"
            fill="var(--color-factory)"
            radius={[2, 2, 0, 0]}
            isAnimationActive={false}
          />
        </BarChart>
      </ChartContainer>
      <ul className="st-rows">
        {live.map((c) => (
          <li key={`${c.repo}#${c.pr}`}>
            <a className="t" href={c.url} target="_blank" rel="noreferrer">
              <span className={c.customer ? "st-tag cust" : "st-tag"}>
                {tagOf(c)}
              </span>
              {c.title}
            </a>
            <span className="r">{localTime(c.live_at as string)}</span>
          </li>
        ))}
      </ul>
    </>
  );
}

function ShippedTile({ d, at }: { d: Shipped; at: number }) {
  const s = shippedToday(d.changes, at);
  const week = d.changes.filter(
    (c) => c.live_at && at - Date.parse(c.live_at) < 7 * DAY,
  ).length;
  return (
    <>
      <Link to="/factory/shipped" className="lbl st-lbl-link">
        Shipped today
      </Link>
      <span className="big">
        {count(s.live.length)}
        <span className="st-m">
          {count(week)} {week === 1 ? "PR" : "PRs"} in 7 d
        </span>
      </span>
      {s.live.length ? (
        <Tip
          label={`${s.live.length} live today`}
          className="st-foot st-btn"
          content={<PerHour live={s.live} />}
        >
          <span className="t">
            {s.product} product · {s.factory} factory · {s.customer} customer
          </span>
          <span className="r">per hour ›</span>
        </Tip>
      ) : (
        <Link to="/factory/shipped" className="st-foot">
          <span className="t">Nothing live yet today ›</span>
        </Link>
      )}
    </>
  );
}

function R2L({ r }: { r: ReportToLive }) {
  const t = r.today.median;
  const w = r.week;
  const points = [...r.days, r.today].map((d, i, all) => ({
    label: i === all.length - 1 ? "Today" : d.day.slice(5),
    v: d.median,
  }));
  return (
    <>
      <span className="lbl">Report → live</span>
      <span className="big">
        {t != null ? hours(t) : "–"}
        {t != null && w != null ? (
          <Delta
            good={t <= w}
            fmt={`${t <= w ? "−" : "+"}${hours(Math.abs(t - w))}`}
          />
        ) : null}
        <span className="st-m">
          {t != null
            ? `vs ${hours(w)} over 7 d`
            : `none live today · ${hours(w)} over 7 d`}
        </span>
      </span>
      <Trend points={points} reference={w} fmt={hours} label="7-day median" />
    </>
  );
}

function OpenIssues({ d }: { d: IssuesNow }) {
  const o = d.open;
  if (!o)
    return (
      <>
        <span className="lbl">Open issues</span>
        <EmptyLine className="empty">{SHOWS_AFTER.backend}</EmptyLine>
      </>
    );
  const parts = [
    { v: o.fixing, label: "fixing", color: "var(--stage-6)" },
    { v: o.building, label: "building", color: "var(--t4)" },
    { v: o.not_started, label: "not started", color: "var(--t2)" },
  ];
  return (
    <>
      <span className="lbl st-lbl-row">
        <Link to="/factory/issues" className="st-lbl-link">
          Open issues
        </Link>
        <Tip
          label={`${o.parked.length} parked`}
          className="st-lbl-aside st-btn"
          content={<ParkedRows parked={o.parked} />}
        >
          {o.parked.length} parked ›
        </Tip>
      </span>
      <span className="big">
        {count(o.total)}
        <span className="st-m">
          +{o.opened_7d} / −{o.closed_7d} in 7 d
        </span>
      </span>
      <ShareBar
        parts={parts}
        fmt={(v) => `${v} ${v === 1 ? "issue" : "issues"}`}
      />
    </>
  );
}

/** The first parked issues with their reasons, and the way to all of them on Issues. */
function ParkedRows({
  parked,
}: {
  parked: NonNullable<IssuesNow["open"]>["parked"];
}) {
  return (
    <>
      <ul className="st-rows">
        {parked.slice(0, 5).map((p) => (
          <li key={p.id}>
            <span className="t">
              {p.title}
              <span className="st-sub">{p.reason ?? "no reason given"}</span>
            </span>
          </li>
        ))}
      </ul>
      <Link
        to="/factory/issues"
        search={{ status: "backlog", severity: "all" }}
        className="st-more"
      >
        All {parked.length} parked on Issues ›
      </Link>
    </>
  );
}

function TokensTile({ d }: { d: SpendReport }) {
  const n = d.now;
  if (!n)
    return (
      <>
        <span className="lbl">Tokens today</span>
        <EmptyLine className="empty">{SHOWS_AFTER.service}</EmptyLine>
      </>
    );
  const today = splitTotal(n.today);
  const avg = splitTotal(n.prior7) / 7;
  const up = avg ? (today - avg) / avg : 0;
  return (
    <>
      <span className="lbl">Tokens today</span>
      <span className="big">
        {usd(today)}
        {avg ? (
          <span className={`st-d ${up > 0 ? "neg" : "pos"}`}>
            {up > 0 ? "+" : "−"}
            {Math.round(Math.abs(up) * 100)}%
          </span>
        ) : null}
        <span className="st-m">vs {usd(avg)} a day</span>
      </span>
      <span className="st-foot">
        <span className="t">List-price estimate, not the bill</span>
      </span>
    </>
  );
}

/** Incidents and rollbacks of the last 24 hours as one chip in the page bar; it opens the list when there are any. */
export function IncidentsChip({ q }: { q: Q<IncidentsReport> }) {
  const d = q.data;
  const failed = q.isError ? q.error?.message || "the last read failed" : "";
  if (!d)
    return failed ? (
      <span className="st-bar-slot">
        <span className="st-chip neg st-bar-chip">
          Incidents not read: {failed}
        </span>
      </span>
    ) : null;
  const n = d.incidents.length + d.rollbacks.length;
  // a failed refresh keeps the last count, marked, and never shows the all-clear
  const stale = failed ? ` · not updated: ${failed}` : "";
  const counts = `${d.incidents.length} ${d.incidents.length === 1 ? "incident" : "incidents"} · ${d.rollbacks.length} ${d.rollbacks.length === 1 ? "rollback" : "rollbacks"}`;
  // its own slot at the bar's end: the bar spreads its children, and a popover trigger brings a wrapper of its own
  return (
    <span className="st-bar-slot">
      {n ? (
        <Tip
          label="Incidents · rollbacks · 24 h"
          name={`${counts} in 24 h${stale}`}
          className="st-chip neg st-bar-chip"
          content={<IncidentRows d={d} />}
        >
          {counts}
          {stale}
        </Tip>
      ) : stale ? (
        <span className="st-chip neg st-bar-chip">
          No incidents at the last read{stale}
        </span>
      ) : (
        <span className="st-chip pos st-bar-chip">
          <CheckIcon aria-hidden />
          No incidents or rollbacks · 24 h
        </span>
      )}
    </span>
  );
}

function IncidentRows({ d }: { d: IncidentsReport }) {
  return (
    <ul className="st-rows">
      {d.incidents.map((i) => (
        <li key={i.url}>
          <a className="t" href={i.url} target="_blank" rel="noreferrer">
            <span className={i.open ? "st-tag cust" : "st-tag"}>
              {i.open ? "Open" : "Resolved"}
            </span>
            Incident, fix {i.fix}
          </a>
          <span className="r">{localTime(i.started)}</span>
        </li>
      ))}
      {d.rollbacks.map((r) => (
        <li key={r.url}>
          <a className="t" href={r.url} target="_blank" rel="noreferrer">
            <span className={r.state === "done" ? "st-tag" : "st-tag cust"}>
              Rollback
            </span>
            {r.state === "running"
              ? "rolling back"
              : r.state === "failed"
                ? "rollback failed"
                : "rolled back"}
          </a>
          <span className="r">{localTime(r.started)}</span>
        </li>
      ))}
    </ul>
  );
}

/** The incidents tile, shown beside the five only while there is one. */
function IncidentsTile({ d }: { d: IncidentsReport }) {
  const open = d.incidents.some((i) => i.open) || d.rollbacks.length > 0;
  return (
    <>
      <span className="lbl">Incidents · rollbacks · 24 h</span>
      <span className={open ? "big neg" : "big"}>
        {d.incidents.length} · {d.rollbacks.length}
      </span>
      <Tip
        label="Incidents · rollbacks · 24 h"
        className="st-foot st-btn"
        content={<IncidentRows d={d} />}
      >
        <span className="t">
          {d.incidents[0]
            ? `Incident, fix ${d.incidents[0].fix}`
            : "rolled back"}
        </span>
        <span className="r">list ›</span>
      </Tip>
    </>
  );
}

type Decision = DecidedReport["items"][number];

function Decided({ d }: { d: DecidedReport }) {
  return (
    <>
      <h2 className="st-hh">
        Decided without you
        <span className="hs">{d.items.length} in 24 h</span>
      </h2>
      {d.items.length ? (
        <ScrollList
          label="Decided without you"
          rows={d.items}
          rowKey={(i) => `${i.at}${i.what}`}
          row={(i: Decision) => (
            <>
              <span className="t">{i.what}</span>
              <Tip
                label="Undo"
                className="st-ic"
                content={<p>{i.undo ?? "no undo given"}</p>}
              >
                <Undo2Icon aria-hidden />
              </Tip>
              <span className="r">{localTime(i.at)}</span>
            </>
          )}
        />
      ) : (
        <EmptyLine className="empty">
          Nothing decided without you today.
        </EmptyLine>
      )}
      {d.skipped ? (
        <span className="st-note">
          {d.skipped} unreadable {d.skipped === 1 ? "line" : "lines"} in the log
        </span>
      ) : null}
    </>
  );
}

const TOKEN_VIEWS = [
  ["areas", "Area"],
  ["services", "Session"],
  ["tasks", "Task"],
] as const;

function Tokens({ d }: { d: SpendReport }) {
  const [view, setView] = useState<string>("areas");
  const n = d.now;
  if (!n) return <EmptyLine className="empty">{SHOWS_AFTER.service}</EmptyLine>;
  return (
    <>
      <h2 className="st-hh">
        Tokens today by
        <span className="hs">
          the tick is the 7-day daily average
          <Tip
            label="List-price estimate"
            className="st-ic"
            content={<p>Not the bill: tokens at list prices.</p>}
          >
            <InfoIcon aria-hidden />
          </Tip>
        </span>
      </h2>
      <Tabs
        type="single"
        value={view}
        onValueChange={(v) => v && setView(v)}
        aria-label="Tokens by"
        className="st-tok-pick"
      >
        {TOKEN_VIEWS.map(([k, name]) => (
          <Tab key={k} value={k}>
            {name}
          </Tab>
        ))}
      </Tabs>
      <div className="st-tok">
        {TOKEN_VIEWS.map(([k, name]) => {
          const rows = tokenRows(n.today[k], n.prior7[k]);
          return (
            <div key={k} data-on={view === k ? "" : undefined}>
              <h3 className="st-h">{name}</h3>
              {rows.length ? (
                <TickBars rows={rows} fmt={usd} />
              ) : (
                <EmptyLine className="empty">None today.</EmptyLine>
              )}
            </div>
          );
        })}
      </div>
    </>
  );
}

/** The top of Stats: the five tiles, then waits and decisions, issue ages and the weekly flow, and tokens. */
export function StatsTop() {
  const r = statsTopReads();
  const live = instant;
  const shipped = useDashboardRead(r.shipped.key, r.shipped.fetch, true, live);
  const now = useDashboardRead(r.now.key, r.now.fetch, true, live);
  const cards = useDashboardRead(r.approvals.key, r.approvals.fetch);
  const incidents = useStatsIncidents();
  const decided = useDashboardRead(r.decided.key, r.decided.fetch, true, live);
  const spend = useDashboardRead(r.spend.key, r.spend.fetch, true, live);
  const flow = useDashboardRead(r.issueFlow.key, r.issueFlow.fetch, true, live);
  const waits = useDashboardRead(
    r.issueWaits.key,
    r.issueWaits.fetch,
    true,
    live,
  );
  return (
    <StatsTopView
      q={{ shipped, now, cards, incidents, decided, spend, flow, waits }}
      at={Date.now()}
    />
  );
}

/** The incidents read, shared by the page bar's chip and the top. */
export function useStatsIncidents() {
  const r = statsTopReads();
  return useDashboardRead(r.incidents.key, r.incidents.fetch, true, instant);
}

/** What the waits card says without the waits: the service predates the read (a 404), the read failed, or it loads. */
const waitsNote = (q?: Q<IssueWaits>) =>
  q?.error instanceof ApiError && q.error.status === 404 ? (
    <EmptyLine>{SHOWS_AFTER.service}</EmptyLine>
  ) : q?.isError ? (
    <ErrorLine what="Issue waits" onRetry={q.refetch} />
  ) : undefined;

/** The top drawn from its reads; at is the moment "today" and the ages count from. */
export function StatsTopView({
  q: { shipped, now, cards, incidents, decided, spend, flow, waits },
  at,
}: {
  q: {
    shipped: Q<Shipped>;
    now: Q<IssuesNow>;
    cards: Q<FrontDeskApprovals>;
    incidents: Q<IncidentsReport>;
    decided: Q<DecidedReport>;
    spend: Q<SpendReport>;
    /** missing in tests of the cards above */
    flow?: Q<IssueFlow>;
    waits?: Q<IssueWaits>;
  };
  at: number;
}) {
  const r2l = shipped.data ? reportToLive(shipped.data.changes, at) : null;
  const hit = incidents.data
    ? incidents.data.incidents.length + incidents.data.rollbacks.length
    : 0;
  return (
    <>
      <div className={hit ? "st-tiles six" : "st-tiles"}>
        <Tile>
          <Read q={cards} label="Needs you" from="service">
            {(d) => <NeedsYou d={d} at={at} />}
          </Read>
        </Tile>
        {hit && incidents.data ? (
          <Tile>
            <IncidentsTile d={incidents.data} />
          </Tile>
        ) : null}
        <Tile>
          <Read q={shipped} label="Shipped today" from="backend">
            {(d) => <ShippedTile d={d} at={at} />}
          </Read>
        </Tile>
        <Tile>
          <Read q={shipped} label="Report → live" from="backend">
            {() => (r2l ? <R2L r={r2l} /> : null)}
          </Read>
        </Tile>
        <Tile>
          <Read q={now} label="Open issues" from="backend">
            {(d) => <OpenIssues d={d} />}
          </Read>
        </Tile>
        <Tile>
          <Read q={spend} label="Tokens today" from="service">
            {(d) => <TokensTile d={d} />}
          </Read>
        </Tile>
      </div>
      <IssueFlowView
        flow={flow}
        waits={waits?.data}
        waitsNote={waitsNote(waits)}
        waitsStale={
          waits?.isError && waits.data
            ? (waits.error?.message ?? "the last read failed")
            : undefined
        }
        at={at}
        side={
          <section className="card st-card st-list-card">
            <Read q={decided} label="Decided without you" from="service">
              {(d) => <Decided d={d} />}
            </Read>
          </section>
        }
      />
      <section className="card st-card st-full st-tok-card">
        <Read q={spend} label="Tokens today" from="service">
          {(d) => <Tokens d={d} />}
        </Read>
      </section>
    </>
  );
}
