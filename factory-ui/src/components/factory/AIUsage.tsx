import { CaretDown, CaretRight, DotsSixVertical } from "@phosphor-icons/react";
import { useQueryClient } from "@tanstack/react-query";
import {
  Fragment,
  type ReactNode,
  useCallback,
  useEffect,
  useRef,
  useState,
} from "react";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import { DeskAccounts } from "@/components/factory/DeskAccounts";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "@/components/ui/dialog";
import { ApiError, apiService } from "@/lib/api";
import { useDashboardRead, useReadOnOpen } from "@/lib/dashboard-query";
import { useDashboardScope } from "@/lib/dashboard-scope";
import {
  type AccountProvider,
  type AIAccount,
  type AIPool,
  type AISignIn,
  type AIUsage,
  aiUsageKey,
  known,
  resetsIn,
} from "@/lib/front-desk";
import { localTime } from "@/lib/time-zone";
import { cn } from "@/lib/utils";
import { GROUP_BOX, GroupNote, GroupTitle } from "./settings/SettingsList";

const PROVIDERS: Record<string, string> = {
  claude: "Claude",
  codex: "Codex",
  google: "Google",
};

/** Usage older than this means the router could not be read since. */
const OLD_MS = 3 * 60_000;

/** The time of the last good read once it is old or the latest read failed, else null. */
const staleSince = (
  q: { isError: boolean; failureCount: number },
  usage: AIUsage | undefined,
) =>
  usage !== undefined &&
  // a failed read counts at once, while the query is still retrying
  (q.isError ||
    q.failureCount > 0 ||
    Date.now() - Date.parse(usage.as_of) > OLD_MS)
    ? usage.as_of
    : null;

/** staleSince, drawn again when the last good read turns old: a cached answer that doesn't change draws nothing. */
function useStaleSince(
  q: { isError: boolean; failureCount: number },
  usage: AIUsage | undefined,
) {
  const [, redraw] = useState(0);
  const stale = staleSince(q, usage);
  const asOf = usage?.as_of;
  useEffect(() => {
    if (stale || !asOf) return;
    const wait = Date.parse(asOf) + OLD_MS - Date.now();
    const t = setTimeout(() => redraw((n) => n + 1), Math.max(0, wait) + 50);
    return () => clearTimeout(t);
  }, [stale, asOf]);
  return stale;
}

/** Clamped to 0–100, or null when unknown. */
const pct = (v: number | null) =>
  v === null ? null : Math.min(100, Math.max(0, v));

/** The lowest share left across every pool window, or null when none is known: the rail button's warning colour. */
export const lowestLeft = (pools: AIPool[]) => {
  const left = pools
    .flatMap((p) => p.windows.map((w) => pct(w.remaining_percent)))
    .filter((v): v is number => v !== null);
  return left.length ? Math.min(...left) : null;
};

/** A share left on a thin bar: red under 15%, amber under 40%. The pop-over and the Settings table both draw it. */
function LeftBar({ left, className }: { left: number; className?: string }) {
  return (
    <span
      aria-hidden
      className={cn(
        "block h-1 overflow-hidden rounded-full bg-muted",
        className,
      )}
    >
      <span
        className={cn(
          "block h-full rounded-full",
          left < 15 ? "bg-red-500" : left < 40 ? "bg-amber-500" : "bg-primary",
        )}
        style={{ width: `${left}%` }}
      />
    </span>
  );
}

/** The pool cards squeezed into a popover: per provider the weekly limit's % left on a thin bar, then its next reset.
 * No per-account rows. */
