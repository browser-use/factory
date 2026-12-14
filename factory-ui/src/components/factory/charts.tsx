import { type ReactNode, useId } from "react";
import {
  Area,
  AreaChart,
  Bar,
  BarChart,
  CartesianGrid,
  Cell,
  LabelList,
  type LabelProps,
  Line,
  LineChart,
  ReferenceArea,
  ReferenceLine,
  XAxis,
  type XAxisTickContentProps,
  YAxis,
  type YAxisTickContentProps,
} from "recharts";
import {
  type ChartConfig,
  ChartContainer,
  ChartTooltip,
  ChartTooltipContent,
} from "@/components/ui/chart";

// The Stats page's charts use shadcn's chart component and the shared workspace colours.

/** A name cut to fit about `slots` narrow characters, counting wide ones (CJK, emoji) as two, with an ellipsis. */
export function fit(v: string, slots: number) {
  let used = 0;
  let out = "";
  for (const ch of v) {
    used +=
      /[\u1100-\u115F\u2E80-\uA4CF\uAC00-\uD7A3\uF900-\uFAFF\uFE30-\uFE4F\uFF00-\uFF60\uFFE0-\uFFE6]|\p{Extended_Pictographic}/u.test(
        ch,
      )
        ? 2
        : 1;
    if (used > slots) return `${out}…`;
    out += ch;
  }
  return out;
}

/** One series: keyed by position, since a model name like gpt-6.1-terra can't name a CSS variable. */
export type Series = { label: string; color: string };

const config = (series: Series[]): ChartConfig =>
  Object.fromEntries(
    series.map((s, i) => [`s${i}`, { label: s.label, color: s.color }]),
  );

/** A chart's colour key: a swatch and label per series, then its value in bold and a note when it has one. */
export function Legend({
  items,
  value = String,
  note,
  pad,
}: {
  items: (Series & { v?: number })[];
  value?: (v: number) => ReactNode;
  note?: (v: number) => string;
  /** on the card's padding, as a block */
  pad?: boolean;
}) {
  const Tag = pad ? "div" : "span";
  return (
    <Tag className={`fx-legend font-medium${pad ? " fx-pad" : ""}`}>
      {items.map((s) => (
        <span key={s.label}>
          <i style={{ background: s.color }} />
          {s.label}
          {s.v == null ? null : (
            <>
              {" "}
              <b>{value(s.v)}</b>
              {note?.(s.v)}
            </>
          )}
        </span>
      ))}
    </Tag>
  );
}

/** A tooltip line: swatch, name, and the value as the page writes it. */
export function TipRow({
  color,
  name,
  value,
}: {
  color?: string;
  name: ReactNode;
  value: string;
}) {
  return (
    <div className="flex w-full items-center gap-2">
      {color ? (
        <span
          className="size-2.5 shrink-0 rounded-[2px]"
          style={{ background: color }}
        />
      ) : null}
      <span className="text-muted-foreground">{name}</span>
      <span className="ml-auto font-mono font-medium text-foreground tabular-nums">
        {value}
      </span>
    </div>
  );
}

/** A bar's figure on one line in the secondary ink, at its end or on top; Recharts' own label wraps to the bar's width. */
export const barLabel =
  (side: "right" | "top") =>
  ({ x, y, width, height, value }: LabelProps) => {
    const [bx, by, w, h] = [x, y, width, height].map(Number);
    if (value == null || value === "") return null;
    return side === "right" ? (
      <text
        x={bx + w + 8}
        y={by + h / 2}
        dy={4}
        className="fill-[var(--ink2)] tabular-nums"
        fontSize={12}
      >
        {String(value ?? "")}
      </text>
    ) : (
      <text
        x={bx + w / 2}
        y={by - 6}
        textAnchor="middle"
        className="fill-[var(--ink2)] tabular-nums"
        style={{ fontSize: "var(--fd-t-11)" }}
      >
        {String(value ?? "")}
      </text>
    );
  };

