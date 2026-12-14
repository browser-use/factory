// How hard the factory's agents are working, how much its viewer asked of them, and what it came to: output tokens of every
// LLM call, the viewer's own messages and the impact score of the viewer's desks, from the service's /live/activity
// (per-minute token totals of the last hour, hourly ones of the last 7 days, and every quarter hour the viewer sent messages
// or scored in). The Front desk's menu opens them as Stats: the 24-hour score, the best day's score and the score per day
// over two weeks, then today's messages and the viewer's best day, and the last 24 hours and 7 days with output tokens (left
// axis) and messages (right axis) in one plot each. Days and hours are the viewer's own (the browser's time zone). A read
// that fails (an older service answers 404) says so; one without `points` shows no score; one without `sent` shows the
// tokens only.
import { Trophy } from "lucide-react";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { PhoneListDrawer } from "@/components/factory/PhoneListDrawer";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { apiService } from "@/lib/api";
import { useDashboardRead } from "@/lib/dashboard-query";
import { nextMark, onLanded, pendingToday, useSends } from "@/lib/sent-today";
import { cn } from "@/lib/utils";

type Point = { at: string; output: number };

export type Activity = {
  /** The last 60 minutes, oldest first; the last entry is the last full minute. */
  minutes: Point[];
  /** The last 168 hours, oldest first; the last entry is the hour so far. */
  hours: Point[];
  /** The sessions that generated the most over the last 7 days, busiest first. */
  sessions: { name: string; output: number }[];
  /** Every quarter hour (UTC) the viewer sent messages in, oldest first: main chat, threads and side chats. An older
   * service sends whole hours. */
  sent?: { at: string; n: number }[];
  /** Every quarter hour (UTC) of the last 15 days the viewer's desks scored impact points in, oldest first, with the points
   * (halves allowed). */
  points?: { at: string; n: number }[];
  /** The best day ever of those desks, in the time zone the page sent (YYYY-MM-DD); null before the first points. */
  points_best?: { day: string; n: number } | null;
};

/** The activity, refreshed every 15 seconds while the page is visible and after each send lands; none while the first read
 * runs or the last one failed (an older service answers 404), so an old count never shows as the last hour, and `failed`
 * says which. pending is the messages sent today that the last read can't hold: it started before they settled. */
export function useActivity() {
  const q = useDashboardRead(
    ["front-desk-activity", 5],
    async (signal) => {
      const started = nextMark();
      return { a: await apiService.getFrontDeskActivity(signal), started };
    },
    true,
    { retry: false },
  );
  const { refetch } = q;
  useEffect(
    () => onLanded(() => void refetch({ cancelRefetch: true })),
    [refetch],
  );
  const sends = useSends();
  if (q.isError || !q.data) return { live: undefined, failed: q.isError };
  return {
    live: {
      a: q.data.a,
      pending: pendingToday(sends, q.data.started, new Date()),
    },
    failed: false,
  };
}

/** 4.4k, 812, 1.2M */
export function tokens(n: number) {
  if (n >= 1e6) return `${(n / 1e6).toFixed(1).replace(/\.0$/, "")}M`;
  if (n >= 1e3) return `${(n / 1e3).toFixed(1).replace(/\.0$/, "")}k`;
  return String(n);
}

const sum = (ps: Point[]) => ps.reduce((s, p) => s + p.output, 0);

/** Bars of the given values, scaled to the largest, so a quiet hour still shows its shape; the last bar is the live one. */
function Bars({
  vals,
  w,
  h,
  gap = 1,
  className,
}: {
  vals: number[];
  w: number;
  h: number;
  gap?: number;
  className?: string;
}) {
  const max = Math.max(...vals, 1);
  const step = w / vals.length;
  return (
    <svg
      width={w}
      height={h}
      viewBox={`0 0 ${w} ${h}`}
      preserveAspectRatio="none"
      aria-hidden="true"
      className={cn("shrink-0", className)}
    >
      {vals.map((v, i) => {
        const bh = v ? Math.max(1.5, (v / max) * h) : 1;
        return (
          <rect
            // biome-ignore lint/suspicious/noArrayIndexKey: one bar per minute or hour, in a fixed order
            key={i}
            x={i * step}
            y={h - bh}
            width={Math.max(0.5, step - gap)}
            height={bh}
            className={
              v
                ? i === vals.length - 1
                  ? "fill-foreground"
                  : "fill-muted-foreground/60"
                : "fill-muted-foreground/25"
            }
          />
        );
      })}
    </svg>
  );
}