export function PoolSummary({
  pools,
  stale,
  empty,
}: {
  pools: AIPool[];
  stale: string | null;
  empty: string;
}) {
  if (!pools.length)
    return (
      <p className="text-[13px] text-muted-foreground">
        {stale === null ? empty : "Usage unavailable."}
      </p>
    );
  return (
    <div className="flex flex-col gap-3">
      {stale === null ? null : (
        <p className="text-[12px] text-muted-foreground">
          Usage unavailable · last updated {localTime(stale)}
        </p>
      )}
      {pools.map((p) => (
        <section
          key={p.provider}
          aria-label={PROVIDERS[p.provider] ?? p.provider}
          className="flex flex-col gap-1.5"
        >
          <span className="text-[13px] font-medium">
            {PROVIDERS[p.provider] ?? p.provider}
          </span>
          {p.windows.map((w) => {
            const left = pct(w.remaining_percent);
            return (
              <div
                key={w.label}
                className="grid grid-cols-[1fr_auto] items-center gap-x-3 gap-y-1 text-[12px]"
              >
                <span className="text-muted-foreground">{w.label}</span>
                <span className="tabular-nums">
                  {left === null ? "Unknown" : `${Math.round(left)}% left`}
                </span>
                {left === null ? (
                  <span
                    aria-hidden
                    className="col-span-2 h-1 rounded-full bg-muted"
                  />
                ) : (
                  <LeftBar left={left} className="col-span-2" />
                )}
              </div>
            );
          })}
          <span className="text-[12px] text-muted-foreground">
            {p.next_reset_at === null
              ? "Reset unknown"
              : resetsIn(p.next_reset_at)}
          </span>
        </section>
      ))}
    </div>
  );
}

const order = (p: string) => {
  const i = Object.keys(PROVIDERS).indexOf(p);
  return i < 0 ? 99 : i;
};

const readUsage = (signal: AbortSignal) =>
  apiService.getFrontDeskAIUsage(signal);

/** The one limit the dashboard shows: the weekly one. Per-model limits (Fable) and the 5-hour limit Claude and Codex
 * dropped stay off; the service sends only the weekly one, and an older service's others are
 * dropped here too. */
const isWeekly = (w: { label: string }) => w.label.toLowerCase() === "weekly";

/** The pools for the rail pop-up, Claude first, with the weekly limit only, so nothing else shows or colours the gauge. */
export const popupPools = (pools: AIPool[]) =>
  [...pools]
    .sort((a, b) => order(a.provider) - order(b.provider))
    .map((p) => ({ ...p, windows: p.windows.filter(isWeekly) }));

/** The pools alone, Claude first, on the same query as Settings, so both share one fetch. Read for the gauge while
 * mounted, and again when the pop-up opens. */
export function usePools(open: boolean) {
  const q = useDashboardRead(aiUsageKey, readUsage);
  useReadOnOpen(aiUsageKey, open);
  const usage = q.data;
  return {
    pools: popupPools(usage?.pools ?? []),
    stale: useStaleSince(q, usage),
    empty: usage
      ? "No usage yet."
      : q.isError
        ? "Usage unavailable."
        : "Reading usage…",
  };
}

const PROVIDER_NAMES: Record<string, string> = {
  claude: "Anthropic",
  codex: "OpenAI",
  google: "Google",
};

/** The one limit a row shows, when the account has one: the weekly one. */
export const mainWindow = (a: AIAccount) => a.windows.find(isWeekly);

type Look = "ok" | "needs" | "unknown";

// the router turns an account off only when its sign-in died, so off asks for a new sign-in too (an older service's word)
const SIGN_IN: Record<AISignIn, [string, Look]> = {
  signed_in: ["Signed in", "ok"],
  reconnect: ["Sign in again", "needs"],
  off: ["Sign in again", "needs"],
};

const DOT: Record<Look, string> = {
  ok: "bg-emerald-500",
  needs: "bg-red-500",
  unknown: "bg-muted-foreground/30",
};

/** One account as the table shows it: the share of its weekly limit left, as the pop-over shows it (null when unknown), when that resets, its
 * sign-in, when the router last read it and the banked resets it has left. `id` is the router's, which ordering names. */
export type SubscriptionRow = {
  key: string;
  id: string | null;
  providerKey: string;
  provider: string;
  account: string;
  left: number | null;
  resetAt: number | null;
  signIn: string;
  look: Look;
  checkedAt: number | null;
  resetsLeft: number | null;
  resetsExpireAt: number | null;
  /** the router's priority; any above 0 means a set (dragged) order */
  priority: number | null;
};

