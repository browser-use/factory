import { useEffect } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { Bar, BarChart, CartesianGrid, LabelList, XAxis } from "recharts";
import {
  type ChartConfig,
  ChartContainer,
  ChartTooltip,
  ChartTooltipContent,
} from "@/components/ui/chart";
import { Tab, Tabs } from "./ViewPicker";
import { useIsMobile } from "@/hooks/use-mobile";
import { useDashboardRead } from "@/lib/dashboard-query";
import { count } from "@/lib/format";
import { instant, statsReads, useWarmPage } from "@/lib/instant";
import {
  type FactoryOverview,
  type OverviewTile,
  type TopCustomer,
  segmentOf,
} from "@/lib/factory";
import { PageBar } from "@/components/factory/Toolbar";
import { kxFonts } from "@/lib/kpi/fonts";
import {
  Collapsible,
  CollapsiblePanel,
  CollapsibleTrigger,
} from "@ui-sdk/react/collapsible";
import { ChevronDownIcon } from "lucide-react";
import { hours } from "@/lib/stats-top";
import { IncidentsChip, StatsTop, useStatsIncidents } from "./StatsTop";
import { CardHead, EmptyLine, ReadState } from "./Card";
import {
  barLabel,
  HBars,
  Legend,
  type Series,
  ShareBar,
  Spark,
  TipRow,
} from "./charts";
import { monthDay, Spend } from "./Spend";

const TONES = ["var(--t5)", "var(--t4)", "var(--t3)"];

const FIXES: Series[] = [
  { label: "reported", color: "var(--stage-6)" },
  { label: "found by us", color: "var(--t4)" },
];

const prs = (v: number) => `${count(v)} ${v === 1 ? "PR" : "PRs"}`;

/** Change against the previous window. */
function Delta({ t, days }: { t: OverviewTile; days: number }) {
  if (!t.prev && !t.n) return <span className="dim">no data yet</span>;
  const d = t.n - t.prev;
  return (
    <span>
      <span className={d >= 0 ? "pos" : "neg"}>
        {d >= 0 ? "+" : "-"}
        {count(Math.round(Math.abs(d)))}
      </span>{" "}
      vs the {days} days before
    </span>
  );
}

function Tile({
  label,
  big,
  sub,
  t,
  days,
  weeks,
  children,
}: {
  label: string;
  big: string;
  sub: React.ReactNode;
  t: OverviewTile;
  days: number;
  weeks: string[];
  children?: React.ReactNode;
}) {
  return (
    <div>
      <span className="lbl">{label}</span>
      <span className="big">{big}</span>
      <span className="sub">{sub}</span>
      {children}
      <span className="sub">
        <Delta t={t} days={days} />
      </span>
      <Spark
        vals={t.spark}
        labels={t.spark.map((_, i) => `7 days from ${weeks[i] ?? ""}`)}
        fmt={(v) => count(Math.round(v))}
      />
    </div>
  );
}

function Shipped({ d }: { d: FactoryOverview }) {
  const parts = Object.entries(d.parts ?? {})
    .sort(([left], [right]) => left.localeCompare(right))
    .map(([label, v], index) => ({
      label,
      color: TONES[index % TONES.length],
      v,
    }));
  if (!parts.length) return null;
  return (
    <>
      <ShareBar parts={parts} fmt={prs} />
      <Legend items={parts} value={count} />
    </>
  );
}

type WeekRow = {
  label: string;
  week: string;
  a: number;
  b: number;
  top: string;
  /** a week with nothing to time: the tooltip says so instead of showing 0 h */
  empty?: boolean;
};

