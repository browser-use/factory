// The Explainers icon beside Approvals: the pages, PDFs and Markdown files sent to the viewer in the last week, read and
// unread with an unread count that hides at zero. Its list opens from the title bar (a drawer on the phone); a row opens the file in the viewer,
// which marks it read (lib/explainers.ts); Mark All as Read clears the count; a row's own action (hover or U on the
// desktop, a swipe right on the phone) marks it read or unread.
import { useHotkey } from "@tanstack/react-hotkeys";
import { Article } from "@phosphor-icons/react";
import { Mail, MailOpen } from "lucide-react";
import {
  type KeyboardEvent,
  type PointerEvent,
  type ReactNode,
  useRef,
  useState,
} from "react";
import { CountBadge } from "@/components/factory/CountBadge";
import { IconButton } from "@/components/factory/IconButton";
import { IconSlot } from "@/components/factory/IconSlot";
import { RoundButton, RoundSlot } from "@/components/factory/FrontDeskPhone";
import { useMediaViewer } from "@/components/factory/MediaViewer";
import { PhoneListDrawer } from "@/components/factory/PhoneListDrawer";
import { ShortcutTip } from "@/components/factory/ShortcutTip";
import { Button } from "@/components/ui/button";
import { Menu, MenuContent, MenuItem, MenuTrigger } from "@/components/ui/menu";
import { useReadOnOpen } from "@/lib/dashboard-query";
import {
  type Explainer,
  explainersKey,
  useExplainers,
  useMarkExplainers,
  useReadExplainer,
} from "@/lib/explainers";
import { shortAgo } from "@/lib/ago";
import { taskImageUrl } from "@/lib/front-desk";
import { WIDE } from "@/lib/phone-media";
import { useMedia } from "@/lib/use-media";
import { localToday } from "@/lib/time-zone";
import { instantly } from "@/lib/keyboard-instant";

const KIND = { html: "Page", pdf: "PDF", markdown: "Notes" } as const;

const label = (n: number) => (n ? `Explainers, ${n} unread` : "Explainers");

const MARK_ALL = "Mark All as Read";

const markLabel = (e: Explainer) =>
  e.read ? "Mark as Unread" : "Mark as Read";

/** The list's state, shared by the desktop menu and the phone drawer. */
function useExplainerList() {
  const got = useExplainers();
  const list = got ?? [];
  const [open, setOpen] = useState(false);
  useReadOnOpen(explainersKey, open);
  const view = useMediaViewer();
  const read = useReadExplainer();
  const marks = useMarkExplainers();
  return {
    list,
    loading: !got,
    unread: list.filter((e) => !e.read).length,
    open,
    setOpen,
    ...marks,
    toggle: (e: Explainer) => marks.set(e, !e.read),
    pick: (e: Explainer) => {
      setOpen(false);
      // also where no viewer is mounted and the file opens in a new tab
      read(e.id, e.media);
      view(
        [
          {
            url: taskImageUrl(e.id),
            name: e.task_title || e.label,
            kind: e.media as "html" | "pdf" | "markdown",
            id: e.id,
          },
        ],
        0,
      );
    },
  };
}

/** One explainer: the task's title in two lines kept even when it needs one, then one line with its kind, the file's name
 * and how long ago (one height for every row), and at the end a
 * dot while it is unread. action takes the dot's place while the row is highlighted (desktop); the slot keeps its size, so
 * nothing moves. */
export function ExplainerRow({
  e,
  now,
  action,
}: {
  e: Explainer;
  now: number;
  action?: ReactNode;
}) {
  return (
    <span className="fd-notice">
      <Article
        aria-hidden
        strokeWidth={1.75}
        className="fd-notice-icon text-muted-foreground"
      />
      <span className="min-w-0 flex-1">
        <span className="line-clamp-2 min-h-[2lh] break-words font-medium text-foreground">
          {e.task_title || e.task}
        </span>
        {/* one line, the file's name last, so a long one is cut and never how long ago */}
        <span className="fd-notice-meta truncate">
          {`${shortAgo(e.at, now)} · ${KIND[e.media as keyof typeof KIND]} · ${e.label}`}
        </span>
      </span>
      <span className="fd-explainer-slot">
        <span
          aria-hidden
          className={`fd-notice-dot ${e.read ? "bg-transparent" : "bg-primary"} ${action ? "group-hover:opacity-0 group-data-highlighted:opacity-0" : ""}`}
        />
        {action}
      </span>
      {e.read ? null : <span className="sr-only">Unread</span>}
    </span>
  );
}