type Slot = { at: Date; tokens: number; messages: number };

const localDay = (d: Date) =>
  new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();

/** The stats the panel shows, in the browser's time zone: the last 24 hours and the last 7 days (today last) with tokens
 * and messages, today's messages, and the best day ever (the first to reach its count). Messages come per quarter hour, so
 * each counts on its own local day even where hours start at :30; in the hourly plot they join the token hour they fall in. */
export function stats(a: Activity, now = new Date()) {
  const sentAt = new Map<number, number>();
  const perDay = new Map<number, number>();
  for (const s of a.sent ?? []) {
    const at = Date.parse(s.at);
    const hour = Math.floor(at / 3_600_000) * 3_600_000;
    sentAt.set(hour, (sentAt.get(hour) ?? 0) + s.n);
    const day = localDay(new Date(at));
    perDay.set(day, (perDay.get(day) ?? 0) + s.n);
  }
  const hours: Slot[] = a.hours.slice(-24).map((p) => ({
    at: new Date(p.at),
    tokens: p.output,
    messages: sentAt.get(Date.parse(p.at)) ?? 0,
  }));
  const tokensPerDay = new Map<number, number>();
  for (const p of a.hours) {
    const day = localDay(new Date(p.at));
    tokensPerDay.set(day, (tokensPerDay.get(day) ?? 0) + p.output);
  }
  const days: Slot[] = Array.from({ length: 7 }, (_, i) => {
    const at = new Date(
      now.getFullYear(),
      now.getMonth(),
      now.getDate() - 6 + i,
    );
    return {
      at,
      tokens: tokensPerDay.get(at.getTime()) ?? 0,
      messages: perDay.get(at.getTime()) ?? 0,
    };
  });
  let best: { n: number; at: Date } | undefined;
  for (const [day, n] of [...perDay].sort((x, y) => x[0] - y[0]))
    if (!best || n > best.n) best = { n, at: new Date(day) };
  return { hours, days, today: days[6].messages, best };
}

/** How many days the score chart shows, today last. */
export const SCORE_DAYS = 14;

/** The impact score, in the browser's time zone: the last 24 hours, each of the last SCORE_DAYS days (today last), and the
 * best day ever (the service works it out in the time zone the page sends, the first day to reach its score). */
export function scoreStats(a: Activity, now = new Date()) {
  const from = now.getTime() - 24 * 3_600_000;
  let last24 = 0;
  const perDay = new Map<number, number>();
  for (const p of a.points ?? []) {
    const at = Date.parse(p.at);
    // a quarter that ends inside the window counts whole: entries come per quarter, so the 24 hours start on a quarter
    if (at + 15 * 60_000 > from && at <= now.getTime()) last24 += p.n;
    const day = localDay(new Date(at));
    perDay.set(day, (perDay.get(day) ?? 0) + p.n);
  }
  const days = Array.from({ length: SCORE_DAYS }, (_, i) => {
    const at = new Date(
      now.getFullYear(),
      now.getMonth(),
      now.getDate() - SCORE_DAYS + 1 + i,
    );
    return { at, n: perDay.get(at.getTime()) ?? 0 };
  });
  const b = a.points_best;
  const [y, m, d] = b ? b.day.split("-").map(Number) : [];
  const best = b ? { n: b.n, at: new Date(y, m - 1, d) } : undefined;
  return { last24, days, best };
}

/** 12.5, 3, 0: points come in halves. */
export const score = (n: number) => String(Math.round(n * 2) / 2);

/** The top of an axis: 1, 2, 2.5 or 5 times a power of ten, at least max. */
export function niceMax(max: number) {
  if (max <= 0) return 1;
  const e = 10 ** Math.floor(Math.log10(max));
  const f = max / e;
  return (f <= 1 ? 1 : f <= 2 ? 2 : f <= 2.5 ? 2.5 : f <= 5 ? 5 : 10) * e;
}

/** The top of the message axis: round, at least 2 and even, so its middle tick is a whole message too. */
export function messageMax(max: number) {
  return Math.ceil(niceMax(Math.max(2, max * 1.1)) / 2) * 2;
}

const W = 384;
const PAD = { l: 34, r: 26, t: 10, b: 18 };