/** shadcn's bar chart, one column per week of the 12; the figure on top keeps each week's exact value. */
function Weeks({
  rows,
  config,
  stacked,
  fmt,
}: {
  rows: WeekRow[];
  config: ChartConfig;
  stacked?: boolean;
  fmt: (v: number) => string;
}) {
  return (
    <ChartContainer config={config} className="aspect-auto h-[220px] w-full">
      <BarChart data={rows} margin={{ top: 20, right: 12, left: 12 }}>
        <CartesianGrid vertical={false} />
        <XAxis
          dataKey="label"
          tickLine={false}
          axisLine={false}
          tickMargin={10}
          minTickGap={8}
        />
        <ChartTooltip
          cursor={false}
          content={
            <ChartTooltipContent
              labelFormatter={(_, p) =>
                `week of ${p[0]?.payload.week}${p[0]?.payload.empty ? " · no timed fixes" : ""}`
              }
              formatter={(v, n, item) =>
                item.payload?.empty ? null : (
                  <TipRow
                    color={item.color}
                    name={config[String(n)]?.label}
                    value={fmt(Number(v))}
                  />
                )
              }
            />
          }
        />
        <Bar
          dataKey="a"
          stackId={stacked ? "w" : undefined}
          // a card-coloured edge parts the stacked segments, which sit close in lightness
          stroke={stacked ? "var(--seg-gap, var(--card))" : undefined}
          strokeWidth={stacked ? 2 : undefined}
          fill="var(--color-a)"
          radius={stacked ? [0, 0, 4, 4] : 4}
        />
        <Bar
          dataKey="b"
          stackId={stacked ? "w" : undefined}
          stroke={stacked ? "var(--seg-gap, var(--card))" : undefined}
          strokeWidth={stacked ? 2 : undefined}
          fill="var(--color-b)"
          radius={stacked ? [4, 4, 0, 0] : 4}
        >
          <LabelList dataKey="top" content={barLabel("top")} />
        </Bar>
      </BarChart>
    </ChartContainer>
  );
}

function Weekly({ d }: { d: FactoryOverview }) {
  const rows = d.weeks.map((w) => ({
    label: monthDay(w.week),
    week: w.week,
    a: w.found,
    b: w.reported,
    top: String(w.found + w.reported || ""),
  }));
  return (
    <section className="card">
      <CardHead
        title="Customer fixes per week"
        sub="live in production, last 12 weeks"
      />
      <Legend pad items={FIXES} />
      <Weeks
        rows={rows}
        stacked
        config={{
          a: { label: "found by us", color: "var(--t4)" },
          b: { label: "reported", color: "var(--stage-6)" },
        }}
        fmt={String}
      />
    </section>
  );
}

/** Median and slowest time to fix per week, side by side; the slowest keeps its figure on top. */
function FixTimes({ d }: { d: FactoryOverview }) {
  const rows = d.weeks.map((w) => ({
    label: monthDay(w.week),
    week: w.week,
    a: w.median_hours ?? 0,
    b: w.slowest_hours ?? 0,
    top: w.slowest_hours == null ? "" : hours(w.slowest_hours),
    empty: w.median_hours == null,
  }));
  return (
    <section className="card">
      <CardHead
        title="Time to fix per week"
        sub="PR opened → live, last 12 weeks"
      />
      <Legend
        pad
        items={[
          { label: "median", color: "var(--stage-6)" },
          { label: "slowest", color: "var(--t4)" },
        ]}
      />
      <Weeks
        rows={rows}
        config={{
          a: { label: "median", color: "var(--stage-6)" },
          b: { label: "slowest", color: "var(--t4)" },
        }}
        fmt={hours}
      />
    </section>
  );
}

/** Customers with the most live fixes over the 12 weeks, split like the weekly chart. */
function TopCustomers({ top }: { top: TopCustomer[] }) {
  const phone = useIsMobile();
  return (
    <section className="card">
      <CardHead
        title="Top customers by fixes"
        sub="live in production, last 12 weeks"
      />
      {top.length ? (
        <>
          <Legend pad items={FIXES} />
          <div className="fx-chart">
            <HBars
              rows={top.map((t) => ({
                name: t.name,
                vals: [t.reported, t.fixes - t.reported],
                end: String(t.fixes),
              }))}
              series={FIXES}
              fmt={String}
              nameWidth={phone ? 120 : 180}
            />
          </div>
        </>
      ) : (
        <EmptyLine className="empty">
          No customer fixes in the last 12 weeks.
        </EmptyLine>
      )}
    </section>
  );
}

function Head({ title, sub }: { title: string; sub?: string }) {
  return (
    <header className="fx-sp-head">
      <h2>
        {title}
        {sub ? <span className="hs">{sub}</span> : null}
      </h2>
    </header>
  );
}

const SIDES = [
  ["product", "Product"],
  ["internal", "Internal"],
] as const;

/** Product | Internal: the whole page shows one side; Product is the bare URL, so it is the default. */
function SideToggle({ view }: { view: "product" | "internal" }) {
  const navigate = useNavigate();
  return (
    <Tabs
      type="single"
      value={view}
      aria-label="Show stats for"
      onValueChange={(v) =>
        v &&
        navigate({
          to: "/factory/stats",
          search: v === "internal" ? { view: "internal" } : {},
        })
      }
      className="fx-tabs"
    >
      {SIDES.map(([v, name]) => (
        <Tab key={v} value={v}>
          {name}
        </Tab>
      ))}
    </Tabs>
  );
}

