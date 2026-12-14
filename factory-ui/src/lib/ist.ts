type Instant = string | number | Date;

export const IST = "Asia/Kolkata";

const day = new Intl.DateTimeFormat("en-CA", { timeZone: IST });
const clock = new Intl.DateTimeFormat("en-GB", {
  hour: "2-digit",
  minute: "2-digit",
  hourCycle: "h23",
  timeZone: IST,
});

const format = (formatter: Intl.DateTimeFormat, at: Instant) => {
  const time = typeof at === "string" ? Date.parse(at) : Number(at);
  return Number.isNaN(new Date(time).getTime())
    ? "Invalid Date"
    : formatter.format(time);
};

export const istDay = (at: Instant) => format(day, at);

export const istToday = (now = new Date()) => istDay(now);

export const istClock = (at: Instant) => format(clock, at);

const dayMonths = new Map<string, Intl.DateTimeFormat>();

/** "7 Nov" in the zone given (UTC unless named); one formatter per zone, reused. */
export const dayMonth = (at: Instant, timeZone = "UTC") => {
  let formatter = dayMonths.get(timeZone);
  if (!formatter) {
    formatter = new Intl.DateTimeFormat("en-GB", {
      day: "numeric",
      month: "short",
      timeZone,
    });
    dayMonths.set(timeZone, formatter);
  }
  return format(formatter, at instanceof Date ? at.getTime() : at);
};