function gridLines(
  pad: typeof PAD,
  pw: number,
  ph: number,
  ink: string,
  left: (tick: number) => string,
  right?: (tick: number) => ReactNode,
) {
  return [0, 1, 2].map((tick) => {
    const gy = pad.t + ph - (ph * tick) / 2;
    const line = { x1: pad.l, x2: pad.l + pw, y1: gy, y2: gy };
    return (
      <g key={tick}>
        <line {...line} className="stroke-border" />
        <text
          x={pad.l - 6}
          y={gy + 3.5}
          textAnchor="end"
          className={`${ink} tabular-nums`}
        >
          {left(tick / 2)}
        </text>
        {right && (
          <text
            x={pad.l + pw + 6}
            y={gy + 3.5}
            className="fill-primary tabular-nums"
          >
            {right(tick / 2)}
          </text>
        )}
      </g>
    );
  });
}

/** One plot of tokens (bars, left axis) and messages (line with dots, right axis); the last slot is the one so far. */
function Plot({
  slots,
  label,
  every,
  messages,
  title,
}: {
  slots: Slot[];
  label: (d: Date) => string;
  every: number;
  messages: boolean;
  title: string;
}) {
  const h = 112;
  const pw = W - PAD.l - PAD.r;
  const ph = h - PAD.t - PAD.b;
  const tmax = niceMax(Math.max(...slots.map((s) => s.tokens)) * 1.05);
  const mmax = messageMax(Math.max(...slots.map((s) => s.messages)));
  const step = pw / slots.length;
  const bw = step * 0.62;
  const y = (v: number, max: number) => PAD.t + ph - (ph * v) / max;
  const dots = slots.map((s, i) => ({
    x: PAD.l + i * step + step / 2,
    y: y(s.messages, mmax),
    v: s.messages,
  }));
  const few = slots.length <= 7;
  return (
    <svg
      viewBox={`0 0 ${W} ${h}`}
      role="img"
      aria-label={title}
      className="block h-auto w-full overflow-visible text-[length:var(--fd-t-10)]"
    >
      {gridLines(
        PAD,
        pw,
        ph,
        "fill-tokens",
        (tick) => tokens(tmax * tick),
        messages
          ? (tick) => {
              const value = mmax * tick;
              return Number.isInteger(value) ? value : value.toFixed(1);
            }
          : undefined,
      )}
      {slots.map((s, i) => {
        const bh = s.tokens ? Math.max(1, (ph * s.tokens) / tmax) : 0;
        return (
          <rect
            key={s.at.getTime()}
            x={PAD.l + i * step + (step - bw) / 2}
            y={PAD.t + ph - bh}
            width={bw}
            height={bh}
            rx={1.5}
            className={cn(
              "fill-tokens",
              i === slots.length - 1 ? "opacity-90" : "opacity-55",
            )}
          />
        );
      })}
      {messages ? (
        <>
          <polyline
            points={dots.map((d) => `${d.x},${d.y}`).join(" ")}
            className="fill-none stroke-primary [stroke-linejoin:round] [stroke-width:2]"
          />
          {dots.map((d, i) =>
            d.v || few ? (
              <circle
                key={slots[i].at.getTime()}
                cx={d.x}
                cy={d.y}
                r={few ? (i === dots.length - 1 ? 4.5 : 3.2) : 2.2}
                className="fill-primary stroke-card [stroke-width:1.5]"
              />
            ) : null,
          )}
        </>
      ) : null}
      {slots.map((s, i) =>
        i % every === 0 || i === slots.length - 1 ? (
          <text
            key={s.at.getTime()}
            x={PAD.l + i * step + step / 2}
            y={h - 4}
            textAnchor="middle"
            className="fill-muted-foreground"
          >
            {label(s.at)}
          </text>
        ) : null,
      )}
    </svg>
  );
}