/** The table's rows, Anthropic first, each provider's in the order the router lists them, which is the order it uses
 * them: a set order, or else the soonest weekly reset first. */
export function subscriptionRows(accounts: AIAccount[]): SubscriptionRow[] {
  return [...accounts]
    .sort((a, b) => order(a.provider) - order(b.provider))
    .map((a) => {
      const w = mainWindow(a);
      const left = w ? known(w) : null;
      const [signIn, look] = a.sign_in
        ? SIGN_IN[a.sign_in]
        : ["Unknown", "unknown" as const];
      return {
        key: `${a.provider}:${a.name}`,
        id: a.id,
        providerKey: a.provider,
        provider: PROVIDER_NAMES[a.provider] ?? a.provider,
        account: a.name,
        left: left === null ? null : Math.round(left),
        resetAt: left === null ? null : (w?.reset_at ?? null),
        signIn,
        look,
        checkedAt: a.checked_at,
        resetsLeft: a.resets_left,
        resetsExpireAt: a.resets_expire_at,
        priority: a.priority,
      };
    });
}

/** The rows by provider, in table order: each provider's accounts are ordered on their own. */
export function providerGroups(rows: SubscriptionRow[]) {
  const groups: { provider: string; name: string; rows: SubscriptionRow[] }[] =
    [];
  for (const r of rows) {
    const g = groups.find((x) => x.provider === r.providerKey);
    if (g) g.rows.push(r);
    else groups.push({ provider: r.providerKey, name: r.provider, rows: [r] });
  }
  return groups;
}

/** `list` with the item at `from` moved to `to`. */
export function moved<T>(list: T[], from: number, to: number): T[] {
  const next = [...list];
  const [item] = next.splice(from, 1);
  next.splice(to, 0, item);
  return next;
}

/** Where a dragged row lands, from the rows' heights and how far it moved: past each row whose middle its own middle
 * has crossed. */
export function dropIndex(heights: number[], from: number, dy: number) {
  let to = from;
  let edge = 0;
  const middle =
    heights.slice(0, from).reduce((s, h) => s + h, 0) + heights[from] / 2 + dy;
  heights.forEach((h, i) => {
    const mid = edge + h / 2;
    if (i < from && middle < mid) to--;
    if (i > from && middle > mid) to++;
    edge += h;
  });
  return to;
}

/** "3 resets left", or null when the router doesn't know of any. */
export const resetsLeftLabel = (n: number | null) =>
  n === null || n <= 0 ? null : `${n} reset${n === 1 ? "" : "s"} left`;

const at = (seconds: number | null, now: Date) =>
  seconds === null
    ? null
    : localTime(new Date(seconds * 1000).toISOString(), now);

/** The row's name for screen readers: what it shows, not only whose it is. */
export const rowLabel = (row: SubscriptionRow, reset: string | null) =>
  [
    `${row.provider} ${row.account}`,
    row.left === null
      ? row.look === "needs"
        ? row.signIn.toLowerCase()
        : "weekly limit unknown"
      : `${row.left}% of the weekly limit left`,
    reset === null ? null : `resets ${reset}`,
    resetsLeftLabel(row.resetsLeft),
  ]
    .filter(Boolean)
    .join(", ");

const ordinal = (n: number) =>
  `${n}${n % 10 === 1 && n % 100 !== 11 ? "st" : n % 10 === 2 && n % 100 !== 12 ? "nd" : n % 10 === 3 && n % 100 !== 13 ? "rd" : "th"}`;

type Drag = { from: number; dy: number; heights: number[] };

