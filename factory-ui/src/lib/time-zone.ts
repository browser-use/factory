import { createIsomorphicFn } from "@tanstack/react-start";
import { cookie } from "./time-zone.server";

/** Times show in the viewer's own zone, as their browser reports it; PT when it doesn't. */
export const FALLBACK_ZONE = "America/Los_Angeles";
const ZONE_COOKIE = "tz";

const valid = (zone: string | undefined) => {
  if (!zone) return undefined;
  try {
    new Intl.DateTimeFormat("en-US", { timeZone: zone });
    return zone;
  } catch {
    return undefined;
  }
};

function browserZone() {
  try {
    return (
      valid(Intl.DateTimeFormat().resolvedOptions().timeZone) ?? FALLBACK_ZONE
    );
  } catch {
    return FALLBACK_ZONE;
  }
}

const savedZone = () => {
  try {
    const saved = document.cookie
      .split("; ")
      .find((c) => c.startsWith(`${ZONE_COOKIE}=`))
      ?.slice(ZONE_COOKIE.length + 1);
    return valid(saved && decodeURIComponent(saved));
  } catch {
    return undefined;
  }
};

// The page keeps the zone the server rendered in, the one the browser saved last time (PT before it has saved one), so
// it hydrates unchanged; it saves the browser's zone now, for the next load.
const pageZone =
  typeof document === "undefined"
    ? FALLBACK_ZONE
    : (savedZone() ?? FALLBACK_ZONE);

/** The viewer's zone: the browser's own, as saved in a cookie by the last page load; PT until then. */
export const viewerZone = createIsomorphicFn()
  .server(() => valid(cookie(ZONE_COOKIE)) ?? FALLBACK_ZONE)
  .client(() => pageZone);

if (typeof document !== "undefined") {
  try {
    // biome-ignore lint/suspicious/noDocumentCookie: sync write; CookieStore is async and missing in older Safari
    document.cookie = `${ZONE_COOKIE}=${encodeURIComponent(browserZone())}; path=/; max-age=31536000; samesite=lax`;
  } catch {
    // a locked-down browser keeps no cookie; the server then renders in PT and the page shows the browser's zone
  }
}

type Zoned = {
  clock: Intl.DateTimeFormat;
  day: Intl.DateTimeFormat;
  date: Intl.DateTimeFormat;
  year: Intl.DateTimeFormat;
  names: Intl.DateTimeFormat[];
};
// made once per zone: formatting a date per row on every clock tick is slow over hundreds of rows
const zoned = new Map<string, Zoned>();
function formats(zone: string) {
  let f = zoned.get(zone);
  if (!f) {
    const timeZone = zone;
    f = {
      clock: new Intl.DateTimeFormat("en-GB", {
        timeZone,
        hour: "2-digit",
        minute: "2-digit",
        hour12: false,
      }),
      day: new Intl.DateTimeFormat("en-GB", {
        timeZone,
        day: "numeric",
        month: "short",
      }),
      date: new Intl.DateTimeFormat("en-GB", {
        timeZone,
        day: "numeric",
        month: "short",
        year: "numeric",
      }),
      year: new Intl.DateTimeFormat("en-GB", { timeZone, year: "numeric" }),
      // the zone's short name: en-US knows PST and EST, en-GB CET, en-IN IST; the first that isn't "GMT+5:30" wins
      names: ["en-US", "en-GB", "en-IN"].map(
        (l) => new Intl.DateTimeFormat(l, { timeZone, timeZoneName: "short" }),
      ),
    };
    zoned.set(zone, f);
  }
  return f;
}

/** The zone's short name at that moment, such as PST, PDT, IST or CET. */
function zoneName(f: Zoned, d: Date) {
  const names = f.names.map(
    (n) => n.formatToParts(d).find((p) => p.type === "timeZoneName")?.value,
  );
  return names.find((n) => n && !/^GMT[+-]/.test(n)) ?? names[0] ?? "";
}

/** "13:40" in the viewer's zone. */
export function localClock(at: string) {
  const d = new Date(at);
  return Number.isNaN(d.getTime()) ? "" : formats(viewerZone()).clock.format(d);
}

/** "13:40 PST", or "3 Nov 13:40 PST" for another day than `now`, in the viewer's zone. */
export function localTime(at: string, now = new Date()) {
  const d = new Date(at);
  if (Number.isNaN(d.getTime())) return "";
  const f = formats(viewerZone());
  const day = f.day.format(d);
  return `${day === f.day.format(now) ? "" : `${day} `}${f.clock.format(d)} ${zoneName(f, d)}`;
}

/** Whether at falls on the same date as now in the viewer's zone. */
export function localToday(at: string, now = Date.now()) {
  const d = new Date(at);
  const { date } = formats(viewerZone());
  return (
    !Number.isNaN(d.getTime()) && date.format(d) === date.format(new Date(now))
  );
}

/** "3 Nov", or "3 Nov 2025" when not this year, in the viewer's zone. */
export function localDate(at: number, now: Date) {
  const f = formats(viewerZone());
  return (f.year.format(at) === f.year.format(now) ? f.day : f.date).format(at);
}

/** "1 Jan 2000, 13:40 PST": a full time for hover text. */
export function localDateTime(at: number) {
  const f = formats(viewerZone());
  return `${f.date.format(at)}, ${f.clock.format(at)} ${zoneName(f, new Date(at))}`;
}