/** A tile's sparkline: shadcn's gradient area, one tooltip per point. */
export function Spark({
  vals,
  labels,
  fmt,
}: {
  vals: number[];
  labels: string[];
  fmt: (v: number) => string;
}) {
  const id = `spark${useId().replace(/:/g, "")}`;
  // nothing to draw: say so, not a bare grey rule
  if (!vals.some((v) => v > 0))
    return (
      <span className="flex h-12 items-end text-xs text-muted-foreground">
        No data in this range
      </span>
    );
  return (
    <ChartContainer
      config={{ v: { color: "var(--fg)" } }}
      className="aspect-auto h-12 w-full"
    >
      <AreaChart
        data={vals.map((v, i) => ({ label: labels[i], v }))}
        margin={{ top: 4, right: 0, bottom: 0, left: 0 }}
      >
        <defs>
          <linearGradient id={id} x1="0" y1="0" x2="0" y2="1">
            <stop offset="5%" stopColor="var(--color-v)" stopOpacity={0.3} />
            <stop offset="95%" stopColor="var(--color-v)" stopOpacity={0.02} />
          </linearGradient>
        </defs>
        <XAxis dataKey="label" hide />
        <ChartTooltip
          cursor={false}
          content={
            <ChartTooltipContent
              formatter={(v) => <TipRow name="" value={fmt(Number(v))} />}
            />
          }
        />
        {/* monotone, not shadcn's natural: a natural curve dips below zero between real points */}
        <Area
          dataKey="v"
          type="monotone"
          stroke="var(--color-v)"
          strokeWidth={1.6}
          fill={`url(#${id})`}
        />
      </AreaChart>
    </ChartContainer>
  );
}

function stackTooltip(
  series: Series[],
  fmt: (v: number) => string,
  hideLabel = false,
) {
  return (
    <ChartTooltip
      cursor={false}
      content={
        <ChartTooltipContent
          hideLabel={hideLabel}
          formatter={(v, n, item) => (
            <TipRow
              color={
                hideLabel ? item.color : (item.payload?.color ?? item.color)
              }
              name={series[Number(String(n).slice(1))]?.label}
              value={fmt(Number(v))}
            />
          )}
        />
      }
    />
  );
}

const stackSegment = (index: number) => ({
  dataKey: `s${index}`,
  stackId: "a",
  fill: `var(--color-s${index})`,
  // a card-coloured edge parts the stacked segments, which sit close in lightness
  stroke: "var(--seg-gap, var(--card))",
  strokeWidth: 2,
});

/** Shares of one whole as a single stacked bar; the legend with exact amounts stays beside it as text. */
export function ShareBar({
  parts,
  fmt,
}: {
  parts: (Series & { v: number })[];
  fmt: (v: number) => string;
}) {
  const shown = parts.filter((p) => p.v > 0);
  const total = shown.reduce((n, p) => n + p.v, 0);
  if (!total) return <span className="fx-bar" aria-hidden />;
  const last = shown.length - 1;
  return (
    <ChartContainer
      config={config(shown)}
      className="aspect-auto h-2.5 w-full"
      aria-hidden
    >
      <BarChart
        data={[Object.fromEntries(shown.map((p, i) => [`s${i}`, p.v]))]}
        layout="vertical"
        margin={{ top: 0, right: 0, bottom: 0, left: 0 }}
        barCategoryGap={0}
      >
        <XAxis type="number" hide domain={[0, total]} />
        <YAxis type="category" hide />
        {stackTooltip(shown, fmt, true)}
        {shown.map((p, i) => (
          <Bar
            key={p.label}
            {...stackSegment(i)}
            radius={[
              i ? 0 : 3,
              i === last ? 3 : 0,
              i === last ? 3 : 0,
              i ? 0 : 3,
            ]}
          />
        ))}
      </BarChart>
    </ChartContainer>
  );
}

export type HRow = {
  name: string;
  vals: number[];
  /** the label at the bar's end */
  end: string;
  /** a colour for this row alone, when the rows are one series */
  fill?: string;
};