/** The drag handle: six dots. A drag moves the row, and ↑ ↓ move it by one; either saves the new order at once. */
function Handle({
  label,
  disabled,
  onKey,
  onDown,
}: {
  label: string;
  disabled: boolean;
  onKey: (step: -1 | 1) => void;
  onDown: (e: React.PointerEvent<HTMLButtonElement>) => void;
}) {
  return (
    <button
      type="button"
      aria-label={label}
      disabled={disabled}
      onPointerDown={onDown}
      onKeyDown={(e) => {
        if (e.key === "ArrowUp" || e.key === "ArrowDown") {
          e.preventDefault();
          onKey(e.key === "ArrowUp" ? -1 : 1);
        }
      }}
      className="flex h-11 w-8 shrink-0 cursor-grab touch-none items-center justify-center rounded-md text-muted-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring active:cursor-grabbing disabled:cursor-default disabled:opacity-30 md:h-8 md:w-6 [@media(hover:hover)]:hover:bg-muted"
    >
      <DotsSixVertical aria-hidden weight="bold" className="size-4" />
    </button>
  );
}

function SubscriptionLine({
  row,
  place,
  count,
  now,
  drag,
  onKey,
  onDown,
  onSignIn,
  onRemove,
}: {
  row: SubscriptionRow;
  place: number;
  count: number;
  now: Date;
  drag: { lifted: boolean; shift: number } | null;
  onKey: (step: -1 | 1) => void;
  onDown: (e: React.PointerEvent<HTMLButtonElement>) => void;
  onSignIn?: () => void;
  onRemove: () => void;
}) {
  const [open, setOpen] = useState(false);
  const Caret = open ? CaretDown : CaretRight;
  const banked = resetsLeftLabel(row.resetsLeft);
  const reset =
    row.resetAt === null
      ? null
      : resetsIn(row.resetAt, now.getTime()).replace(/^Resets in/, "in");
  const leftText =
    row.left === null ? (
      row.look === "needs" ? (
        <span className="whitespace-nowrap text-red-400">{row.signIn}</span>
      ) : (
        <span className="text-muted-foreground">Unknown</span>
      )
    ) : (
      <span className="shrink-0 whitespace-nowrap tabular-nums">
        {row.left}% left
      </span>
    );
  const details: [string, ReactNode][] = [
    [
      "Sign-in",
      <span key="s" className="inline-flex items-center gap-1.5">
        <span
          aria-hidden
          className={cn("size-2 rounded-full", DOT[row.look])}
        />
        {row.signIn}
      </span>,
    ],
    ["Last check", at(row.checkedAt, now) ?? "Not yet"],
    ["Resets", at(row.resetAt, now) ?? "Unknown"],
    ["Used", `${ordinal(place + 1)} of ${count}`],
    ...(row.resetsLeft === null
      ? []
      : ([
          [
            "Resets available",
            row.resetsLeft > 0
              ? `${row.resetsLeft}${row.resetsExpireAt === null ? "" : ` · first expires ${at(row.resetsExpireAt, now)}`}`
              : "None",
          ],
        ] as [string, ReactNode][])),
  ];
  return (
    <Collapsible
      open={open}
      onOpenChange={setOpen}
      data-row={row.key}
      style={
        drag
          ? {
              transform: drag.lifted
                ? `translateY(${drag.shift}px) scale(1.015)`
                : `translateY(${drag.shift}px)`,
            }
          : undefined
      }
      className={cn(
        "relative bg-card",
        open && "bg-muted/40",
        // the lifted row follows the pointer at once; the others make room smoothly
        drag?.lifted
          ? "z-10 rounded-lg shadow-[0_12px_32px_rgba(0,0,0,.45)] ring-1 ring-primary/55"
          : drag &&
              "transition-transform duration-200 ease-strong-out motion-reduce:transition-none",
      )}
    >
      <div className="flex items-start gap-1 pl-2 md:items-center">
        <Handle
          label={`Move ${row.account}, used ${ordinal(place + 1)} of ${count}`}
          disabled={count < 2 || row.id === null}
          onKey={onKey}
          onDown={onDown}
        />
        <span
          className={cn(
            "w-5 shrink-0 pt-3 text-center text-[13px] tabular-nums text-muted-foreground md:pt-0",
            place === 0 && "font-semibold text-primary",
          )}
        >
          {place + 1}
        </span>
        <CollapsibleTrigger
          aria-label={rowLabel(row, reset)}
          className="flex min-h-14 min-w-0 flex-1 items-center gap-3 py-2 pr-4 pl-2 text-left [@media(hover:hover)]:hover:bg-muted/50"
        >
          <span className="min-w-0 flex-1">
            <span
              title={row.account}
              className="block truncate text-[length:var(--fd-t-15)] text-foreground max-md:text-[length:var(--phone-ui)]"
            >
              {row.account}
            </span>
            <span className="block truncate text-[length:var(--fd-text-sm)] text-muted-foreground tabular-nums max-md:text-[length:var(--phone-small)]">
              {[reset === null ? null : `Resets ${reset}`, banked]
                .filter(Boolean)
                .join(" · ") || "\u00a0"}
            </span>
          </span>
          <span className="flex shrink-0 items-center gap-2.5 text-[length:var(--fd-text-sm)] text-muted-foreground">
            {row.left === null ? null : (
              <LeftBar left={row.left} className="h-1.5 w-16 max-md:hidden" />
            )}
            <span className="text-right md:min-w-[4.5rem]">{leftText}</span>
          </span>
          <Caret
            aria-hidden
            className="size-3.5 text-muted-foreground opacity-60"
          />
        </CollapsibleTrigger>
      </div>
      <CollapsibleContent className="grid grid-cols-2 gap-x-6 gap-y-2 pr-4 pb-3 pl-[4.75rem] text-[13px] md:flex md:flex-wrap md:gap-x-10 max-md:text-[length:var(--phone-small)]">
        {details.map(([k, v]) =>
          v === null ? null : (
            <div key={k} className="min-w-0">
              <div className="text-xs text-muted-foreground">{k}</div>
              <div className="tabular-nums">{v}</div>
            </div>
          ),
        )}
        <div className="col-span-2 flex flex-wrap gap-2 pt-1 md:basis-full">
          {row.look === "needs" && onSignIn ? (
            <Button type="button" size="sm" onClick={onSignIn}>
              Sign in again
            </Button>
          ) : null}
          {row.id === null ? null : (
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="border-red-500/40 text-red-400 hover:bg-red-500/10 hover:text-red-400"
              onClick={onRemove}
            >
              Remove account
            </Button>
          )}
        </div>
      </CollapsibleContent>
    </Collapsible>
  );
}

