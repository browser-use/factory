import { keepPreviousData } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import {
  ArrowDownLeft,
  ArrowUpRight,
  ExternalLink,
  Hash,
  Lock,
  Trash2,
  User,
} from "lucide-react";
import { Fragment } from "react";
import { EmptyLine, ReadState } from "@/components/factory/Card";
import { Pager } from "@/components/factory/Pager";
import { PhoneBar, PhoneList } from "@/components/factory/PhoneList";
import { Shell } from "@/components/kx/Shell";
import { Tab, Tabs } from "./ViewPicker";
import { useUrlSearchBox } from "@/hooks/use-url-search-box";
import { apiService } from "@/lib/api";
import { useDashboardRead } from "@/lib/dashboard-query";
import { int } from "@/lib/kpi/format";
import {
  SLACK_DIRS,
  SLACK_SENDERS,
  SLACK_PAGE_SIZE,
  type SlackItem,
  type SlackSearch,
  channelKind,
  slackDay,
  slackItemKey,
  slackKey,
  slackQuery,
  slackTime,
} from "@/lib/slack-log";

function Where({ i }: { i: SlackItem }) {
  const kind = channelKind(i.channel_id);
  const Icon = kind === "dm" ? User : kind === "private" ? Lock : Hash;
  return (
    <span className="inline-flex min-w-0 max-w-full items-center gap-1 text-muted-foreground">
      <Icon className="size-3.5 shrink-0" aria-hidden />
      <span className="truncate">{i.channel}</span>
    </span>
  );
}

function Dir({ i, label }: { i: SlackItem; label?: boolean }) {
  const sent = i.dir === "sent";
  const Icon =
    i.action === "delete" ? Trash2 : sent ? ArrowUpRight : ArrowDownLeft;
  const name = i.action === "delete" ? "Deleted" : sent ? "Sent" : "Received";
  return (
    <span
      className={`inline-flex items-center gap-1 ${sent ? "text-primary" : "text-muted-foreground"}`}
    >
      <Icon className="size-4 shrink-0" aria-hidden />
      <span className={label ? undefined : "sr-only"}>{name}</span>
    </span>
  );
}

function Open({ i }: { i: SlackItem }) {
  if (!i.link) return null;
  return (
    <a
      href={i.link}
      target="_blank"
      rel="noreferrer"
      className="inline-flex items-center text-muted-foreground hover:text-foreground"
    >
      <ExternalLink className="size-3.5" aria-hidden />
      <span className="sr-only">Open in Slack</span>
    </a>
  );
}

/** One message of the table. Every row is two lines high: the sender over its session (kept when empty), and the message
 * in two lines kept even when it needs one; hover shows it whole, and Open shows it in Slack. */
export function SlackRow({ i }: { i: SlackItem }) {
  return (
    <tr>
      <td className="whitespace-nowrap tabular-nums text-muted-foreground">
        {slackTime(i.at)}
      </td>
      <td className="whitespace-nowrap">
        <Dir i={i} label />
      </td>
      <td>
        <Where i={i} />
      </td>
      <td>
        <div className="truncate">{i.who}</div>
        <div className="truncate text-xs text-muted-foreground">
          {i.session || "\u00a0"}
        </div>
      </td>
      <td>
        <div
          className="line-clamp-2 min-h-[2lh] whitespace-pre-wrap [overflow-wrap:anywhere]"
          dir="auto"
          title={i.thread ? `In a thread: ${i.text}` : i.text}
        >
          {i.thread ? <span className="text-muted-foreground">↳ </span> : null}
          {i.text}
        </div>
      </td>
      <td>
        <Open i={i} />
      </td>
    </tr>
  );
}

/** Who sent it, and for the factory's own messages the session that did. */
const from = (i: SlackItem) => (i.session ? `${i.who} · ${i.session}` : i.who);

/** Days in the order the messages come, newest first. */
const byDay = (items: SlackItem[]) => {
  const days: { day: string; items: SlackItem[] }[] = [];
  for (const i of items) {
    const day = slackDay(i.at);
    if (days.at(-1)?.day === day) days.at(-1)?.items.push(i);
    else days.push({ day, items: [i] });
  }
  return days;
};