/** shadcn's horizontal bar chart: names on the left, stacked series, the exact amount at each bar's end. */
export function HBars({
  rows,
  series,
  fmt,
  nameWidth,
  onPick,
  link,
}: {
  rows: HRow[];
  series: Series[];
  fmt: (v: number) => string;
  nameWidth: number;
  onPick?: (name: string) => void;
  /** wraps a row's name in a link, so the row keeps keyboard focus and open-in-new-tab */
  link?: (name: string, label: ReactNode) => ReactNode;
}) {
  const last = series.length - 1;
  // each row's figure and rounded end sit on its last segment with a value: Recharts draws nothing for a zero
  const ends = rows.map((r) =>
    r.vals.reduce((k, v, i) => (v > 0 ? i : k), last),
  );
  // about 7px a character at 12px; longer names end in an ellipsis
  const chars = Math.floor((nameWidth - 8) / 7);
  const short = (v: string) =>
    v.length > chars ? `${v.slice(0, chars - 1)}…` : v;
  return (
    <ChartContainer
      config={config(series)}
      // names in the primary ink at 500; Recharts 3 names a tick's group .recharts-cartesian-axis-tick-label
      className="aspect-auto w-full [&_.recharts-cartesian-axis-tick-label_text]:fill-[var(--ink1)] [&_.recharts-cartesian-axis-tick-label_text]:font-medium"
      style={{ height: rows.length * 32 + 8 }}
    >
      <BarChart
        data={rows.map((r, j) => ({
          name: r.name,
          [`end${ends[j]}`]: r.end,
          // not `fill`: a row field of that name overrides the bars' own colour
          color: r.fill,
          ...Object.fromEntries(r.vals.map((v, i) => [`s${i}`, v])),
        }))}
        layout="vertical"
        margin={{ top: 0, right: 112, bottom: 0, left: 0 }}
        barCategoryGap={6}
      >
        <YAxis
          dataKey="name"
          type="category"
          tickLine={false}
          axisLine={false}
          tickMargin={8}
          width={nameWidth}
          tickFormatter={short}
          tick={({ x, y, payload }: YAxisTickContentProps) => {
            const name = String(payload.value);
            const label = (
              <text
                x={x}
                y={y}
                dy={4}
                textAnchor="end"
                className={link ? "hover:fill-foreground" : undefined}
              >
                <title>{name}</title>
                {short(name)}
              </text>
            );
            return link ? link(name, label) : label;
          }}
        />
        <XAxis type="number" hide />
        {stackTooltip(series, fmt)}
        {series.map((s, i) => (
          <Bar
            key={s.label}
            {...stackSegment(i)}
            className={onPick ? "cursor-pointer" : undefined}
            onClick={
              onPick
                ? (d: { payload?: { name: string } }) =>
                    d.payload && onPick(d.payload.name)
                : undefined
            }
          >
            {rows.map((r, j) => (
              <Cell
                key={r.name}
                fill={r.fill ?? `var(--color-s${i})`}
                // Recharts reads a bar's corners from its cell; the types only allow one radius
                {...({ radius: ends[j] === i ? [0, 4, 4, 0] : 0 } as object)}
              />
            ))}
            <LabelList dataKey={`end${i}`} content={barLabel("right")} />
          </Bar>
        ))}
      </BarChart>
    </ChartContainer>
  );
}

/** A tile's trend: one point per day as shadcn's line chart, the last one marked, and a reference value as a dashed line. */
export function Trend({
  points,
  reference,
  fmt,
  label,
}: {
  points: { label: string; v: number | null }[];
  reference: number | null;
  fmt: (v: number) => string;
  /** what the dashed line is, in its tooltip */
  label: string;
}) {
  const last = points.length - 1;
  return (
    <ChartContainer
      config={{ v: { label: "Median", color: "var(--t5)" } }}
      className="aspect-auto h-6 w-full"
    >
      <LineChart
        data={points}
        margin={{ top: 3, right: 4, bottom: 3, left: 4 }}
      >
        <XAxis dataKey="label" hide />
        <YAxis hide domain={[0, "dataMax"]} />
        <ChartTooltip
          cursor={false}
          content={
            <ChartTooltipContent
              formatter={(v, _n, item) => (
                <TipRow
                  name={item.payload?.label}
                  value={v == null ? "none live" : fmt(Number(v))}
                />
              )}
            />
          }
        />
        {reference != null ? (
          <ReferenceLine
            y={reference}
            stroke="var(--t3)"
            strokeDasharray="3 3"
            ifOverflow="extendDomain"
            label={{ value: label, position: "insideTopRight", fontSize: 0 }}
          />
        ) : null}
        <Line
          dataKey="v"
          type="monotone"
          connectNulls={false}
          stroke="var(--color-v)"
          strokeWidth={1.6}
          isAnimationActive={false}
          dot={({
            cx,
            cy,
            index,
          }: {
            cx?: number;
            cy?: number;
            index?: number;
          }) =>
            index === last && cx != null && cy != null ? (
              <circle key="now" cx={cx} cy={cy} r={3} fill="var(--stage-6)" />
            ) : (
              <g key={index} />
            )
          }
        />
      </LineChart>
    </ChartContainer>
  );
}

