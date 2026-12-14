import type { ShippedChange } from "@/lib/factory";
import type { Approval, SpendLine, SpendSplit } from "@/lib/front-desk";
import { istClock, istDay } from "@/lib/ist";

// The top of Stats (task stats-renovate): is the factory moving, and does anything need the user. Days are IST days, as the
// spend report counts them.

const HOUR = 3_600_000;

/** "10 h" under two days, else "3.1 d". */
export const hours = (h: number | null | undefined) =>
  h == null ? "-" : h < 48 ? `${Math.round(h)} h` : `${(h / 24).toFixed(1)} d`;
const DAY = 24 * HOUR;

/** The middle of the hours, or null with none. */
export function median(h: number[]): number | null {
  if (!h.length) return null;
  const s = [...h].sort((a, b) => a - b);
  const m = s.length >> 1;
  return s.length % 2 ? s[m] : (s[m - 1] + s[m]) / 2;
}

/** One IST day's fixes: how many went live and the median hours from report to live. */
export type FixDay = { day: string; n: number; median: number | null };

/** Report to live: today, the seven days before it (oldest first), and the median over those seven days together. */
export type ReportToLive = {
  today: FixDay;
  days: FixDay[];
  week: number | null;
  weekN: number;
};

/** A fixed issue is live once every one of its timed changes is; report to live runs from its opening to the last of them. */
export function reportToLive(
  changes: ShippedChange[],
  now = Date.now(),
): ReportToLive {
  const byIssue = new Map<string, ShippedChange[]>();
  for (const c of changes) {
    if (c.issue?.type === "bug")
      byIssue.set(c.issue.id, [...(byIssue.get(c.issue.id) ?? []), c]);
  }
  const days = Array.from({ length: 8 }, (_, i) => istDay(now - (7 - i) * DAY));
  const hours = new Map<string, number[]>(days.map((d) => [d, []]));
  for (const cs of byIssue.values()) {
    const ats = cs.map((c) => (c.live_at ? Date.parse(c.live_at) : Number.NaN));
    if (ats.some(Number.isNaN)) continue;
    const at = Math.max(...ats);
    const opened = Date.parse(cs[0].issue?.opened_at ?? "");
    if (at > now || Number.isNaN(opened) || opened > at) continue;
    hours.get(istDay(at))?.push((at - opened) / HOUR);
  }
  const day = (d: string): FixDay => {
    const h = hours.get(d) ?? [];
    return { day: d, n: h.length, median: median(h) };
  };
  const before = days.slice(0, 7);
  const all = before.flatMap((d) => hours.get(d) ?? []);
  return {
    today: day(days[7]),
    days: before.map(day),
    week: median(all),
    weekN: all.length,
  };
}

/** What went live today, newest first, with how many were product, factory and customer changes. */
export function shippedToday(changes: ShippedChange[], now = Date.now()) {
  const today = istDay(now);
  const live = changes
    .filter(
      (c) =>
        c.live_at &&
        Date.parse(c.live_at) <= now &&
        istDay(Date.parse(c.live_at)) === today,
    )
    .sort(
      (a, b) =>
        Date.parse(b.live_at as string) - Date.parse(a.live_at as string),
    );
  return {
    live,
    product: live.filter((c) => c.segment === "product").length,
    factory: live.filter((c) => c.segment === "factory").length,
    customer: live.filter((c) => c.customer).length,
  };
}

/** the user’s desk: cards with no asking desk are his too. */

/** His open cards by age, oldest first, so what has waited longest leads; other desks' cards are theirs to answer. */
export function cardsWaiting(cards: Approval[], now = Date.now()) {
  const age = (c: Approval) => now - Date.parse(c.at);
  const open = cards.filter((c) => !c.answer && !c.replaced_by);
  return {
    open: [...open].sort((a, b) => age(b) - age(a)),
    today: open.filter((c) => istDay(Date.parse(c.at)) === istDay(now)).length,
    older: open.filter((c) => age(c) > 3 * DAY).length,
  };
}

/** One row of the token band: today's cost and the daily average of the seven days before. */
export type TokenRow = { name: string; today: number; avg: number };

/** Today against the seven days before, costliest today first, then by average; top keeps that many. */
export function tokenRows(
  today: SpendLine[],
  prior7: SpendLine[],
  top = 6,
): TokenRow[] {
  const rows = new Map<string, TokenRow>();
  for (const l of today)
    rows.set(l.name, { name: l.name, today: l.cost, avg: 0 });
  for (const l of prior7) {
    const r = rows.get(l.name) ?? { name: l.name, today: 0, avg: 0 };
    r.avg = l.cost / 7;
    rows.set(l.name, r);
  }
  return [...rows.values()]
    .sort(
      (a, b) =>
        b.today - a.today || b.avg - a.avg || a.name.localeCompare(b.name),
    )
    .slice(0, top);
}

/** The total of one split's areas (every cost is in exactly one area). */
export const splitTotal = (s: SpendSplit) =>
  s.areas.reduce((n, l) => n + l.cost, 0);

/** Today's changes by the IST hour they went live: 24 buckets, each oldest first. */
export function perHour<T extends { live_at: string | null }>(live: T[]) {
  const hours: T[][] = Array.from({ length: 24 }, () => []);
  for (const c of live) {
    const hour = Number(istClock(c.live_at as string).slice(0, 2));
    hours[hour].push(c);
  }
  for (const h of hours)
    h.sort(
      (a, b) =>
        Date.parse(a.live_at as string) - Date.parse(b.live_at as string),
    );
  return hours;
}