function Shipping({ d, days }: { d: FactoryOverview; days: number }) {
  const weekLabels = d.weeks.map((w) => monthDay(w.week));
  const factory = d.segment === "factory";
  return (
    <section className="card hero fx-hero fx-two">
      <Tile
        label={`Shipped to production · last ${days} days`}
        big={prs(d.shipped.n)}
        sub={
          factory
            ? "each live when it merged"
            : d.sorted
              ? `customer ${count(d.customer)} · other ${count(d.shipped.n - d.customer)}`
              : "not yet sorted from Internal: every PR counts here"
        }
        t={d.shipped}
        days={days}
        weeks={weekLabels}
      >
        <Shipped d={d} />
      </Tile>
      {factory ? (
        <div>
          <span className="lbl">Production deploys</span>
          <span className="big">On merge</span>
          <span className="sub">each PR goes live when it merges</span>
        </div>
      ) : (
        <Tile
          label={`Production deploys · last ${days} days`}
          big={count(d.deploys.n)}
          sub={`${d.prs_per_deploy.toFixed(1)} PRs per deploy`}
          t={d.deploys}
          days={days}
          weeks={weekLabels}
        />
      )}
    </section>
  );
}

/** The top answers "is the factory moving, and does anything need me?" with tokens below it; Details holds one side at a time, top to bottom: Shipping, Fixes, Customers, Spend. */
export default function Overview() {
  const { view } = useSearch({ from: "/factory/stats" });
  const segment = segmentOf(view);
  const read = statsReads(segment).overview;
  const q = useDashboardRead(read.key, read.fetch, true, instant);
  // the other side loads too, so its tab opens filled
  const warm = useWarmPage();
  useEffect(() => warm("/factory/stats"), [warm]);
  const d = q.data;
  const days = d?.days ?? 7;
  const factory = segment === "factory";
  // a timed fix without a Customers line counts in neither reported nor found
  const fixes = d
    ? d.weeks.some((w) => w.reported + w.found || w.median_hours != null)
    : false;
  const failed = q.isError || !d;
  const incidents = useStatsIncidents();
  return (
    <div className={`kx kx-home kx-app st-page ${kxFonts}`}>
      <PageBar title="Stats">
        <IncidentsChip q={incidents} />
      </PageBar>
      <div className="page">
        <StatsTop />
        <Collapsible className="st-details" defaultOpen={factory}>
          <CollapsibleTrigger className="st-det-trigger">
            <span>
              Details
              <span className="hs">
                weekly fixes, customers, deploys, spend by model and day
              </span>
            </span>
            <ChevronDownIcon aria-hidden />
          </CollapsibleTrigger>
          <CollapsiblePanel className="st-det-panel">
            <SideToggle view={factory ? "internal" : "product"} />
            <Head title="Shipping" />
            {failed ? (
              <ReadState
                q={q}
                what="What shipped"
                card="card span12"
                reading="Reading what shipped…"
              />
            ) : (
              <>
                <Shipping d={d} days={days} />
                <Head
                  title="Fixes"
                  sub="customer fixes live in production, last 12 weeks"
                />
                {fixes || !factory ? (
                  <>
                    <div className="span6 fx-col">
                      <Weekly d={d} />
                    </div>
                    <div className="span6 fx-col">
                      {d.weeks.some((w) => w.median_hours !== undefined) ? (
                        <FixTimes d={d} />
                      ) : null}
                    </div>
                  </>
                ) : (
                  <section className="card span12">
                    <EmptyLine className="empty">
                      No customer fixes: they are product work.
                    </EmptyLine>
                  </section>
                )}
                <Head title="Customers" sub="who the fixes were for" />
                {fixes || !factory ? (
                  <div className="span6 fx-col">
                    {d.top_customers ? (
                      <TopCustomers top={d.top_customers} />
                    ) : null}
                  </div>
                ) : (
                  <section className="card span12">
                    <EmptyLine className="empty">
                      No customers here: they are on the Product side.
                    </EmptyLine>
                  </section>
                )}
              </>
            )}
            <Spend segment={segment} />
          </CollapsiblePanel>
        </Collapsible>
      </div>
    </div>
  );
}
