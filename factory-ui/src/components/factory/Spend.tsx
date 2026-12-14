import { TabBar } from "./ViewPicker";
import { Link, useNavigate } from "@tanstack/react-router";
import { useId, useState } from "react";
import { Area, AreaChart, CartesianGrid, ReferenceLine, XAxis } from "recharts";
import {
  type ChartConfig,
  ChartContainer,
  ChartTooltip,
  ChartTooltipContent,
} from "@/components/ui/chart";
import { useIsMobile } from "@/hooks/use-mobile";
import { useDashboardRead } from "@/lib/dashboard-query";
import { count, usd } from "@/lib/format";
import { instant, statsReads } from "@/lib/instant";
import { dayMonth } from "@/lib/ist";
import type { LeadSegment, SpendRange, SpendReport } from "@/lib/front-desk";
import { CardHead, EmptyLine, ReadState } from "./Card";
import { HBars, Legend, type Series, ShareBar, Spark, TipRow } from "./charts";

const RANGES: [SpendRange, string][] = [
  ["7", "7 days"],
  ["30", "30 days"],
  ["all", "All"],
];

// A colour follows its model, whatever the range. Any other model folds into grey.
const MODEL_COLOURS: [string, string][] = [
  ["claude-opus-5-5", "var(--stage-1)"],
  ["claude-sonnet-5-5", "var(--stage-2)"],
  ["gpt-6.1-terra", "var(--stage-3)"],
];
const OTHER_MODELS = "var(--t3)";
// a hue for spend in a task, a neutral for the rest: each 3:1 or more on the card in both themes
const IN_TASK = "var(--stage-6)";
const NO_TASK = "var(--t4)";
const TASK_SPLIT: Series[] = [
  { label: "in a task", color: IN_TASK },
  { label: "no task", color: NO_TASK },
];
// By service stops here; the rest share one line
const TOP_SERVICES = 8;

const share = (n: number, total: number) => {
  const p = total ? (n / total) * 100 : 0;
  return p > 0 && p < 1 ? "<1%" : `${Math.round(p)}%`;
};

/** claude-opus-5-5 reads Opus 5.5; a GPT model keeps its own name. */
const modelName = (model: string) => {
  const m = /^claude-([a-z]+)-(\d+)-(\d+)$/.exec(model);
  return m ? `${m[1][0].toUpperCase()}${m[1].slice(1)} ${m[2]}.${m[3]}` : model;
};

/** Nov 7, the charts' form */
export const monthDay = (day: string) =>
  new Date(`${day}T00:00:00Z`).toLocaleDateString("en-US", {
    day: "numeric",
    month: "short",
    timeZone: "UTC",
  });

const span = (from: string, to: string) =>
  from.slice(0, 7) === to.slice(0, 7)
    ? `${Number(from.slice(8))}–${dayMonth(to)}`
    : `${dayMonth(from)}–${dayMonth(to)}`;

const dayTotal = (x: SpendReport["days"][number]) =>
  Object.values(x.models).reduce((n, v) => n + v, 0);

/** A tile's sparkline over the range's days. */
function TileSpark({
  days,
  vals,
  what,
}: {
  days: string[];
  vals: number[];
  what: string;
}) {
  return (
    <Spark
      vals={vals}
      labels={days.map((day) => `${what}${dayMonth(day)}`)}
      fmt={usd}
    />
  );
}

function Tiles({ d }: { d: SpendReport }) {
  const today = d.days.at(-1)?.day ?? d.week_from;
  const total = d.in_task + d.no_task;
  const parts = [
    { label: "In a task", color: IN_TASK, v: d.in_task },
    { label: "No task", color: NO_TASK, v: d.no_task },
  ];
  const days = d.days.map((x) => x.day);
  const daily = d.days.map(dayTotal);
  // the days the 7-day figure adds up
  const week = days.findIndex((day) => day >= d.week_from);
  // the running total ends at the all-time figure, whatever the range
  const cum = daily.map(
    (_, i) => d.all_time - daily.slice(i + 1).reduce((n, v) => n + v, 0),
  );
  return (
    <section className="card hero fx-sp-hero">
      <div>
        <span className="lbl">Today</span>
        <span className="big">{usd(d.today)}</span>
        <span className="sub">so far · {usd(d.yesterday)} yesterday</span>
        <TileSpark days={days} vals={daily} what="" />
      </div>
      <div>
        <span className="lbl">7 days</span>
        <span className="big">{usd(d.week)}</span>
        <span className="sub">{span(d.week_from, today)}</span>
        <TileSpark days={days.slice(week)} vals={daily.slice(week)} what="" />
      </div>
      <div>
        <span className="lbl">All time</span>
        <span className="big">{usd(d.all_time)}</span>
        <span className="sub">since {dayMonth(d.all_from)}</span>
        <TileSpark days={days} vals={cum} what="All time to " />
      </div>
      <div>
        <span className="lbl">Where it went</span>
        <ShareBar parts={parts} fmt={usd} />
        <Legend
          items={parts}
          value={usd}
          note={(v) => ` · ${share(v, total)}`}
        />
      </div>
    </section>
  );
}