/** The list: a header with Mark All as Read while any is unread, then Today and Earlier. item wraps each row in the
 * control its container uses. */
function ExplainerList({
  list,
  title,
  markAll,
  item,
}: {
  list: Explainer[];
  title: ReactNode;
  markAll: ReactNode;
  item: (e: Explainer, now: number) => ReactNode;
}) {
  const now = Date.now();
  const groups = [
    { name: "Today", rows: list.filter((e) => localToday(e.at, now)) },
    { name: "Earlier", rows: list.filter((e) => !localToday(e.at, now)) },
  ].filter((g) => g.rows.length);
  return (
    <>
      <div className="fd-notice-header">
        {title}
        {list.some((e) => !e.read) ? markAll : null}
      </div>
      {groups.map((g) => (
        <section key={g.name} aria-label={g.name}>
          <h3 className="fd-notice-group">{g.name}</h3>
          {g.rows.map((e) => item(e, now))}
        </section>
      ))}
    </>
  );
}

const markAllButton = {
  variant: "ghost",
  size: "sm",
  className:
    "h-7 px-2 text-[length:var(--fd-text-sm)] font-normal text-primary hover:text-primary",
} as const;

/** The title bar's icon and its menu; nothing while no explainer came in the last week. */
export function ExplainersButton() {
  const x = useExplainerList();
  // ⌥E opens or closes the list, like ⌥N the bell's; the physical key, since Option+E starts an accent on a Mac
  useHotkey("Alt+[KeyE]", () => instantly(() => x.setOpen(!x.open)), {
    enabled: useMedia(WIDE) && x.list.length > 0,
    ignoreInputs: false,
    requireReset: true,
  });
  if (x.loading)
    return (
      <IconSlot>
        <Article aria-hidden />
      </IconSlot>
    );
  if (!x.list.length) return null;
  // U marks the highlighted row read or unread, as in Mail
  const onKeyDown = (k: KeyboardEvent) => {
    if (k.key.toLowerCase() !== "u" || k.metaKey || k.ctrlKey || k.altKey)
      return;
    const id = (k.currentTarget as HTMLElement).querySelector<HTMLElement>(
      "[data-explainer][data-highlighted]",
    )?.dataset.explainer;
    const e = x.list.find((e) => e.id === id);
    if (!e) return;
    k.preventDefault();
    x.toggle(e);
  };
  return (
    <Menu open={x.open} onOpenChange={x.setOpen}>
      <ShortcutTip label="Explainers" keys={["⌥", "E"]} className="flex">
        <MenuTrigger render={<IconButton label={label(x.unread)} badged />}>
          <Article aria-hidden />
          <CountBadge n={x.unread} />
        </MenuTrigger>
      </ShortcutTip>
      <MenuContent
        align="end"
        onKeyDown={onKeyDown}
        className="fd-menu max-h-[70vh] w-[var(--fd-notices)] overflow-y-auto"
      >
        <ExplainerList
          list={x.list}
          title={
            <span className="text-[length:var(--fd-text-base)] font-medium">
              Explainers
            </span>
          }
          markAll={
            // a menu item, so the arrow keys reach it; it keeps the menu open
            <MenuItem
              render={<Button {...markAllButton} />}
              onSelect={(e) => {
                e.preventDefault();
                x.readAll();
              }}
            >
              {MARK_ALL}
            </MenuItem>
          }
          item={(e, now) => (
            <MenuItem
              key={e.id}
              data-explainer={e.id}
              className="group block h-auto rounded-[var(--fd-radius-md)] p-0"
              onSelect={() => x.pick(e)}
            >
              <ExplainerRow
                e={e}
                now={now}
                action={
                  <ShortcutTip
                    label={markLabel(e)}
                    keys={["U"]}
                    className="fd-explainer-action"
                  >
                    <button
                      type="button"
                      tabIndex={-1}
                      aria-label={markLabel(e)}
                      // the row's own select would open the file
                      onPointerDown={(p) => p.stopPropagation()}
                      onClick={(c) => {
                        c.stopPropagation();
                        c.preventDefault();
                        x.toggle(e);
                      }}
                      className="flex size-6 items-center justify-center rounded-[var(--fd-radius-sm)] border border-border bg-card text-foreground shadow-sm [&_svg]:size-3.5"
                    >
                      {e.read ? <Mail aria-hidden /> : <MailOpen aria-hidden />}
                    </button>
                  </ShortcutTip>
                }
              />
            </MenuItem>
          )}
        />
      </MenuContent>
    </Menu>
  );
}