type Saved = "idle" | "saving" | "saved" | "failed";

/** The change to the accounts in flight (an order save or a removal), shared by every table and Remove: the service
 * takes one at a time and refuses a second (409). */
type AccountLock = { current: Promise<void> | null };

/** One per page, not per mount: a change still in flight when Settings closes holds it until it ends. */
const accountLock: AccountLock = { current: null };

function hold(lock: AccountLock) {
  let release = () => {};
  const held = new Promise<void>((r) => {
    release = r;
  });
  lock.current = held;
  return () => {
    if (lock.current === held) lock.current = null;
    release();
  };
}

const SAVED: Record<Saved, string> = {
  idle: "Used top to bottom",
  saving: "Saving the order…",
  saved: "Order saved · new chats use it now",
  failed: "Couldn't save the order. Reload and try again.",
};

/** One provider's accounts in the order the router uses them. Drag a row by its handle, or focus it and press ↑ ↓, to
 * change the order; it is saved at once and only new chats follow it. */
function ProviderTable({
  provider,
  name,
  rows,
  now,
  onSignIn,
  onRemove,
  lock,
  footer,
}: {
  provider: string;
  name: string;
  rows: SubscriptionRow[];
  now: Date;
  onSignIn?: (provider: AccountProvider) => void;
  onRemove: (row: SubscriptionRow) => void;
  lock: AccountLock;
  footer?: string;
}) {
  const qc = useQueryClient();
  const scope = useDashboardScope();
  const [mine, setMine] = useState<string[] | null>(null);
  const [drag, setDrag] = useState<Drag | null>(null);
  const [saved, setSaved] = useState<Saved>("idle");
  const list = useRef<HTMLDivElement>(null);
  // the router's order, until a move of ours is saved and read back
  const keys = rows.map((r) => r.key);
  const shown = (
    mine && mine.length === keys.length && mine.every((k) => keys.includes(k))
      ? mine
      : keys
  ).map((k) => rows.find((r) => r.key === k) as SubscriptionRow);

  // the moved order shows at once; once the router's answer is read back, the page shows the router's order again
  const save = async (next: SubscriptionRow[], automatic = false) => {
    const release = hold(lock);
    setMine(next.map((r) => r.key));
    setSaved("saving");
    try {
      await apiService.setAIAccountOrder(
        provider as AccountProvider,
        next.map((r) => r.id as string),
        automatic,
      );
      setSaved("saved");
    } catch {
      setSaved("failed");
    }
    try {
      await qc.invalidateQueries({ queryKey: [...scope.key, ...aiUsageKey] });
    } finally {
      setMine(null);
      // once read back, the header names the order in use again; a failure stays until the next try
      setSaved((s) => (s === "saved" ? "idle" : s));
      release();
    }
  };

  // a dragged order is saved as priorities 0, 1, 2…; all 0 is the automatic order
  const manual = rows.some((r) => (r.priority ?? 0) !== 0);
  const reset = () => {
    if (lock.current || shown.some((r) => r.id === null)) return;
    void save(shown, true);
  };

  const move = (from: number, to: number) => {
    // one change to the accounts at a time, across every table and Remove; a move meanwhile is dropped
    if (lock.current || to < 0 || to >= shown.length || to === from) return;
    const next = moved(shown, from, to);
    if (next.some((r) => r.id === null)) return;
    void save(next);
    // keep the focus on the moved row's handle
    requestAnimationFrame(() =>
      list.current
        ?.querySelectorAll<HTMLButtonElement>("button[aria-label^='Move ']")
        [to]?.focus(),
    );
  };

  const onDown =
    (from: number) => (e: React.PointerEvent<HTMLButtonElement>) => {
      // one pointer at a time, the main button only
      if (drag || e.button !== 0 || !list.current) return;
      e.currentTarget.setPointerCapture(e.pointerId);
      const heights = [...list.current.children].map(
        (el) => el.getBoundingClientRect().height,
      );
      const y0 = e.clientY;
      const id = e.pointerId;
      const target = e.currentTarget;
      const events = [
        "pointerup",
        "pointercancel",
        "lostpointercapture",
      ] as const;
      // only the pointer that started the drag moves or drops it
      const moveTo = (ev: PointerEvent) => {
        if (ev.pointerId === id)
          setDrag({ from, dy: ev.clientY - y0, heights });
      };
      const end = (ev: PointerEvent) => {
        if (ev.pointerId !== id) return;
        target.removeEventListener("pointermove", moveTo);
        for (const t of events) target.removeEventListener(t, end);
        setDrag(null);
        if (ev.type === "pointerup")
          move(from, dropIndex(heights, from, ev.clientY - y0));
      };
      target.addEventListener("pointermove", moveTo);
      for (const t of events) target.addEventListener(t, end);
      setDrag({ from, dy: 0, heights });
    };

  // where each row sits while one is dragged: the lifted one under the pointer, the others making room
  const shiftOf = (i: number) => {
    if (!drag) return null;
    if (i === drag.from) return { lifted: true, shift: drag.dy };
    const to = dropIndex(drag.heights, drag.from, drag.dy);
    const h = drag.heights[drag.from];
    if (drag.from < to && i > drag.from && i <= to)
      return { lifted: false, shift: -h };
    if (drag.from > to && i >= to && i < drag.from)
      return { lifted: false, shift: h };
    return { lifted: false, shift: 0 };
  };

  return (
    <section aria-label={name} className="flex flex-col">
      <GroupTitle
        aside={
          <span className="flex items-baseline gap-2">
            <span
              role="status"
              className={cn(
                "text-[length:var(--fd-text-xs)] text-muted-foreground max-md:text-[length:var(--phone-small)]",
                saved === "saved" && "text-emerald-500",
                saved === "failed" && "text-red-400",
              )}
            >
              {saved !== "idle"
                ? SAVED[saved]
                : shown.length < 2
                  ? ""
                  : manual
                    ? "Your order"
                    : "Automatic · soonest reset first"}
            </span>
            {manual && saved !== "saving" ? (
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={reset}
                title="Go back to the automatic order: the account whose weekly limit resets soonest first"
              >
                Reset
              </Button>
            ) : null}
          </span>
        }
      >
        {name}
      </GroupTitle>
      <div ref={list} className={GROUP_BOX}>
        {shown.map((r, i) => (
          <SubscriptionLine
            key={r.key}
            row={r}
            place={i}
            count={shown.length}
            now={now}
            drag={shiftOf(i)}
            onKey={(step) => move(i, i + step)}
            onDown={onDown(i)}
            onSignIn={onSignIn && (() => onSignIn(provider as AccountProvider))}
            onRemove={() => onRemove(r)}
          />
        ))}
      </div>
      {footer ? <GroupNote>{footer}</GroupNote> : null}
    </section>
  );
}