/** The score per day: one bar each, today's and the best day's stronger, with the best day's score above its bar. */
function ScorePlot({
  days,
  best,
}: {
  days: { at: Date; n: number }[];
  best?: { n: number; at: Date };
}) {
  const h = 100;
  const pad = { ...PAD, r: 8, t: 16 };
  const pw = W - pad.l - pad.r;
  const ph = h - pad.t - pad.b;
  const max = niceMax(Math.max(...days.map((d) => d.n), 1) * 1.05);
  const step = pw / days.length;
  const bw = step * 0.62;
  const bestAt = best?.at.getTime();
  return (
    <svg
      viewBox={`0 0 ${W} ${h}`}
      role="img"
      aria-label={`Impact score per day, last ${days.length} days`}
      className="block h-auto w-full overflow-visible text-[length:var(--fd-t-10)]"
    >
      {gridLines(pad, pw, ph, "fill-score", (tick) => score(max * tick))}
      {days.map((d, i) => {
        const bh = d.n ? Math.max(1.5, (ph * d.n) / max) : 0;
        const x = pad.l + i * step + (step - bw) / 2;
        const isBest = d.at.getTime() === bestAt;
        return (
          <g key={d.at.getTime()}>
            <rect
              x={x}
              y={pad.t + ph - bh}
              width={bw}
              height={bh}
              rx={1.5}
              className={cn(
                "fill-score",
                isBest || i === days.length - 1 ? "opacity-95" : "opacity-50",
              )}
            />
            {isBest ? (
              <text
                x={x + bw / 2}
                y={pad.t + ph - bh - 4}
                textAnchor="middle"
                className="fill-score font-semibold tabular-nums"
              >
                {score(d.n)}
              </text>
            ) : null}
          </g>
        );
      })}
      {days.map((d, i) =>
        (days.length - 1 - i) % 3 === 0 ? (
          <text
            key={d.at.getTime()}
            x={pad.l + i * step + step / 2}
            y={h - 4}
            textAnchor="middle"
            className="fill-muted-foreground"
          >
            {i === days.length - 1 ? "Today" : dayLabel(d.at)}
          </text>
        ) : null,
      )}
    </svg>
  );
}

const dayLabel = (d: Date) =>
  d.toLocaleDateString(undefined, { day: "numeric", month: "short" });

/** The score part of the stats: the last 24 hours, the best day, and the score per day. */
function Score({ a }: { a: Activity }) {
  const { last24, days, best } = scoreStats(a);
  return (
    <>
      <div className="grid grid-cols-2 gap-2">
        <Tile
          label="Impact score, last 24 h"
          value={<span className="text-score">{score(last24)}</span>}
          sub={`Today ${score(days[days.length - 1].n)}`}
        />
        <Tile
          label="Best day"
          value={<span className="text-score">{best ? score(best.n) : 0}</span>}
          sub={
            best ? (
              <>
                <Trophy className="size-3.5 shrink-0" aria-hidden="true" />
                {best.at.getTime() === localDay(new Date())
                  ? "Today"
                  : best.at.toLocaleDateString(undefined, {
                      day: "numeric",
                      month: "short",
                      year:
                        best.at.getFullYear() === new Date().getFullYear()
                          ? undefined
                          : "numeric",
                    })}
              </>
            ) : (
              "No points yet"
            )
          }
        />
      </div>
      <section className="flex flex-col gap-1">
        <span className={caption}>
          Impact score per day, last {days.length} days
        </span>
        <ScorePlot days={days} best={best} />
      </section>
    </>
  );
}

/** 3 PM, or 11:30 PM where hours start at :30 (India). */
export const hourLabel = (d: Date) =>
  d.toLocaleTimeString("en-US", {
    hour: "numeric",
    minute: d.getMinutes() ? "2-digit" : undefined,
  });
const weekday = (d: Date) =>
  d.toLocaleDateString(undefined, { weekday: "short" });
const zone = () =>
  new Intl.DateTimeFormat(undefined, { timeZoneName: "short" })
    .formatToParts(new Date())
    .find((p) => p.type === "timeZoneName")?.value;

const caption = "text-[length:var(--fd-text-xs)] text-muted-foreground";

function Tile({
  label,
  value,
  sub,
  className,
}: {
  label: string;
  value: ReactNode;
  sub: ReactNode;
  className?: string;
}) {
  return (
    <div
      className={cn(
        "flex flex-col gap-0.5 rounded-[var(--fd-radius-md)] bg-accent px-3 py-2.5",
        className,
      )}
    >
      <span className={caption}>{label}</span>
      <span className="text-[length:var(--fd-t-28)] font-semibold leading-tight tracking-[-0.01em] tabular-nums">
        {value}
      </span>
      <span className={cn(caption, "inline-flex items-center gap-1")}>
        {sub}
      </span>
    </div>
  );
}