/** Columns with their count on top; each column may take its own colour (a stuck range in the alarm colour). */
export function Columns({
  rows,
  name,
  fmt = String,
  className = "h-full",
}: {
  rows: { label: string; v: number; fill?: string; tip?: string }[];
  /** what the values count, in the tooltip */
  name: string;
  fmt?: (v: number) => string;
  className?: string;
}) {
  return (
    <ChartContainer
      config={{ v: { label: name, color: "var(--t4)" } }}
      className={`aspect-auto w-full ${className}`}
    >
      <BarChart data={rows} margin={{ top: 18, right: 0, bottom: 0, left: 0 }}>
        <XAxis
          dataKey="label"
          tickLine={false}
          axisLine={false}
          tickMargin={6}
          interval={0}
        />
        <ChartTooltip
          cursor={false}
          content={
            <ChartTooltipContent
              formatter={(v, _n, item) => (
                <TipRow
                  color={item.payload?.fill ?? "var(--color-v)"}
                  name={item.payload?.tip ?? name}
                  value={fmt(Number(v))}
                />
              )}
            />
          }
        />
        <Bar dataKey="v" radius={4} isAnimationActive={false} minPointSize={0}>
          {rows.map((r) => (
            <Cell key={r.label} fill={r.fill ?? "var(--color-v)"} />
          ))}
          <LabelList dataKey="v" content={barLabel("top")} />
        </Bar>
      </BarChart>
    </ChartContainer>
  );
}

export type FlowWeek = {
  label: string;
  opened: number;
  closed: number;
  /** what the closed line draws: the count, held at the top of the scale when it runs over */
  shown: number;
  /** the figure above a point that runs over the scale */
  over?: string;
  /** the closed figure under its point, so it never sits on the opened one */
  below?: string;
  /** a week before the history, shaded */
  shade?: boolean;
  /** the second line of the week's label: its median days to done */
  sub: string;
};

/** Opened against closed per week as shadcn's line chart, both on one scale; weeks before the history shaded. */
export function FlowLines({
  weeks,
  scale,
  className = "h-full",
}: {
  weeks: FlowWeek[];
  scale: number;
  className?: string;
}) {
  const shaded = weeks.filter((w) => w.shade);
  return (
    <ChartContainer
      config={{
        opened: { label: "Opened", color: "var(--t5)" },
        shown: { label: "Closed", color: "var(--stage-6)" },
      }}
      className={`aspect-auto w-full ${className}`}
    >
      <LineChart
        data={weeks}
        margin={{ top: 22, right: 28, bottom: 0, left: 28 }}
      >
        <CartesianGrid vertical={false} />
        <YAxis hide domain={[0, scale]} allowDataOverflow />
        <XAxis
          dataKey="label"
          tickLine={false}
          axisLine={false}
          interval="preserveStartEnd"
          minTickGap={12}
          height={50}
          tick={({ x, y, payload }: XAxisTickContentProps) => (
            <g transform={`translate(${x},${y})`}>
              {/* clear of the closed figures drawn under their points */}
              <text textAnchor="middle" dy={28}>
                {String(payload.value)}
              </text>
              <text textAnchor="middle" dy={42} className="fill-[var(--ink3)]">
                {/* by label: preserveStartEnd skips ticks, so the tick's index is not the week's */}
                {weeks.find((w) => w.label === payload.value)?.sub}
              </text>
            </g>
          )}
        />
        {shaded.length ? (
          <ReferenceArea
            x1={shaded[0].label}
            x2={shaded[shaded.length - 1].label}
            fill="var(--tint2)"
            fillOpacity={0.5}
            stroke="none"
            ifOverflow="visible"
          />
        ) : null}
        <ChartTooltip
          cursor={false}
          content={
            <ChartTooltipContent
              labelFormatter={(_, p) => `Week of ${p[0]?.payload.label}`}
              formatter={(_v, n, item) => (
                <TipRow
                  color={item.color}
                  name={n === "shown" ? "Closed" : "Opened"}
                  value={String(
                    n === "shown" ? item.payload?.closed : item.payload?.opened,
                  )}
                />
              )}
            />
          }
        />
        <Line
          dataKey="opened"
          stroke="var(--color-opened)"
          strokeWidth={2}
          isAnimationActive={false}
          dot={{ r: 3, fill: "var(--color-opened)", strokeWidth: 0 }}
        >
          <LabelList
            dataKey="opened"
            position="top"
            offset={8}
            className="fill-[var(--ink2)]"
            fontSize={11}
          />
        </Line>
        <Line
          dataKey="shown"
          stroke="var(--color-shown)"
          strokeWidth={2}
          isAnimationActive={false}
          dot={{ r: 3, fill: "var(--color-shown)", strokeWidth: 0 }}
        >
          <LabelList
            dataKey="over"
            position="top"
            offset={8}
            className="fill-[var(--ink2)]"
            fontSize={11}
          />
          <LabelList
            dataKey="below"
            position="bottom"
            offset={8}
            className="fill-[var(--ink2)]"
            fontSize={11}
          />
        </Line>
      </LineChart>
    </ChartContainer>
  );
}

