import type { ShippedChange } from "@/lib/factory";
import { dayMonth, IST, istClock, istDay, istToday } from "@/lib/ist";

/** The Shipped page's filters: which side and which kind of change, the words searched for, one area, customer fixes
 * only, and an earlier month picked in Jump to. */
export type ShippedView = "all" | "product" | "factory";
export type ShippedKind = "all" | "bug" | "feature" | "other";
/** Every area a change can name, the product's first (dashboard-go shippedAreas). */
export const AREAS = [
  "Cloud frontend",
  "Cloud backend",
  "Infra",
  "Observability",
  "Internal dashboard",
  "Factory",
] as const;
export type ShippedArea = (typeof AREAS)[number];
/** side, kind, find, area, fixes and month: names no other Factory page's search uses, so their types never merge. */
export type ShippedSearch = {
  side?: Exclude<ShippedView, "all">;
  kind?: Exclude<ShippedKind, "all">;
  find?: string;
  area?: ShippedArea;
  fixes?: true;
  month?: string;
};

const MONTH = /^\d{4}-(0[1-9]|1[0-2])$/;

/** All, every type, every area and the newest days are the bare URL. */
export const parseShippedSearch = (
  s: Record<string, unknown>,
): ShippedSearch => ({
  ...(s.side === "product" || s.side === "factory" ? { side: s.side } : {}),
  ...(s.kind === "bug" || s.kind === "feature" || s.kind === "other"
    ? { kind: s.kind }
    : {}),
  ...(typeof s.find === "string" && s.find.trim() ? { find: s.find } : {}),
  ...(AREAS.includes(s.area as ShippedArea)
    ? { area: s.area as ShippedArea }
    : {}),
  ...(s.fixes === true || s.fixes === "1" || s.fixes === 1
    ? { fixes: true as const }
    : {}),
  ...(typeof s.month === "string" && MONTH.test(s.month)
    ? { month: s.month }
    : {}),
});

/** Bugs and features by their issue's type; everything else (improvements, investigations, no issue) is other. */
export const kindOf = (c: ShippedChange): Exclude<ShippedKind, "all"> =>
  c.type === "bug" || c.type === "feature" ? c.type : "other";

/** What a search looks through: the title, the pull request, its issue, switch and areas. */
const haystack = (c: ShippedChange) =>
  [c.title, prName(c), c.issue?.id, c.issue?.title, ...(c.areas ?? [])]
    .filter(Boolean)
    .join(" ")
    .toLowerCase();

/** Every word searched for is somewhere in the change. */
export const found = (c: ShippedChange, find = "") => {
  const words = find.toLowerCase().split(/\s+/).filter(Boolean);
  if (!words.length) return true;
  const h = haystack(c);
  return words.every((w) => h.includes(w));
};

export const shown = (c: ShippedChange, s: ShippedSearch) =>
  (!s.side || c.segment === s.side) &&
  (!s.kind || kindOf(c) === s.kind) &&
  (!s.area || (c.areas ?? []).includes(s.area)) &&
  (!s.fixes || c.customer === true) &&
  found(c, s.find);

/** An IST day as the page heads it: Sunday 8 November. */
export const dayHeading = (day: string) =>
  new Date(`${day}T00:00:00Z`).toLocaleDateString("en-GB", {
    weekday: "long",
    day: "numeric",
    month: "long",
    timeZone: "UTC",
  });

/** A month as Jump to names it: October, or December 2025 in another year. */
export const monthName = (month: string, today = istToday()) =>
  new Date(`${month}-01T00:00:00Z`).toLocaleDateString("en-GB", {
    month: "long",
    ...(month.slice(0, 4) === today.slice(0, 4) ? {} : { year: "numeric" }),
    timeZone: "UTC",
  });

/** A week of this IST month (Monday to Sunday, cut at the month's edges) with how many changes the list holds in it. */
export type ShippedWeek = { start: string; end: string; count: number };

const plusDays = (day: string, n: number) =>
  new Date(Date.parse(`${day}T00:00:00Z`) + n * 86_400_000)
    .toISOString()
    .slice(0, 10);

/** The weeks of this month that hold changes, newest first, from the days the list shows. */
export function weeksOf(days: ShippedDay[], today = istToday()) {
  const month = today.slice(0, 7);
  const out: ShippedWeek[] = [];
  for (const d of days) {
    if (!d.day.startsWith(month)) continue;
    const back = (new Date(`${d.day}T00:00:00Z`).getUTCDay() + 6) % 7;
    const monday = plusDays(d.day, -back);
    const start = monday < `${month}-01` ? `${month}-01` : monday;
    const sunday = plusDays(monday, 6);
    const end = sunday.startsWith(month) ? sunday : lastOf(month);
    const prev = out[out.length - 1];
    if (prev?.start === start) prev.count += d.changes.length;
    else out.push({ start, end, count: d.changes.length });
  }
  return out;
}

const lastOf = (month: string) => {
  const [y, m] = month.split("-").map(Number);
  return new Date(Date.UTC(y, m, 0)).toISOString().slice(0, 10);
};

/** How Jump to names a week: This week, 16–22 Nov, 1 Nov. */
export const weekName = (w: ShippedWeek, today = istToday()) =>
  w.start <= today && today <= w.end ? "This week" : weekDates(w);

/** The dates of a week: 23–29 Nov. */
export const weekDates = (w: ShippedWeek) =>
  w.start === w.end
    ? dayMonth(w.start)
    : `${Number(w.start.slice(8))}–${dayMonth(w.end)}`;

export const lastAt = (c: ShippedChange) => c.merged_at;

/** The changes by the IST day they last moved, newest first: a change merged long ago moves up when it moves again. */
export type ShippedDay = { day: string; changes: ShippedChange[] };

export function byDay(changes: ShippedChange[]): ShippedDay[] {
  const out: ShippedDay[] = [];
  const newest = changes
    .map((c) => {
      const last = lastAt(c);
      return { c, at: Date.parse(last), day: istDay(last) };
    })
    .sort((a, b) => b.at - a.at);
  for (const { c, day } of newest) {
    const prev = out[out.length - 1];
    if (prev?.day === day) prev.changes.push(c);
    else out.push({ day, changes: [c] });
  }
  return out;
}

/** How many changes the page draws at first, and how many more each "Show older" adds: a month holds thousands. */
export const SHIPPED_PAGE = 100;

/** The newest `n` changes still under their days (a busy day is cut, not drawn whole), and how many are left out. */
export function firstChanges<C, D extends { changes: C[] }>(
  days: D[],
  n: number,
) {
  const shown: D[] = [];
  let left = n;
  let total = 0;
  for (const d of days) {
    total += d.changes.length;
    if (left <= 0) continue;
    shown.push(
      d.changes.length <= left
        ? d
        : { ...d, changes: d.changes.slice(0, left) },
    );
    left -= d.changes.length;
  }
  return { shown, more: Math.max(0, total - n) };
}

/** atlas#7 for your-org/atlas pull request 7. */
export const prName = (c: ShippedChange) =>
  `${c.repo.split("/").pop()}#${c.pr}`;
