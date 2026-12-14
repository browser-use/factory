type Instant = string | number | null | undefined;

export function minutesSince(at: Instant, now = Date.now()) {
  const time = typeof at === "string" ? Date.parse(at) : at;
  const minutes = (now - (time ?? NaN)) / 60_000;
  return minutes < 1 ? 0 : Math.round(minutes);
}

function formatAgo(at: Instant, now: number | undefined, prose: boolean) {
  const minutes = minutesSince(at, now);
  if (!Number.isFinite(minutes)) return "";
  if (!minutes) return prose ? "just now" : "now";
  if (minutes < 60) return `${minutes}${prose ? " min ago" : "m"}`;
  const hours = Math.trunc(minutes / 60);
  if (hours < 24) return `${hours}${prose ? " h ago" : "h"}`;
  const days = Math.trunc(hours / 24);
  return prose ? `${days} ${days === 1 ? "day" : "days"} ago` : `${days}d`;
}

export const shortAgo = (at: Instant, now?: number) =>
  formatAgo(at, now, false);
export const proseAgo = (at: Instant, now?: number) => formatAgo(at, now, true);