/** Today's cost per name as shadcn's horizontal bars, the 7-day daily average as a tick across each bar, the amount in
 * its own column on the right so the tick never covers it. */
export function TickBars({
  rows,
  fmt,
  nameWidth = 120,
}: {
  rows: { name: string; today: number; avg: number }[];
  fmt: (v: number) => string;
  nameWidth?: number;
}) {
  const short = (v: string) => fit(v, Math.floor((nameWidth - 8) / 7) - 1);
  return (
    <ChartContainer
      config={{
        today: { label: "Today", color: "var(--t4)" },
        avg: { label: "7-day average", color: "var(--ink1)" },
      }}
      className="aspect-auto w-full [&_.recharts-cartesian-axis-tick-label_text]:fill-[var(--ink2)]"
      style={{ height: rows.length * 28 }}
    >
      <BarChart
        data={rows.map((r) => ({ ...r, end: fmt(r.today) }))}
        layout="vertical"
        margin={{ top: 0, right: 0, bottom: 0, left: 0 }}
        barSize={6}
        barGap={-6}
      >
        <YAxis
          dataKey="name"
          type="category"
          tickLine={false}
          axisLine={false}
          interval={0}
          width={nameWidth}
          tick={({ x, y, payload }: YAxisTickContentProps) => (
            <text x={x} y={y} dy={4} textAnchor="end">
              <title>{String(payload.value)}</title>
              {short(String(payload.value))}
            </text>
          )}
        />
        <YAxis
          yAxisId="end"
          orientation="right"
          dataKey="end"
          type="category"
          tickLine={false}
          axisLine={false}
          interval={0}
          width={64}
          className="tabular-nums"
        />
        <XAxis type="number" hide domain={[0, "dataMax"]} />
        <ChartTooltip
          cursor={false}
          content={
            <ChartTooltipContent
              formatter={(v, n, item) => (
                <TipRow
                  color={item.color}
                  name={n === "avg" ? "7-day average" : "Today"}
                  value={fmt(Number(v))}
                />
              )}
            />
          }
        />
        <Bar
          dataKey="today"
          fill="var(--color-today)"
          radius={3}
          isAnimationActive={false}
          background={{ fill: "var(--line)", radius: 3 }}
        />
        <Bar
          dataKey="avg"
          isAnimationActive={false}
          shape={({
            x,
            y,
            width,
            height,
          }: {
            x?: number;
            y?: number;
            width?: number;
            height?: number;
          }) =>
            x == null || y == null || width == null || height == null ? (
              <g />
            ) : (
              <rect
                x={x + width - 1}
                y={y - 4}
                width={2}
                height={height + 8}
                fill="var(--color-avg)"
              />
            )
          }
        />
      </BarChart>
    </ChartContainer>
  );
}