/** Asks before an account is removed, saying what stops: the router stops using it now and deletes its saved sign-in.
 * A refusal stays in the dialog with what to do. */
function RemoveConfirm({
  row,
  listed,
  onClose,
  onRemoved,
  lock,
}: {
  row: SubscriptionRow | null;
  lock: AccountLock;
  /** whether the router still lists this account, as the table last read it */
  listed: boolean;
  onClose: () => void;
  onRemoved: () => Promise<unknown>;
}) {
  const [sending, setSending] = useState(false);
  const [failed, setFailed] = useState<string | null>(null);
  // once the router no longer lists the account it is removed, whoever removed it, even while this removal is in
  // flight: the dialog closes for good, so an account added back later never inherits it
  useEffect(() => {
    if (row && !listed) {
      setFailed(null);
      setSending(false);
      onClose();
    }
  }, [row, listed, onClose]);
  const close = () => {
    if (sending) return;
    setFailed(null);
    onClose();
  };
  // each opening of the dialog is its own: a late answer to an earlier one changes nothing here
  const opened = useRef(0);
  useEffect(() => {
    opened.current += 1;
    setFailed(null);
    setSending(false);
  }, [row]);
  const remove = async () => {
    if (!row?.id) return;
    const mine = opened.current;
    setSending(true);
    setFailed(null);
    // a move still saving goes first: the service takes one change to the accounts at a time
    while (lock.current) await lock.current;
    // closed or reopened while it waited: this removal is no longer asked for
    if (mine !== opened.current) return;
    const release = hold(lock);
    try {
      await apiService.removeAIAccount(
        row.providerKey as AccountProvider,
        row.id,
      );
      await onRemoved();
      if (mine !== opened.current) return;
      setSending(false);
      onClose();
    } catch (e) {
      if (mine !== opened.current) return;
      setSending(false);
      setFailed(
        e instanceof ApiError && e.status === 409
          ? "The accounts changed. Close this, check the list and try again."
          : "It wasn't removed. If this keeps happening, an account router key may be limited to this account; change that key first.",
      );
    } finally {
      release();
    }
  };
  return (
    <Dialog open={row !== null} onOpenChange={(open) => !open && close()}>
      <DialogContent className="max-w-sm gap-5 rounded-xl max-md:w-[calc(100%-2rem)]">
        <DialogTitle className="pr-8 text-base leading-snug">
          Remove {row?.account}?
        </DialogTitle>
        <DialogDescription
          render={<ul />}
          className="flex flex-col gap-2 text-sm text-foreground"
        >
          <li>
            The router stops using it now. Chats on it move to the next account.
          </li>
          <li>Its saved sign-in is deleted from the factory.</li>
          <li>To use it again, add it with a new sign-in.</li>
        </DialogDescription>
        {failed ? (
          <p role="alert" className="text-sm text-red-400">
            {failed}
          </p>
        ) : null}
        <div className="flex justify-end gap-2">
          <Button variant="outline" onClick={close} disabled={sending}>
            Cancel
          </Button>
          <Button variant="destructive" onClick={remove} disabled={sending}>
            {sending ? "Removing…" : "Remove"}
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}

/** How the router picks an account, under the Anthropic group; Settings search reads it too. */
export const ROUTING_NOTE =
  "New chats go to the top account with limit left. The order is automatic, soonest weekly reset first, so no limit resets unused; drag to set your own, and Reset goes back to automatic. A chat stays on its account until that one runs out or signs out.";

/** Every account, a table per provider in the order the router uses them: account, the weekly limit left and when it
 * resets; a tap opens its sign-in, last check, place and banked resets, with Sign in again and Remove. */
export function SubscriptionsTable({
  rows,
  onSignIn,
}: {
  rows: SubscriptionRow[];
  onSignIn?: (provider: AccountProvider) => void;
}) {
  const now = new Date();
  const qc = useQueryClient();
  const scope = useDashboardScope();
  const [removing, setRemoving] = useState<SubscriptionRow | null>(null);
  const lock = accountLock;
  const closeRemove = useCallback(() => setRemoving(null), []);
  return (
    <div className="flex flex-col gap-7">
      {providerGroups(rows).map((g) => (
        <Fragment key={g.provider}>
          <ProviderTable
            provider={g.provider}
            name={g.name}
            rows={g.rows}
            now={now}
            onSignIn={onSignIn}
            onRemove={setRemoving}
            lock={lock}
            footer={g.provider === "claude" ? ROUTING_NOTE : undefined}
          />
          {/* the desks pick among the Claude accounts, so they follow that table */}
          {g.provider === "claude" ? (
            <DeskAccounts
              choices={g.rows.flatMap((r) =>
                r.id === null
                  ? []
                  : [{ id: r.id, account: r.account, left: r.left }],
              )}
            />
          ) : null}
        </Fragment>
      ))}
      <RemoveConfirm
        row={removing}
        listed={rows.some(
          (r) => r.key === removing?.key && r.id === removing?.id,
        )}
        onClose={closeRemove}
        lock={lock}
        onRemoved={() =>
          qc.invalidateQueries({ queryKey: [...scope.key, ...aiUsageKey] })
        }
      />
    </div>
  );
}

/** The AI subscriptions table for Settings, refreshed every minute while Settings is open, and a search row per account.
 * When the router can't be read, the last good usage stays with the time it is from. */
export function useAIUsage(
  enabled: boolean,
  onSignIn?: (provider: AccountProvider) => void,
) {
  const q = useDashboardRead(aiUsageKey, readUsage, enabled);
  const usage = q.data;
  const rows = subscriptionRows(usage?.accounts ?? []);
  const stale = useStaleSince(q, usage);
  return {
    // Settings search still finds each account and its use
    searchRows: rows.map((r) => ({
      key: r.key,
      title: `${r.provider} · ${r.account}`,
      hint: [
        r.left === null ? r.signIn : `${r.left}% of the weekly limit left`,
        resetsLeftLabel(r.resetsLeft),
      ]
        .filter(Boolean)
        .join(" · "),
    })),
    table: rows.length ? (
      <div className="flex flex-col gap-3">
        {stale === null ? null : (
          <p className="text-[13px] text-muted-foreground max-md:text-[length:var(--phone-small)]">
            Usage unavailable · last updated {localTime(stale)}
          </p>
        )}
        <SubscriptionsTable rows={rows} onSignIn={onSignIn} />
      </div>
    ) : null,
    empty: usage
      ? "No accounts."
      : q.isError
        ? "Usage unavailable."
        : "Reading the accounts…",
  };
}