/** The line under today's count: today is the record, or the record to beat with its count and date (an earlier day that today only ties keeps it). */
export function bestLine(best: { n: number; at: Date }, today: number) {
  const date = best.at.toLocaleDateString(undefined, {
    day: "numeric",
    month: "short",
  });
  return best.at.getTime() === today
    ? "Your best day yet"
    : `Best ${best.n}, ${date}`;
}

function Detail({ a, pending }: { a: Activity; pending: number }) {
  const s = stats(a);
  const { hours, days } = s;
  const today = s.today + pending;
  // a send that takes today past the record makes today the record at once
  const best =
    today > (s.best?.n ?? 0)
      ? { n: today, at: new Date(localDay(new Date())) }
      : s.best;
  const messages = a.sent !== undefined;
  return (
    <div className="flex flex-col gap-3.5">
      {a.points ? <Score a={a} /> : null}
      <div className="grid grid-cols-2 gap-2">
        <Tile
          label="Output tokens, last 24 h"
          value={
            <span className="text-tokens">
              {tokens(hours.reduce((s, h) => s + h.tokens, 0))}
            </span>
          }
          sub="factory-wide"
          className={messages ? undefined : "col-span-2"}
        />
        {messages ? (
          <Tile
            label="Your messages today"
            value={<span className="text-primary">{today}</span>}
            sub={
              best ? (
                <>
                  <Trophy className="size-3.5 shrink-0" aria-hidden="true" />
                  {bestLine(best, localDay(new Date()))}
                </>
              ) : (
                "No messages yet"
              )
            }
          />
        ) : null}
      </div>
      <div className="flex gap-4 text-[length:var(--fd-text-xs)]">
        <span className="inline-flex items-center gap-1.5">
          <i className="inline-block size-2.5 rounded-[2px] bg-tokens" />
          Output tokens <span className="text-muted-foreground">left</span>
        </span>
        {messages ? (
          <span className="inline-flex items-center gap-1.5">
            <i className="relative inline-block h-[3px] w-3.5 rounded-[2px] bg-primary after:absolute after:left-1 after:top-[-2.5px] after:size-1.5 after:rounded-full after:bg-primary" />
            Your messages <span className="text-muted-foreground">right</span>
          </span>
        ) : null}
      </div>
      <section className="flex flex-col gap-1">
        <span className={caption}>Last 24 hours, per hour</span>
        <Plot
          slots={hours}
          label={hourLabel}
          every={6}
          messages={messages}
          title="Tokens and messages per hour, last 24 hours"
        />
      </section>
      <section className="flex flex-col gap-1">
        <span className={caption}>Last 7 days, per day</span>
        <Plot
          slots={days}
          label={weekday}
          every={1}
          messages={messages}
          title="Tokens and messages per day, last 7 days"
        />
      </section>
      {a.sessions.length ? (
        <section className="flex flex-col gap-1">
          <span className={caption}>Busiest sessions, last 7 days</span>
          {a.sessions.slice(0, 5).map((s) => (
            <div key={s.name} className="flex justify-between gap-3">
              <span className="truncate">{s.name}</span>
              <span className="tabular-nums text-muted-foreground">
                {tokens(s.output)}
              </span>
            </div>
          ))}
        </section>
      ) : null}
      <p className={cn(caption, "leading-snug")}>
        {a.points
          ? "Impact score: 0.5 to 5 points the agents give each finished thread or piece of work on your desks. "
          : ""}
        Output tokens: what every Claude and Codex call in the factory
        generated; input and cache reads are not counted (Codex up to 10 min
        late).
        {messages
          ? " Messages: what you sent the factory's Front desk, in its chat, threads and side chats."
          : ""}{" "}
        Times in your time zone ({zone()}).
      </p>
    </div>
  );
}

/** The stats, as the Front desk's menu opens them. */
export function Stats() {
  const { live, failed } = useActivity();
  return live ? (
    <Detail {...live} />
  ) : (
    <p className="text-[length:var(--fd-text-sm)] text-muted-foreground">
      {failed ? "Stats can't be loaded right now." : "Reading the stats…"}
    </p>
  );
}

type Live = { a: Activity; pending: number };

/** The top bar's words: the last 24 hours' score ("12.5 pts") once the service keeps one, else today's messages ("55 today")
 * once it counts them, otherwise the last hour's tokens. */
