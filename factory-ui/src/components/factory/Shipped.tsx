import { useNavigate, useSearch } from "@tanstack/react-router";
import { Toggle } from "@ui-sdk/react/toggle";
import {
  type RefObject,
  Fragment,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import {
  ArrowUp,
  Bug,
  CaretDown,
  Check,
  DotsThree,
  GitMerge,
  MagnifyingGlass,
  Sparkle,
  TextAlignLeft,
  User,
} from "@phosphor-icons/react";
import { EmptyLine, ReadState } from "@/components/factory/Card";
import { Badge } from "@/components/ui/badge";
import { Shell } from "@/components/kx/Shell";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import { Menu, MenuContent, MenuItem, MenuTrigger } from "@/components/ui/menu";
import { TabBar } from "./ViewPicker";
import { ApiError } from "@/lib/api";
import { watchScroll } from "@/lib/watch-scroll";
import { useDashboardRead } from "@/lib/dashboard-query";
import type { ShippedChange, ShippedMonth } from "@/lib/factory";
import { instant, shippedMonthRead, shippedRead } from "@/lib/instant";
import { istToday } from "@/lib/ist";
import {
  AREAS,
  byDay,
  dayHeading,
  firstChanges,
  type ShippedDay,
  SHIPPED_PAGE,
  kindOf,
  monthName,
  prName,
  type ShippedKind,
  type ShippedSearch,
  type ShippedView,
  type ShippedWeek,
  shown,
  weekDates,
  weekName,
  weeksOf,
} from "@/lib/shipped";
import { cn } from "@/lib/utils";

const VIEWS = [
  ["all", "All"],
  ["product", "Product"],
  ["factory", "Factory"],
] as const;
const KINDS = [
  ["all", "Every type"],
  ["bug", "Bugs"],
  ["feature", "Features"],
  ["other", "Other"],
] as const;

const KIND = {
  bug: {
    name: "Bug",
    icon: Bug,
    tone: "text-[var(--neg)] bg-[color-mix(in_srgb,var(--neg)_14%,transparent)]",
  },
  feature: {
    name: "Feature",
    icon: Sparkle,
    tone: "text-primary bg-primary/15",
  },
  other: {
    name: "Other",
    icon: DotsThree,
    tone: "text-muted-foreground bg-[var(--raised)]",
  },
} as const;

/** What the change is: Bug, Feature, or its issue's other type (Improvement, Investigation), else Other. */
function KindTag({ c }: { c: ShippedChange }) {
  const k = KIND[kindOf(c)];
  const name =
    c.type === "improvement"
      ? "Improvement"
      : c.type === "investigation"
        ? "Investigation"
        : k.name;
  const Icon = c.type === "improvement" ? ArrowUp : k.icon;
  return (
    <span
      className={cn(
        "inline-flex shrink-0 items-center gap-1 rounded-md px-1.5 py-0.5 text-xs font-medium",
        k.tone,
      )}
    >
      <Icon aria-hidden weight="bold" className="size-3.5" />
      {name}
    </span>
  );
}

export function Row({ c }: { c: ShippedChange }) {
  return (
    <li className="border-b border-border py-3.5">
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5 sm:flex-nowrap">
        <KindTag c={c} />
        <span className="order-3 basis-full font-medium [overflow-wrap:anywhere] sm:order-none sm:basis-auto sm:flex-1 sm:min-w-0">
          {c.title}
        </span>
      </div>
      <div className="mt-1 flex flex-wrap items-center gap-x-1.5 font-mono text-xs text-muted-foreground">
        {c.customer ? (
          <>
            <span className="inline-flex items-center gap-1 font-sans text-[length:var(--fd-t-12-5)] font-medium text-primary">
              <User aria-hidden weight="bold" className="size-3.5" />
              Customer fix
            </span>
            <span aria-hidden className="opacity-50">
              ·
            </span>
          </>
        ) : null}
        {c.areas?.length ? (
          <>
            <span className="font-sans text-[length:var(--fd-t-12-5)]">
              {c.areas.join(", ")}
            </span>
            <span aria-hidden className="opacity-50">
              ·
            </span>
          </>
        ) : null}
        {c.issue ? (
          <>
            <span title={c.issue.title}>{c.issue.id}</span>
            <span aria-hidden className="opacity-50">
              ·
            </span>
          </>
        ) : null}
        <a
          href={c.url}
          target="_blank"
          rel="noreferrer"
          className="inline-flex items-center gap-1 hover:text-foreground hover:underline"
        >
          <GitMerge aria-hidden className="size-3" />
          {prName(c)}
        </a>
      </div>
    </li>
  );
}

/** A month's heading in the list, with how many changes the list shows in it. */
function MonthHead({ month, count }: { month: string; count: number }) {
  return (
    <h2 className="mt-8 flex items-baseline text-[length:var(--fd-t-20)] font-semibold tracking-tight first:mt-4">
      {monthName(month, month)}
      <span className="ml-2 text-[13px] font-medium tracking-normal text-muted-foreground">
        {month.slice(0, 4)} · {count} {count === 1 ? "change" : "changes"}
      </span>
    </h2>
  );
}

/** A week picked in Jump to, and when, so picking the same week again scrolls to it again; list names the filters it was
 * picked under, so a later filter change starts at the newest changes instead of scrolling back to it. */
type Reach = { end: string; at: number; list: string };

/** The newest changes, a page at a time: a month holds thousands, and drawing them all at once blocks the page. A week
 * picked in Jump to draws down to it and scrolls there. */
export function ShippedList({
  days,
  reach,
}: {
  days: ShippedDay[];
  reach?: Reach;
}) {
  const [n, setN] = useState(SHIPPED_PAGE);
  const target = reach ? days.find((d) => d.day <= reach.end) : undefined;
  const need = target
    ? days
        .filter((d) => d.day >= target.day)
        .reduce((k, d) => k + d.changes.length, 0)
    : 0;
  const drawn = Math.max(n, need);
  // scroll once the picked week is drawn
  useEffect(() => {
    if (!target) return;
    if (need > n) setN(need);
    requestAnimationFrame(() =>
      document
        .querySelector(`[data-day="${target.day}"]`)
        ?.scrollIntoView({ block: "start" }),
    );
  }, [reach?.at]);
  const page = firstChanges(days, drawn);
  const today = istToday();
  // a month's heading counts all its changes, drawn or not
  const perMonth = new Map<string, number>();
  for (const d of days)
    perMonth.set(
      d.day.slice(0, 7),
      (perMonth.get(d.day.slice(0, 7)) ?? 0) + d.changes.length,
    );
  return (
    <>
      {page.shown.map((d, i) => (
        <Fragment key={d.day}>
          {i === 0 ||
          page.shown[i - 1].day.slice(0, 7) !== d.day.slice(0, 7) ? (
            <MonthHead
              month={d.day.slice(0, 7)}
              count={perMonth.get(d.day.slice(0, 7)) ?? 0}
            />
          ) : null}
          <section
            data-day={d.day}
            aria-label={dayHeading(d.day)}
            style={{ scrollMarginTop: "calc(var(--doc-top) + 12px)" }}
          >
            <h2 className="mt-6 mb-1 text-[length:var(--fd-t-11-5)] font-medium uppercase tracking-[0.06em] text-muted-foreground">
              {d.day === today ? "Today" : dayHeading(d.day)}
            </h2>
            <ul>
              {d.changes.map((c) => (
                <Row key={`${c.repo}#${c.pr}`} c={c} />
              ))}
            </ul>
          </section>
        </Fragment>
      ))}
      {page.more > 0 ? (
        <button
          type="button"
          className="my-6 text-sm text-muted-foreground underline-offset-4 hover:text-foreground hover:underline"
          onClick={() => setN(drawn + SHIPPED_PAGE)}
        >
          Show older ({page.more} more)
        </button>
      ) : null}
    </>
  );
}

/** Jump to: this month by week, then earlier months, each with its count; the one on screen is marked. */
export function JumpList({
  weeks,
  months,
  side,
  current,
  onWeek,
  onMonth,
}: {
  weeks: ShippedWeek[];
  months: ShippedMonth[];
  side?: "product" | "factory";
  current: string;
  onWeek: (w: ShippedWeek) => void;
  onMonth: (m: string) => void;
}) {
  const today = istToday();
  const count = (m: ShippedMonth) => (side ? m[side] : m.product + m.factory);
  const earlier = months.filter((m) => count(m) > 0);
  return (
    <>
      {weeks.length ? (
        <>
          <p className="jump-group">{monthName(today.slice(0, 7), today)}</p>
          <ul className="doc-toc-list">
            {weeks.map((w) => {
              const name = weekName(w, today);
              return (
                <li key={w.start}>
                  <button
                    type="button"
                    className="doc-toc-link jump-link"
                    aria-current={w.start === current ? "location" : undefined}
                    onClick={() => onWeek(w)}
                  >
                    <span className="min-w-0 flex-1 truncate">
                      {name}
                      {name === "This week" ? (
                        <span className="jump-dates">{weekDates(w)}</span>
                      ) : null}
                    </span>
                    {name === "This week" ? (
                      <span
                        aria-hidden
                        className="size-1.5 shrink-0 rounded-full bg-primary"
                      />
                    ) : null}
                    <span className="jump-count">{w.count}</span>
                  </button>
                </li>
              );
            })}
          </ul>
        </>
      ) : null}
      {earlier.length ? (
        <>
          <p className="jump-group">Earlier</p>
          <ul className="doc-toc-list">
            {earlier.map((m) => (
              <li key={m.month}>
                <button
                  type="button"
                  className="doc-toc-link jump-link"
                  aria-current={m.month === current ? "location" : undefined}
                  onClick={() => onMonth(m.month)}
                >
                  <span className="min-w-0 flex-1 truncate">
                    {monthName(m.month, today)}
                  </span>
                  <span className="jump-count">
                    {count(m).toLocaleString("en-GB")}
                  </span>
                </button>
              </li>
            ))}
          </ul>
        </>
      ) : null}
    </>
  );
}

/** The day at the top of the screen: the last day heading that has scrolled up to the line under the top bar. */
function useDayInView(list: RefObject<HTMLDivElement | null>, shown: string) {
  const [day, setDay] = useState("");
  useEffect(() => {
    return watchScroll(() => {
      const els = list.current?.querySelectorAll<HTMLElement>("[data-day]");
      if (!els?.length) return setDay("");
      let at = els[0].dataset.day ?? "";
      for (const el of els) {
        if (el.getBoundingClientRect().top > 160) break;
        at = el.dataset.day ?? at;
      }
      setDay(at);
    }).stop;
  }, [list, shown]);
  return day;
}

/** Search: the words go into the URL as they are typed; / focuses it from anywhere but another text box. */
function Search({
  value,
  onChange,
}: {
  value: string;
  onChange: (v: string) => void;
}) {
  const box = useRef<HTMLInputElement>(null);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement | null;
      if (
        e.key !== "/" ||
        e.metaKey ||
        e.ctrlKey ||
        e.altKey ||
        t?.closest("input, textarea, select, [contenteditable='true']")
      )
        return;
      e.preventDefault();
      box.current?.focus();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);
  return (
    <label className="flex h-[34px] w-full min-w-0 items-center gap-2 rounded-[10px] border border-border bg-card px-2.5 text-sm sm:w-[340px]">
      <MagnifyingGlass
        aria-hidden
        className="size-4 shrink-0 text-muted-foreground"
      />
      <input
        ref={box}
        type="search"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder="Search titles, PRs and issues"
        aria-label="Search shipped changes"
        className="min-w-0 flex-1 bg-transparent text-base outline-none placeholder:text-muted-foreground sm:text-sm"
      />
      <kbd className="hidden rounded-[var(--fd-r-4)] border border-border px-1.5 font-mono text-[length:var(--fd-t-11)] text-muted-foreground sm:inline">
        /
      </kbd>
    </label>
  );
}