/** How far a row moves before letting go marks it, and how far it can go. */
const SWIPE_ACT = 72;
const SWIPE_MAX = 112;

/** A phone row that opens its file on a tap and, swiped right, shows Read (or Unread) under it; let go past SWIPE_ACT and
 * it marks the row, as in Mail. A mostly vertical move is left to the list's scroll and the drawer. */
function SwipeRow({
  e,
  onOpen,
  onToggle,
  children,
}: {
  e: Explainer;
  onOpen: () => void;
  onToggle: () => void;
  children: ReactNode;
}) {
  const [dx, setDx] = useState(0);
  const drag = useRef<{ x: number; y: number; on: boolean; dx: number } | null>(
    null,
  );
  const swiped = useRef(false);
  const down = (p: PointerEvent) => {
    swiped.current = false;
    drag.current = { x: p.clientX, y: p.clientY, on: false, dx: 0 };
  };
  const move = (p: PointerEvent) => {
    const d = drag.current;
    if (!d) return;
    const mx = p.clientX - d.x;
    const my = p.clientY - d.y;
    if (!d.on) {
      if (Math.abs(my) > 8 && Math.abs(my) >= Math.abs(mx)) {
        drag.current = null;
        return;
      }
      if (mx <= 8) return;
      d.on = true;
      p.currentTarget.setPointerCapture?.(p.pointerId);
    }
    // kept on the drag too, so a release in the same frame as one fast move still counts its distance
    d.dx = Math.min(Math.max(mx, 0), SWIPE_MAX);
    setDx(d.dx);
  };
  const up = () => {
    const d = drag.current;
    if (d?.on) {
      swiped.current = true;
      if (d.dx >= SWIPE_ACT) onToggle();
    }
    drag.current = null;
    setDx(0);
  };
  // an interrupted gesture marks nothing
  const cancel = () => {
    drag.current = null;
    setDx(0);
  };
  const Icon = e.read ? Mail : MailOpen;
  return (
    <div
      className="relative overflow-hidden rounded-[var(--fd-radius-md)]"
      // the drawer's own drag would take a sideways move
      data-vaul-no-drag=""
    >
      <span
        aria-hidden
        className="absolute inset-y-0 left-0 flex flex-col items-center justify-center gap-1 overflow-hidden bg-primary text-[length:var(--fd-text-sm)] font-medium text-primary-foreground [&_svg]:size-5"
        style={{ width: Math.max(dx, 0) }}
      >
        {dx > 40 ? (
          <>
            <Icon />
            {e.read ? "Unread" : "Read"}
          </>
        ) : null}
      </span>
      <button
        type="button"
        onPointerDown={down}
        onPointerMove={move}
        onPointerUp={up}
        onPointerCancel={cancel}
        onClick={() => {
          if (swiped.current) swiped.current = false;
          else onOpen();
        }}
        style={{
          transform: dx ? `translateX(${dx}px)` : undefined,
          transition: drag.current?.on
            ? "none"
            : "transform 240ms cubic-bezier(0.2, 0.8, 0.2, 1)",
        }}
        className="fd-press relative block w-full touch-pan-y rounded-[var(--fd-radius-md)] bg-card text-left active:bg-accent"
      >
        {children}
      </button>
    </div>
  );
}

/** The phone top bar's icon beside the Approvals count, with the same list in a drawer; nothing while no explainer came in
 * the last week. */
export function PhoneExplainers() {
  const x = useExplainerList();
  if (x.loading)
    return (
      <RoundSlot>
        <Article aria-hidden />
      </RoundSlot>
    );
  if (!x.list.length) return null;
  return (
    <>
      <RoundButton
        label={label(x.unread)}
        className="relative"
        onClick={() => x.setOpen(true)}
      >
        <Article aria-hidden />
        <CountBadge n={x.unread} />
      </RoundButton>
      <PhoneListDrawer
        open={x.open}
        onOpenChange={x.setOpen}
        title="Explainers"
      >
        <ExplainerList
          list={x.list}
          title={
            <span className="text-[length:var(--phone-ui)] font-semibold">
              Explainers
            </span>
          }
          markAll={
            <Button {...markAllButton} onClick={x.readAll}>
              {MARK_ALL}
            </Button>
          }
          item={(e, now) => (
            <SwipeRow
              key={e.id}
              e={e}
              onOpen={() => x.pick(e)}
              onToggle={() => x.toggle(e)}
            >
              <ExplainerRow e={e} now={now} />
            </SwipeRow>
          )}
        />
      </PhoneListDrawer>
    </>
  );
}
