import { WIDE } from "@/lib/phone-media";
// The bell: the viewer's notifications in a list that opens from the title bar (a drawer on the phone), and a toast for each
// new one on a device without push. The list is read when open or while the page is visible and focused; the
// service pushes every notification to every device with push, so a device with push shows no toasts and none comes twice.
// The service keeps each one's plain title, kind and task, so the list only lays them out.
import { useHotkey } from "@tanstack/react-hotkeys";
import { pushOn } from "@/components/factory/PushNotifications";
import {
  Bell,
  CircleAlert,
  Clock,
  Info,
  type LucideIcon,
  Rocket,
  TriangleAlert,
} from "lucide-react";
import {
  type ReactElement,
  type ReactNode,
  useCallback,
  useEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { toast } from "sonner";
import { CountBadge } from "@/components/factory/CountBadge";
import { IconButton } from "@/components/factory/IconButton";
import { RoundButton } from "@/components/factory/FrontDeskPhone";
import { PhoneListDrawer } from "@/components/factory/PhoneListDrawer";
import { ShortcutTip } from "@/components/factory/ShortcutTip";
import { Button, type ButtonProps } from "@/components/ui/button";
import { Menu, MenuContent, MenuItem, MenuTrigger } from "@/components/ui/menu";
import { shortAgo } from "@/lib/ago";
import { apiService } from "@/lib/api";
import { useDashboardRead, useReadOnOpen } from "@/lib/dashboard-query";
import type { FrontDeskNotification } from "@/lib/front-desk";
import { useStaff } from "@/lib/staff";
import { useMedia } from "@/lib/use-media";
import { cn } from "@/lib/utils";
import { localToday } from "@/lib/time-zone";
import { instantly } from "@/lib/keyboard-instant";

// the service counts a page as looking for 25 seconds after it last read the list; a gap longer than that, less a margin for
// the time a read takes to arrive, means what came in it was pushed
const BASELINE_GAP_MS = 20_000;
// how long the list stays open before what it shows counts as read
const READ_AFTER_MS = 1_500;
const SEEN_EVENT = "fd-notifications-seen";

/** Opens a notification's /factory url: the page shows the task or card it names. */
export type OpenNotification = (url: string) => void;

const looking = () =>
  document.visibilityState === "visible" && document.hasFocus();

function useLooking() {
  return useSyncExternalStore(
    (change) => {
      window.addEventListener("focus", change);
      window.addEventListener("blur", change);
      document.addEventListener("visibilitychange", change);
      return () => {
        window.removeEventListener("focus", change);
        window.removeEventListener("blur", change);
        document.removeEventListener("visibilitychange", change);
      };
    },
    looking,
    () => false,
  );
}

const notificationsKey = ["front-desk", "notifications"] as const;

/** The viewer's notifications, newest first; readAt is when the read was sent. */
function useNotifications(open = false, visible = true) {
  const looking = useLooking();
  return useDashboardRead(
    notificationsKey,
    async (signal) => {
      const readAt = Date.now();
      return {
        ...(await apiService.getFrontDeskNotifications(signal)),
        readAt,
      };
    },
    open || (visible && looking),
    // a retry could run after the page stopped looking, and a read then would hold back his phone's push
    { retry: false },
  );
}

// The newest id the viewer has read, kept per browser and login; every bell on the page follows it.
const seenKey = (login: string) => `fd-notifications-seen:${login}`;
const readSeen = (login: string) => {
  try {
    return Number(localStorage.getItem(seenKey(login))) || 0;
  } catch {
    return 0;
  }
};
function markSeen(login: string, id: number) {
  try {
    localStorage.setItem(seenKey(login), String(id));
  } catch {
    // a browser without storage shows them unread until the page reloads
  }
  window.dispatchEvent(new Event(SEEN_EVENT));
}
const useSeen = (login: string) =>
  useSyncExternalStore(
    (change) => {
      window.addEventListener(SEEN_EVENT, change);
      window.addEventListener("storage", change);
      return () => {
        window.removeEventListener(SEEN_EVENT, change);
        window.removeEventListener("storage", change);
      };
    },
    () => readSeen(login),
    () => 0,
  );

const KIND: Record<
  FrontDeskNotification["severity"],
  { icon: LucideIcon; className: string; label: string }
> = {
  needs: { icon: CircleAlert, className: "text-primary", label: "Needs you" },
  critical: {
    icon: TriangleAlert,
    className: "text-destructive",
    label: "Critical",
  },
  live: { icon: Rocket, className: "text-muted-foreground", label: "Live" },
  // a change of his running late (jobs/frontdesk-service change_clock.go)
  late: { icon: Clock, className: "text-primary", label: "Late" },
  info: { icon: Info, className: "text-muted-foreground", label: "Report" },
  // a task's result post: drawn as the report it is, and pushed
  done: { icon: Info, className: "text-muted-foreground", label: "Report" },
};

/** One notification: its kind's icon, the plain title in two lines kept even when it needs one, then one line with the
 * task and how long ago, so every row has one height. */
export function NotificationRow({
  n,
  unread,
  now,
  count = 1,
}: {
  n: FrontDeskNotification;
  unread: boolean;
  now: number;
  /** how many notices with this title arrived in a row; the row stands for all of them */
  count?: number;
}) {
  const kind = KIND[n.severity];
  return (
    <span className="fd-notice">
      <kind.icon
        aria-label={kind.label}
        strokeWidth={1.75}
        className={cn("fd-notice-icon", kind.className)}
      />
      <span className="min-w-0 flex-1">
        <span
          className={cn(
            "line-clamp-2 min-h-[2lh] [overflow-wrap:anywhere]",
            unread ? "font-medium text-foreground" : "text-foreground/75",
          )}
        >
          {n.title}
        </span>
        {/* one line, the task last, so a long task name is cut and never the time or the count */}
        <span className="fd-notice-meta truncate">
          {shortAgo(n.at, now)}
          {count > 1 ? ` · ${count} times` : ""}
          {n.task ? ` · ${n.task}` : ""}
        </span>
      </span>
      <span
        aria-hidden
        className={cn("fd-notice-dot", unread && "bg-primary")}
      />
      {unread ? <span className="sr-only">Unread</span> : null}
    </span>
  );
}

// The kinds the service pushes to a device (jobs/frontdesk-service notify.go pushLabel, and wentLive for live).
const PUSHED = new Set<FrontDeskNotification["severity"]>([
  "done",
  "live",
  "late",
  "needs",
  "critical",
]);

/** A toast for each notification that arrives while the page looks, unless this device gets it as a push; called once by the page. */
export function useNotificationToasts(onOpen: OpenNotification) {
  const data = useNotifications().data;
  const shown = useRef<number>(undefined);
  const lastRead = useRef(0);
  const open = useRef(onOpen);
  open.current = onOpen;
  useEffect(() => {
    if (!data) return;
    const list = data.notifications;
    const newest = list[0]?.id ?? 0;
    const gap = data.readAt - lastRead.current;
    lastRead.current = data.readAt;
    // the first read, or one after the page stopped looking, is a baseline: what came before it was pushed instead
    if (shown.current === undefined || gap > BASELINE_GAP_MS) {
      shown.current = newest;
      return;
    }
    const since = shown.current;
    shown.current = Math.max(since, newest);
    const show = (n: FrontDeskNotification) =>
      toast.custom(
        (id) => (
          <button
            type="button"
            onClick={() => {
              toast.dismiss(id);
              open.current(n.url);
            }}
            className="w-full rounded-[var(--fd-radius-md)] border bg-card text-left text-card-foreground shadow-lg"
          >
            <NotificationRow n={n} unread={false} now={Date.now()} />
          </button>
        ),
        { duration: 6000 },
      );
    const fresh = list.filter((x) => x.id > since).reverse();
    // the service pushes only some kinds: the rest are toasts at once on every device, the pushed ones only without push
    for (const n of fresh) if (!PUSHED.has(n.severity)) show(n);
    const pushed = fresh.filter((n) => PUSHED.has(n.severity));
    if (pushed.length)
      void pushOn().then((on) => {
        if (!on) for (const n of pushed) show(n);
      });
  }, [data]);
}

/** The list's state: what is unread, and opening it marks everything read after a moment. */
function useBell(onOpen: OpenNotification, visible = true) {
  const [open, setOpen] = useState(false);
  const read = useNotifications(open, visible);
  const list = read.data?.notifications ?? [];
  const login = useStaff()?.email.toLowerCase().trim() ?? "";
  const seen = useSeen(login);
  useReadOnOpen(notificationsKey, open);
  const newest = list[0]?.id ?? 0;
  const readAll = () => markSeen(login, Math.max(seen, newest));
  useEffect(() => {
    if (!open || newest <= seen) return;
    const t = setTimeout(
      () => markSeen(login, Math.max(readSeen(login), newest)),
      READ_AFTER_MS,
    );
    return () => clearTimeout(t);
  }, [open, newest, seen, login]);
  return {
    list,
    loading: !read.data && !read.isError,
    failed: !read.data && read.isError,
    open,
    unread: list.filter((n) => n.id > seen).length,
    isUnread: (n: FrontDeskNotification) => n.id > seen,
    readAll,
    onOpenChange: setOpen,
    pick: (n: FrontDeskNotification) => {
      setOpen(false);
      onOpen(n.url);
    },
  };
}

type BellState = ReturnType<typeof useBell>;

/**
 * The list, shared by the desktop menu and the phone drawer: a header with Mark all read, then Today and Earlier. item wraps
 * each row in the control its container uses.
 */
function NotificationList({
  b,
  title,
  item,
  action,
}: {
  b: BellState;
  title: ReactNode;
  item: (n: FrontDeskNotification, row: ReactNode) => ReactNode;
  action?: (button: ReactElement, label: string) => ReactNode;
}) {
  const now = Date.now();
  const groups = [
    {
      name: "Today",
      rows: repeats(b.list.filter((n) => localToday(n.at, now))),
    },
    {
      name: "Earlier",
      rows: repeats(b.list.filter((n) => !localToday(n.at, now))),
    },
  ].filter((g) => g.rows.length);
  const label = "Mark all read";
  const button: ButtonProps = {
    variant: "ghost",
    size: "sm",
    className:
      "h-7 px-2 text-[length:var(--fd-text-sm)] font-normal text-primary hover:text-primary",
  };
  return (
    <>
      <div className="fd-notice-header">
        {title}
        {b.unread ? (
          action ? (
            action(<Button {...button} />, label)
          ) : (
            <Button {...button} onClick={b.readAll}>
              {label}
            </Button>
          )
        ) : null}
      </div>
      {groups.length ? (
        groups.map((g) => (
          <section key={g.name} aria-label={g.name}>
            <h3 className="fd-notice-group">{g.name}</h3>
            {g.rows.map(({ n, count, unread }) =>
              item(
                n,
                <NotificationRow
                  n={n}
                  unread={unread.some(b.isUnread)}
                  now={now}
                  count={count}
                />,
              ),
            )}
          </section>
        ))
      ) : (
        <p className="px-3 py-10 text-center text-[length:var(--fd-text-sm)] text-muted-foreground">
          {b.loading
            ? "Loading notifications…"
            : b.failed
              ? "Notifications could not be read. Try again."
              : "You're all caught up"}
        </p>
      )}
    </>
  );
}

/** Notices in a row with the same title, task, link and kind fold into the newest, which opens and counts for them all; one
 * with another link keeps its own row, so every destination stays reachable. */
function repeats(list: FrontDeskNotification[]) {
  const rows: {
    n: FrontDeskNotification;
    count: number;
    unread: FrontDeskNotification[];
  }[] = [];
  for (const n of list) {
    const last = rows.at(-1);
    if (
      last &&
      last.n.title === n.title &&
      last.n.task === n.task &&
      last.n.url === n.url &&
      last.n.severity === n.severity
    ) {
      last.count++;
      last.unread.push(n);
    } else rows.push({ n, count: 1, unread: [n] });
  }
  return rows;
}

// A bell with nothing unread is hidden, like the alerts and the Inbox count; ⌥N still opens the list.
const bellLabel = (unread: number) =>
  unread ? `Notifications, ${unread} unread` : "Notifications";

/** The desktop title bar's bell, with the list as a menu under it. */
export function DesktopBell({ onOpen }: { onOpen: OpenNotification }) {
  const b = useBell(onOpen);
  const markAllRef = useCallback((item: HTMLElement | null) => {
    if (!item) return;
    return () => {
      if (document.activeElement !== item) return;
      item
        .closest('[role="menu"][data-open]')
        ?.querySelector<HTMLElement>('section [role="menuitem"]')
        ?.focus();
    };
  }, []);
  const focusBefore = useRef<Element | null>(null);
  // Don't let the bell's tooltip compete with its open menu.
  const [tip, setTip] = useState(false);
  const onOpenChange = (open: boolean) => {
    if (open) {
      focusBefore.current = document.activeElement;
      setTip(false);
    }
    b.onOpenChange(open);
  };
  // ⌥N opens or closes the list where this bell shows; the physical key, since Option+N starts a ˜ on a Mac; also from the
  // chat field, where nothing gets typed; once per press, so a held key doesn't flicker it
  useHotkey("Alt+[KeyN]", () => instantly(() => onOpenChange(!b.open)), {
    enabled: useMedia(WIDE),
    ignoreInputs: false,
    requireReset: true,
  });
  if (!b.loading && !b.failed && !b.unread && !b.open) return null;
  return (
    <Menu open={b.open} onOpenChange={onOpenChange}>
      <ShortcutTip
        label="Notifications"
        keys={["⌥", "N"]}
        className="flex"
        open={tip}
        onOpenChange={(open) => setTip(open && !b.open)}
      >
        <MenuTrigger render={<IconButton label={bellLabel(b.unread)} badged />}>
          <Bell strokeWidth={1.5} />
          <CountBadge n={b.unread} />
        </MenuTrigger>
      </ShortcutTip>
      <MenuContent
        align="end"
        // focus goes back where it was, like the chat field; landing on the bell would open its tooltip and leave it up
        finalFocus={() =>
          focusBefore.current instanceof HTMLElement
            ? focusBefore.current
            : null
        }
        className="fd-menu max-h-[70vh] w-[var(--fd-notices)] overflow-y-auto"
      >
        <NotificationList
          b={b}
          title={
            <span className="text-[length:var(--fd-text-base)] font-medium">
              Notifications
            </span>
          }
          action={(button, label) => (
            // a menu item, so the arrow keys reach it; it keeps the menu open
            <MenuItem
              ref={markAllRef}
              render={button}
              onSelect={(e) => {
                e.preventDefault();
                b.readAll();
              }}
            >
              {label}
            </MenuItem>
          )}
          item={(n, row) => (
            <MenuItem
              key={n.id}
              className="block h-auto rounded-[var(--fd-radius-md)] p-0"
              onSelect={() => b.pick(n)}
            >
              {row}
            </MenuItem>
          )}
        />
      </MenuContent>
    </Menu>
  );
}

/** The phone top bar's bell, beside the Inbox count, with the same list in a drawer. */
export function PhoneBell({
  onOpen,
  visible = true,
}: {
  onOpen: OpenNotification;
  visible?: boolean;
}) {
  const b = useBell(onOpen, visible);
  const trigger = useRef<HTMLButtonElement>(null);
  if (!b.loading && !b.failed && !b.unread && !b.open) return null;
  return (
    <>
      <RoundButton
        ref={trigger}
        label={bellLabel(b.unread)}
        className="relative"
        onClick={() => b.onOpenChange(true)}
      >
        <Bell strokeWidth={1.5} />
        <CountBadge n={b.unread} />
      </RoundButton>
      <PhoneListDrawer
        open={b.open}
        onOpenChange={b.onOpenChange}
        title="Notifications"
        finalFocus={() => trigger.current}
      >
        <NotificationList
          b={b}
          title={
            <span className="text-[length:var(--phone-ui)] font-semibold">
              Notifications
            </span>
          }
          item={(n, row) => (
            <button
              key={n.id}
              type="button"
              onClick={() => b.pick(n)}
              className="fd-press block w-full rounded-[var(--fd-radius-md)] text-left active:bg-accent"
            >
              {row}
            </button>
          )}
        />
      </PhoneListDrawer>
    </>
  );
}
