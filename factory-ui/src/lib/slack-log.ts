import { IST, istClock, istDay } from "@/lib/ist";
import { pageParams, parsePage, parseText } from "@/lib/paging";

/** The Slack page's tabs: every message, or only those the factory sent or received. */
export const SLACK_DIRS = [
  ["all", "All"],
  ["sent", "Sent"],
  ["received", "Received"],
] as const;
export type SlackDir = (typeof SLACK_DIRS)[number][0];

/** Who sent a message the factory sent: the bot, the user himself, or an agent from his account. */
export const SLACK_SENDERS = [
  ["bot", "Factory bot"],
  ["agent", "Agent"],
] as const;
export type SlackSender = (typeof SLACK_SENDERS)[number][0];

/** One message, as the Front desk service sends it. */
export type SlackItem = {
  dir: "sent" | "received";
  at: string;
  /** delete, for a message the factory deleted */
  action?: "delete";
  channel_id: string;
  /** Slack's id for the message in its channel */
  ts: string;
  /** its name, or the id when none is known */
  channel: string;
  thread?: boolean;
  /** for a sent one: who sent it */
  sender?: SlackSender;
  who: string;
  /** the Claude session that sent it, when one did */
  session?: string;
  text: string;
  link?: string;
};

export type SlackChannel = { id: string; name: string; count: number };

export type SlackLog = {
  items: SlackItem[];
  total: number;
  channels: SlackChannel[];
};

export const SLACK_PAGE_SIZE = 50;
const CHANNEL_ID = /^[CDGU][A-Z0-9]{6,}$/;

export type SlackSearch = {
  show?: Exclude<SlackDir, "all">;
  sender?: SlackSender;
  channel?: string;
  q?: string;
  page?: number;
};

export type SlackQuery = {
  dir: SlackDir;
  sender: SlackSender | "";
  channel: string;
  q: string;
  page: number;
};

export const parseSlackSearch = (s: Record<string, unknown>): SlackSearch => {
  const q = parseText(s.q).slice(0, 200);
  const show = SLACK_DIRS.find(([d]) => d !== "all" && d === s.show)?.[0];
  return {
    show: show === "all" ? undefined : show,
    sender: SLACK_SENDERS.find(([v]) => v === s.sender)?.[0],
    channel:
      typeof s.channel === "string" && CHANNEL_ID.test(s.channel)
        ? s.channel
        : undefined,
    q: q || undefined,
    page: parsePage(s.page, 10_000),
  };
};

export const slackQuery = (s: SlackSearch): SlackQuery => ({
  dir: s.show ?? "all",
  sender: s.sender ?? "",
  channel: s.channel ?? "",
  q: s.q ?? "",
  page: s.page ?? 1,
});

export const slackKey = (q: SlackQuery) =>
  ["factory-slack", q.dir, q.sender, q.channel, q.q, q.page] as const;

export const slackPath = (q: SlackQuery) => {
  const p = new URLSearchParams(pageParams(q.page, SLACK_PAGE_SIZE));
  if (q.dir !== "all") p.set("dir", q.dir);
  // "by": dashboard-go strips a read's "sender", which names who is asking
  if (q.sender) p.set("by", q.sender);
  if (q.channel) p.set("channel", q.channel);
  if (q.q) p.set("q", q.q);
  return `/admin/factory/front-desk/slack-log?${p}`;
};

const str = (v: unknown) => (typeof v === "string" ? v : "");

/** A Slack permalink, or nothing: no other link is drawn. */
const slackLink = (v: unknown) => {
  try {
    const u = new URL(str(v));
    return u.protocol === "https:" &&
      (u.hostname === "slack.com" || u.hostname.endsWith(".slack.com"))
      ? u.href
      : undefined;
  } catch {
    return undefined;
  }
};

/** A page as the service sent it; anything malformed is dropped rather than drawn. */
export const normalizeSlackLog = (body: unknown): SlackLog => {
  const b = (body ?? {}) as Partial<SlackLog>;
  const items = (Array.isArray(b.items) ? b.items : [])
    .filter(
      (i): i is SlackItem =>
        !!i && (i.dir === "sent" || i.dir === "received") && !!str(i.at),
    )
    .map((i) => ({
      dir: i.dir,
      at: i.at,
      action: i.action === "delete" ? ("delete" as const) : undefined,
      channel_id: str(i.channel_id),
      ts: str(i.ts),
      channel: str(i.channel) || str(i.channel_id),
      thread: i.thread === true,
      sender: SLACK_SENDERS.find(([v]) => v === i.sender)?.[0],
      who: str(i.who),
      session: str(i.session) || undefined,
      text: str(i.text),
      link: slackLink(i.link),
    }));
  const channels = (Array.isArray(b.channels) ? b.channels : [])
    .filter(
      (c): c is SlackChannel =>
        !!c && !!str(c.id) && typeof c.count === "number",
    )
    .map((c) => ({ id: c.id, name: str(c.name) || c.id, count: c.count }));
  return {
    items,
    total: typeof b.total === "number" ? b.total : items.length,
    channels,
  };
};

/** A message's key in a list: a delete shares its post's ts. */
export const slackItemKey = (i: SlackItem) =>
  `${i.dir}${i.action ?? ""}-${i.channel_id}-${i.ts}-${i.at}`;

/** How a conversation is named: a channel with #, a DM by the person, a private one plainly. */
export const channelKind = (id: string): "channel" | "private" | "dm" =>
  id.startsWith("D") || id.startsWith("U")
    ? "dm"
    : id.startsWith("G")
      ? "private"
      : "channel";

/** The day heading a message sits under, in IST: Today, Yesterday or the date. */
export const slackDay = (at: string, now = new Date()) => {
  const d = new Date(at);
  if (Number.isNaN(d.getTime())) return "";
  const day = istDay(d);
  if (day === istDay(now)) return "Today";
  if (day === istDay(now.getTime() - 86_400_000)) return "Yesterday";
  return d.toLocaleDateString("en-GB", {
    timeZone: IST,
    weekday: "short",
    day: "numeric",
    month: "short",
  });
};

/** The time a message was sent or received, in IST. */
export const slackTime = (at: string) =>
  Number.isNaN(Date.parse(at)) ? "" : istClock(at);