/** The page; the route passes its URL search in. */
export default function SlackLog({ search }: { search: SlackSearch }) {
  const navigate = useNavigate();
  const query = slackQuery(search);
  // a filter change starts over at page 1; defaults stay out of the URL
  const pick = (next: Partial<SlackSearch>, replace = false) =>
    navigate({
      to: "/factory/slack",
      replace,
      search: (s: SlackSearch) => {
        const r = { ...s, ...next, page: undefined };
        return { ...r, channel: r.channel || undefined, q: r.q || undefined };
      },
    });
  const [typed, setTyped] = useUrlSearchBox(query.q, (q, replace) =>
    pick({ q }, replace),
  );
  const res = useDashboardRead(
    slackKey(query),
    (signal) => apiService.getSlackLog(query, signal),
    true,
    { placeholderData: keepPreviousData },
  );
  const items = res.data?.items ?? [];
  const days = byDay(items);
  const narrowed =
    query.dir !== "all" ||
    query.sender !== "" ||
    query.channel !== "" ||
    query.q !== "";
  return (
    <Shell title="Slack" sub="Every message the factory sent and received">
      <PhoneBar
        tabs={
          <Tabs
            type="single"
            value={query.dir}
            aria-label="Show"
            onValueChange={(v) =>
              v &&
              pick({
                show: v === "all" ? undefined : (v as SlackSearch["show"]),
              })
            }
          >
            {SLACK_DIRS.map(([v, name]) => (
              <Tab key={v} value={v}>
                {name}
              </Tab>
            ))}
          </Tabs>
        }
      >
        <select
          className="input"
          style={{ width: "auto" }}
          aria-label="Sender"
          value={query.sender}
          onChange={(e) =>
            pick({
              sender: (e.target.value || undefined) as SlackSearch["sender"],
            })
          }
        >
          <option value="">Every sender</option>
          {SLACK_SENDERS.map(([v, name]) => (
            <option key={v} value={v}>
              {name}
            </option>
          ))}
        </select>
        <select
          className="input"
          style={{ width: "auto", maxWidth: "16rem" }}
          aria-label="Channel"
          value={query.channel}
          onChange={(e) => pick({ channel: e.target.value })}
        >
          <option value="">All channels and DMs</option>
          {res.data?.channels.map((c) => (
            <option key={c.id} value={c.id}>
              {channelKind(c.id) === "channel" ? "#" : ""}
              {c.name} ({int(c.count)})
            </option>
          ))}
        </select>
        <input
          className="input"
          type="search"
          enterKeyHint="search"
          aria-label="Search messages"
          placeholder="Search text, person or channel"
          value={typed}
          onChange={(e) => setTyped(e.target.value)}
        />
        <span className="sp" />
        {res.data ? (
          <span className="dim">{int(res.data.total)} messages</span>
        ) : null}
      </PhoneBar>
      {res.isError ? (
        <ReadState q={res} what="Slack messages" />
      ) : (
        <>
          <PhoneList
            empty="No messages match"
            groups={days.map((d) => ({
              label: d.day,
              rows: d.items.map((i) => ({
                key: slackItemKey(i),
                lead: <Dir i={i} />,
                title: (
                  <span className="[overflow-wrap:anywhere]">{i.text}</span>
                ),
                sub: (
                  <>
                    {slackTime(i.at)} ·{" "}
                    {channelKind(i.channel_id) === "channel" ? "#" : ""}
                    {i.channel} · {from(i)}
                  </>
                ),
                detail: (
                  <div className="space-y-1">
                    <p className="whitespace-pre-wrap text-foreground [overflow-wrap:anywhere]">
                      {i.text}
                    </p>
                    {/* the row's second line, whole */}
                    <p className="[overflow-wrap:anywhere]">
                      {slackTime(i.at)} ·{" "}
                      {channelKind(i.channel_id) === "channel" ? "#" : ""}
                      {i.channel} · {from(i)}
                    </p>
                    {i.thread ? <p>In a thread</p> : null}
                    {i.link ? (
                      <a
                        href={i.link}
                        target="_blank"
                        rel="noreferrer"
                        className="underline"
                      >
                        Open in Slack
                      </a>
                    ) : null}
                  </div>
                ),
              })),
            }))}
          />
          <section className="card rv max-md:hidden">
            {items.length ? (
              <table className="t w-full table-fixed">
                <thead>
                  <tr>
                    <th className="w-[92px]">Time</th>
                    <th className="w-[120px]">
                      <span className="sr-only">Sent or received</span>
                    </th>
                    <th className="w-[180px]">Where</th>
                    <th className="w-[220px]">From</th>
                    <th>Message</th>
                    <th className="w-[40px]">
                      <span className="sr-only">Link</span>
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {days.map((d) => (
                    <Fragment key={d.day}>
                      <tr>
                        <td
                          colSpan={6}
                          className="pt-4 text-xs font-medium text-muted-foreground"
                        >
                          {d.day}
                        </td>
                      </tr>
                      {d.items.map((i) => (
                        <SlackRow key={slackItemKey(i)} i={i} />
                      ))}
                    </Fragment>
                  ))}
                </tbody>
              </table>
            ) : res.data ? (
              <EmptyLine className="empty">No messages match</EmptyLine>
            ) : null}
          </section>
        </>
      )}
      {res.data && !items.length && narrowed ? (
        <div className="flex justify-center py-4">
          <button
            type="button"
            className="btn"
            onClick={() => {
              setTyped("");
              pick({ show: undefined, sender: undefined, channel: "", q: "" });
            }}
          >
            Clear search and filters
          </button>
        </div>
      ) : null}
      {res.data ? (
        <Pager
          to="/factory/slack"
          page={query.page}
          total={res.data.total}
          size={SLACK_PAGE_SIZE}
          prev="Newer"
          next="Older"
        />
      ) : null}
      <p className="dim px-1 py-3 text-xs">
        Imported Slack history does not include messages deleted before import.
      </p>
    </Shell>
  );
}