/** The models the charts name, then the rest folded into one. */
function modelSeries(d: SpendReport) {
  const named = new Set(MODEL_COLOURS.map(([m]) => m));
  const others = d.models.filter((m) => !named.has(m.name));
  const groups: (Series & { models: string[] })[] = [
    ...MODEL_COLOURS.filter(([m]) => d.models.some((x) => x.name === m)).map(
      ([m, color]) => ({ label: modelName(m), color, models: [m] }),
    ),
    ...(others.length
      ? [
          {
            label: others.map((m) => modelName(m.name)).join(" + "),
            color: OTHER_MODELS,
            models: others.map((m) => m.name),
          },
        ]
      : []),
  ];
  return groups.map((g) => ({
    ...g,
    cost: d.models
      .filter((m) => g.models.includes(m.name))
      .reduce((n, m) => n + m.cost, 0),
  }));
}

/** shadcn's stacked area: one band per model, so the top edge is the day's total. */
function PerDay({ d }: { d: SpendReport }) {
  const id = useId().replace(/:/g, "");
  const groups = modelSeries(d);
  const n = d.days.length;
  const config: ChartConfig = Object.fromEntries(
    groups.map((g, i) => [`s${i}`, { label: g.label, color: g.color }]),
  );
  const rows = d.days.map((x) => ({
    label: monthDay(x.day),
    day: x.day,
    total: dayTotal(x),
    models: x.models,
    ...Object.fromEntries(
      groups.map((g, i) => [
        `s${i}`,
        g.models.reduce((t, m) => t + (x.models[m] ?? 0), 0),
      ]),
    ),
  }));
  const at = d.days.findIndex((x) => x.day === d.claude_from);
  const started = [
    d.codex_from ? `${dayMonth(d.codex_from)} for Codex` : "",
    d.claude_from ? `${dayMonth(d.claude_from)} for Claude` : "",
  ].filter(Boolean);
  const jump =
    at > 0
      ? `, so the jump on ${dayMonth(d.claude_from)} is partly when recording began`
      : "";
  // the biggest model sits on top, as in the legend's first place
  const stack = groups.map((_, i) => i).reverse();
  return (
    <section className="card fx-sp-8">
      <CardHead
        title="Spend per day"
        sub="by model, IST · the top edge is the total"
      />
      <Legend
        pad
        items={groups.map((g) => ({ ...g, v: g.cost }))}
        value={usd}
      />
      <div className="fx-chart">
        <ChartContainer
          config={config}
          className="aspect-auto h-[230px] w-full"
        >
          <AreaChart data={rows} margin={{ top: 16, right: 12, left: 12 }}>
            <defs>
              {groups.map((g, i) => (
                <linearGradient
                  key={g.label}
                  id={`${id}-${i}`}
                  x1="0"
                  y1="0"
                  x2="0"
                  y2="1"
                >
                  <stop
                    offset="5%"
                    stopColor={`var(--color-s${i})`}
                    stopOpacity={0.8}
                  />
                  <stop
                    offset="95%"
                    stopColor={`var(--color-s${i})`}
                    stopOpacity={0.1}
                  />
                </linearGradient>
              ))}
            </defs>
            <CartesianGrid vertical={false} />
            <XAxis
              dataKey="label"
              tickLine={false}
              axisLine={false}
              tickMargin={8}
              minTickGap={24}
            />
            <ChartTooltip
              cursor={false}
              content={(props) => (
                <ChartTooltipContent
                  active={props.active}
                  label={props.label}
                  // the legend's order; Recharts hands custom content the stacking order
                  payload={[...(props.payload ?? [])].sort(
                    (x, y) =>
                      Number(String(x.dataKey).slice(1)) -
                      Number(String(y.dataKey).slice(1)),
                  )}
                  labelFormatter={(label, p) =>
                    `${label}${p[0]?.payload.day === d.days[n - 1]?.day ? ", still running" : ""} · ${usd(p[0]?.payload.total ?? 0)}`
                  }
                  formatter={(_, name, item) =>
                    // one line per model, the folded ones too
                    groups[Number(String(name).slice(1))]?.models.map((m) =>
                      item.payload?.models[m] ? (
                        <TipRow
                          key={m}
                          color={item.color}
                          name={modelName(m)}
                          value={usd(item.payload.models[m])}
                        />
                      ) : null,
                    )
                  }
                />
              )}
            />
            {stack.map((i) => (
              <Area
                key={groups[i].label}
                dataKey={`s${i}`}
                type="monotone"
                stackId="m"
                stroke={`var(--color-s${i})`}
                fill={`url(#${id}-${i})`}
                fillOpacity={0.4}
              />
            ))}
            {at > 0 ? (
              <ReferenceLine
                x={rows[at].label}
                stroke="var(--line2)"
                strokeDasharray="3 3"
                label={{
                  value: "Claude data starts",
                  position: "insideTopLeft",
                  fill: "var(--ink2)",
                  fontSize: 11,
                }}
              />
            ) : null}
          </AreaChart>
        </ChartContainer>
      </div>
      <p className="fx-sp-note">
        Recorded from {started.join(" and ")}
        {jump}. {dayMonth(d.days.at(-1)?.day ?? "")} is still running.
        {d.unpriced_tokens
          ? ` ${count(d.unpriced_tokens)} tokens on models with no published price are left out.`
          : ""}
      </p>
    </section>
  );
}