const chip =
  "inline-flex h-[30px] shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full border border-border bg-card px-3 text-[length:var(--fd-t-12-5)] font-medium";

function AreaMenu({
  area,
  onPick,
}: {
  area?: string;
  onPick: (a?: (typeof AREAS)[number]) => void;
}) {
  const pick = [["", "Every area"], ...AREAS.map((a) => [a, a])] as const;
  return (
    <Menu>
      <MenuTrigger
        className={cn(chip, area && "border-primary/50 text-primary")}
      >
        Area: {area ?? "Every area"}
        <CaretDown aria-hidden className="size-3.5" />
      </MenuTrigger>
      <MenuContent align="start">
        {pick.map(([v, name]) => (
          <MenuItem
            key={name}
            onSelect={() =>
              onPick(v ? (v as (typeof AREAS)[number]) : undefined)
            }
          >
            <Check
              aria-hidden
              className={cn(
                "size-3.5",
                (area ?? "") === v ? "opacity-100" : "opacity-0",
              )}
            />
            {name}
          </MenuItem>
        ))}
      </MenuContent>
    </Menu>
  );
}

/** A read the backend does not serve yet (the page ships on merge, the backend with the next release) is not an error. */
const notYet = (e: unknown) =>
  e instanceof ApiError && (e.status === 404 || e.status === 400);