export function meterText({ a, pending }: Live, now = new Date()) {
  const hour = tokens(sum(a.minutes));
  const aria = `${hour} output tokens in the last hour`;
  if (a.points) {
    const pts = score(scoreStats(a, now).last24);
    return {
      text: `${pts} pts`,
      aria: `Impact score ${pts} in the last 24 hours, ${aria}`,
    };
  }
  if (!a.sent) return { text: `${hour}/h`, aria };
  const today = stats(a, now).today + pending;
  return { text: `${today} today`, aria: `${today} messages today, ${aria}` };
}

/** The meter's face, desktop or phone: the 24-hour score first, in full ink and the top bar's largest number, then the last hour's bars. */
export function MeterFace({
  text,
  minutes,
  phone,
}: {
  text: string;
  minutes: Point[];
  phone?: boolean;
}) {
  return (
    <>
      <span
        className={cn(
          "font-semibold text-foreground",
          phone
            ? "text-[length:var(--phone-topbar-score)] leading-5"
            : "min-w-[5.5ch] whitespace-nowrap text-[length:var(--fd-score-text)]",
        )}
      >
        {text}
      </span>
      <Bars
        vals={minutes.map((m) => m.output)}
        w={phone ? 44 : 72}
        h={phone ? 11 : 14}
        gap={phone ? 0.3 : 0.5}
        // the bars shrink where the bar is narrow (TokenMeter's grid, PhoneMeter's flex)
        className={
          phone ? "max-w-11 grow basis-4" : "ml-2 w-[calc(100%-0.5rem)]"
        }
      />
    </>
  );
}

/** The desktop toolbar's meter: the 24-hour score and the last hour's bars; a click opens the stats. */
export function TokenMeter() {
  const { live } = useActivity();
  if (!live?.a.minutes.length) return null;
  const { a } = live;
  const { text, aria } = meterText(live);
  return (
    <Popover>
      <PopoverTrigger
        aria-label={aria}
        className="grid h-8 max-w-max grow basis-0 grid-cols-[max-content_minmax(0,80px)] items-center rounded-[var(--fd-radius-sm)] px-2 text-[length:var(--fd-text-xs)] text-muted-foreground tabular-nums hover:bg-accent hover:text-foreground data-open:bg-accent data-open:text-foreground"
      >
        <MeterFace text={text} minutes={a.minutes} />
      </PopoverTrigger>
      <PopoverContent
        align="end"
        className="max-h-(--available-height) w-[26rem] overflow-y-auto overscroll-contain text-[length:var(--fd-text-sm)]"
      >
        <Detail {...live} />
      </PopoverContent>
    </Popover>
  );
}

/** A phone subtitle with the meter (the user’s layout, the top bar's tokenMeter option): the meter (its children), then the
 * small counts, each its own part. The parts wrap, so a narrow phone moves a
 * count that doesn't fit to the next line; a part truncates only where a whole line is too short for it. */
export function ActivitySubtitle({
  counts,
  children,
}: {
  counts: string[];
  children?: ReactNode;
}) {
  return (
    <span className="flex flex-wrap items-center gap-x-1.5 text-[length:var(--phone-topbar-count)] [&>span]:min-w-0 [&>span]:truncate [&>button+span]:before:content-['·_'/'']">
      {children}
      {counts.map((c, i) => (
        <span key={c}>{i ? `· ${c}` : c}</span>
      ))}
    </span>
  );
}

/** The start of the phone top bar's subtitle, so it is never cut off: the 24-hour score, then small bars; a tap opens the stats in a bottom sheet. */
export function PhoneTokenMeter() {
  const { live } = useActivity();
  // the sheet's state lives below, so a failed read closes it for good rather than reopening it with the next good one
  return live?.a.minutes.length ? <PhoneMeter live={live} /> : null;
}

function PhoneMeter({ live }: { live: Live }) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const { text, aria } = meterText(live);
  return (
    <>
      <button
        ref={trigger}
        type="button"
        onClick={() => setOpen(true)}
        aria-label={aria}
        // one line high: where the title's column is narrow the bars shrink, then wrap out of sight, then the score's unit does
        className="flex h-5 min-w-0 flex-wrap items-center gap-x-1.5 overflow-clip whitespace-normal text-left tabular-nums"
      >
        <MeterFace text={text} minutes={live.a.minutes} phone />
      </button>
      <PhoneListDrawer
        open={open}
        onOpenChange={setOpen}
        title="Stats"
        finalFocus={() => trigger.current}
        padded
      >
        <Detail {...live} />
      </PhoneListDrawer>
    </>
  );
}