function ByModel({ d }: { d: SpendReport }) {
  const total = d.models.reduce((n, m) => n + m.cost, 0);
  const colour = new Map(MODEL_COLOURS);
  return (
    <section className="card fx-sp-4">
      <CardHead title="By model" sub="share of cost" />
      <div className="fx-chart">
        <HBars
          rows={d.models.map((m) => ({
            name: modelName(m.name),
            vals: [m.cost],
            end: `${usd(m.cost)} · ${share(m.cost, total)}`,
            fill: colour.get(m.name) ?? OTHER_MODELS,
          }))}
          series={[{ label: "Cost", color: OTHER_MODELS }]}
          fmt={usd}
          // wide enough for the longest model name; the full name is in its title either way
          nameWidth={128}
        />
      </div>
    </section>
  );
}

function TopTasks({ d }: { d: SpendReport }) {
  const phone = useIsMobile();
  const navigate = useNavigate();
  const shown = d.tasks.reduce((n, t) => n + t.cost, 0);
  const total = d.in_task + d.no_task;
  return (
    <section className="card span6">
      <CardHead
        title="Top 10 tasks"
        sub={`${usd(shown)} of ${usd(d.in_task)} in tasks`}
      />
      {d.tasks.length ? (
        <div className="fx-chart">
          <HBars
            rows={d.tasks.map((t) => ({
              name: t.name,
              vals: [t.cost],
              end: `${usd(t.cost)} · ${share(t.cost, total)}`,
            }))}
            series={[{ label: "In a task", color: IN_TASK }]}
            fmt={usd}
            nameWidth={phone ? 128 : 180}
            onPick={(task) => navigate({ to: "/factory", search: { task } })}
            link={(task, label) => (
              <Link to="/factory" search={{ task }} aria-label={task}>
                {label}
              </Link>
            )}
          />
        </div>
      ) : (
        <EmptyLine className="empty">
          No spend in a task in this range.
        </EmptyLine>
      )}
    </section>
  );
}

function ByService({ d }: { d: SpendReport }) {
  const phone = useIsMobile();
  const cost = (s: SpendReport["services"][number]) => s.in_task + s.no_task;
  const total = d.in_task + d.no_task;
  const top = d.services.slice(0, TOP_SERVICES);
  const rest = d.services.slice(TOP_SERVICES);
  const rows = [
    ...top,
    ...(rest.length
      ? [
          {
            name: `${rest.length} others`,
            in_task: rest.reduce((n, s) => n + s.in_task, 0),
            no_task: rest.reduce((n, s) => n + s.no_task, 0),
          },
        ]
      : []),
  ];
  return (
    <section className="card span6">
      <CardHead
        title="By service"
        sub="No task lives here: mostly always-on sessions"
      />
      <Legend pad items={TASK_SPLIT} />
      <div className="fx-chart">
        <HBars
          rows={rows.map((s) => ({
            name: s.name,
            vals: [s.in_task, s.no_task],
            end: `${usd(cost(s))} · ${share(cost(s), total)}`,
          }))}
          series={TASK_SPLIT}
          fmt={usd}
          nameWidth={phone ? 128 : 180}
        />
      </div>
    </section>
  );
}

/** What one side's LLM calls would cost at list prices, from the same rows as `frontdesk-service tokens`: a task's
 * spend goes to its side, and spend outside any task (the always-on sessions) to Internal. */
export function Spend({ segment }: { segment: LeadSegment }) {
  const [range, setRange] = useState<SpendRange>("30");
  const read = statsReads(segment, range).spend;
  const q = useDashboardRead(read.key, read.fetch, true, instant);
  const d = q.data;
  return (
    <>
      <header className="fx-sp-head">
        <h2>
          Spend
          <span className="hs">
            {segment === "factory"
              ? "factory tasks and always-on sessions"
              : "tasks in cloud and infra"}{" "}
            · estimate at list prices, not the bill
          </span>
        </h2>
        <TabBar
          opts={RANGES}
          cur={range}
          onPick={setRange}
          label="Show spend for"
        />
      </header>
      {q.isError || !d ? (
        <ReadState
          q={q}
          card="card span12"
          reading="Reading spend…"
          what="Spend"
        />
      ) : !d.all_from ? (
        <section className="card span12">
          <EmptyLine className="empty">No spend recorded yet.</EmptyLine>
        </section>
      ) : (
        <>
          <Tiles d={d} />
          <PerDay d={d} />
          <ByModel d={d} />
          <TopTasks d={d} />
          <ByService d={d} />
        </>
      )}
    </>
  );
}