/** Every change the factory shipped, newest first, with each step it took to production as the shipping policy has it:
 * merged, staging, the release, and a switch's internal, 10% and everyone, switch-backs included. Search, side, type,
 * area and customer fixes filter it; Jump to (right, or folded above the list on a narrow screen) scrolls to a week of
 * this month or opens an earlier month, which is read on its own. */
export default function Shipped() {
  const search = useSearch({ from: "/factory/shipped" }) as ShippedSearch;
  const navigate = useNavigate();
  const recent = shippedRead();
  const q = useDashboardRead(recent.key, recent.fetch, true, instant);
  const picked = shippedMonthRead(search.month ?? "");
  const mq = useDashboardRead(
    picked.key,
    picked.fetch,
    Boolean(search.month),
    instant,
  );
  const set = (s: ShippedSearch, replace = false) =>
    void navigate({
      to: "/factory/shipped",
      search: { ...search, ...s },
      replace,
    });
  const read = search.month ? mq : q;
  const unavailable = notYet(read.error)
    ? "This shows once the next dashboard release is out."
    : read.error instanceof ApiError && read.error.status === 403
      ? "Shipped isn't available to this account."
      : null;
  const { side, kind, find, area, fixes, month } = search;
  const days = useMemo(
    () =>
      byDay(
        (read.data?.changes ?? []).filter((c: ShippedChange) =>
          shown(c, { side, kind, find, area, fixes }),
        ),
      ),
    [read.data, side, kind, find, area, fixes],
  );
  // this month's weeks come from the newest days, whatever month is open
  const recentDays = useMemo(
    () =>
      month
        ? byDay(
            (q.data?.changes ?? []).filter((c) =>
              shown(c, { side, kind, find, area, fixes }),
            ),
          )
        : days,
    [month, q.data, days, side, kind, find, area, fixes],
  );
  const weeks = weeksOf(recentDays);
  const months = q.data?.months ?? [];
  const top = useRef<HTMLDivElement>(null);
  const list = `${month ?? ""}|${side ?? ""}|${kind ?? ""}|${area ?? ""}|${fixes ? 1 : ""}|${find ?? ""}`;
  // measured again whenever the list shows other days
  const inView = useDayInView(top, `${list}|${days.length}`);
  const current =
    month ??
    weeks.find((w) => w.start <= inView && inView <= w.end)?.start ??
    weeks[0]?.start ??
    "";
  const [reach, setReach] = useState<Reach>();
  const [fold, setFold] = useState(false);
  const onWeek = (w: ShippedWeek) => {
    setFold(false);
    // the list it lands in: this month's, under the same filters
    setReach({
      end: w.end,
      at: Date.now(),
      list: `|${side ?? ""}|${kind ?? ""}|${area ?? ""}|${fixes ? 1 : ""}|${find ?? ""}`,
    });
    if (month) set({ month: undefined });
  };
  const onMonth = (m: string) => {
    setFold(false);
    setReach(undefined);
    set({ month: m });
    top.current?.scrollIntoView({ block: "start" });
  };
  const jump =
    weeks.length || months.length ? (
      <JumpList
        weeks={weeks}
        months={months}
        side={side}
        current={current}
        onWeek={onWeek}
        onMonth={onMonth}
      />
    ) : null;
  const filtered = Boolean(find || area || fixes || kind || side);
  return (
    <Shell title="Shipped" sub="Merged pull requests, newest first">
      <div className="bar flex flex-wrap items-center gap-2">
        <Search
          value={find ?? ""}
          onChange={(v) => set({ find: v || undefined }, true)}
        />
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <TabBar<ShippedView>
            label="Side"
            opts={VIEWS}
            cur={side ?? "all"}
            onPick={(v) => set({ side: v === "all" ? undefined : v })}
          />
          <TabBar<ShippedKind>
            label="Type"
            opts={KINDS}
            cur={kind ?? "all"}
            onPick={(v) => set({ kind: v === "all" ? undefined : v })}
          />
          <AreaMenu area={area} onPick={(a) => set({ area: a })} />
          <Toggle
            pressed={Boolean(fixes)}
            onPressedChange={(pressed) => set({ fixes: pressed || undefined })}
            className={cn(
              chip,
              fixes && "border-primary/50 bg-primary/10 text-primary",
            )}
          >
            <User aria-hidden weight="bold" className="size-3.5 text-primary" />
            Customer fixes
          </Toggle>
        </div>
      </div>
      {/* the list and Jump to centre together, so the rail sits right beside the column it controls */}
      <div className="jump-root flex items-start justify-center gap-8">
        <div ref={top} className="w-full min-w-0 max-w-3xl">
          {jump ? (
            <Collapsible
              open={fold}
              onOpenChange={setFold}
              className="doc-fold"
            >
              <CollapsibleTrigger className="doc-fold-bar">
                <TextAlignLeft aria-hidden="true" />
                Jump to
                <span className="doc-fold-at">
                  {month
                    ? monthName(month)
                    : (() => {
                        const w = weeks.find((x) => x.start === current);
                        return w ? weekName(w) : "";
                      })()}
                </span>
                <CaretDown aria-hidden="true" className="doc-fold-caret" />
              </CollapsibleTrigger>
              <CollapsibleContent className="doc-fold-body">
                {jump}
              </CollapsibleContent>
            </Collapsible>
          ) : null}
          {read.isError && !read.data ? (
            unavailable ? (
              <EmptyLine className="empty">{unavailable}</EmptyLine>
            ) : (
              <ReadState q={read} what="What shipped" />
            )
          ) : read.data && !days.length ? (
            <EmptyLine className="empty">
              {filtered
                ? "Nothing shipped matches these filters."
                : month
                  ? `Nothing shipped in ${monthName(month)}.`
                  : "Nothing shipped here in the last 30 days."}
            </EmptyLine>
          ) : (
            // keyed by the filter, so a new filter starts again at the newest changes
            <ShippedList
              key={list}
              days={days}
              reach={reach?.list === list ? reach : undefined}
            />
          )}
        </div>
        {jump ? (
          <aside className="doc-toc" aria-label="Jump to">
            <h2 className="doc-toc-head">Jump to</h2>
            {jump}
          </aside>
        ) : null}
      </div>
    </Shell>
  );
}
