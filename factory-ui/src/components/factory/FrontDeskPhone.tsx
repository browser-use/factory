import { SettingsDialog } from "./SettingsLazy";
import { Badge } from "@/components/ui/badge";
import { useScrollEdges } from "@/lib/scroll-edges";
import { usePresence } from "@/lib/use-presence";
import { useNavigate, useRouter } from "@tanstack/react-router";
import {
  ChartColumn,
  ChevronDown,
  ListChecks,
  Search,
  SquarePen,
} from "lucide-react";
import { Fragment, type ReactNode, Suspense, useRef, useState } from "react";
import {
  pickDesk,
  resolveDesks,
  useDeskPrefetch,
} from "@/components/factory/DeskSelector";
import { CountBadge } from "@/components/factory/CountBadge";
import { PhoneListDrawer } from "@/components/factory/PhoneListDrawer";
import { Button } from "@/components/ui/button";
import {
  Menu,
  MenuCheckboxItem,
  MenuContent,
  MenuTrigger,
} from "@/components/ui/menu";
import { Separator } from "@/components/ui/separator";
import { Tab, Tabs } from "./ViewPicker";
import { useWarmPage } from "@/lib/instant";
import {
  type Desk,
  type FrontDeskViewer,
  deskName,
  deskTitle,
} from "@/lib/front-desk";
import {
  MACHINES_NAV,
  SHIPPED_NAV,
  SLACK_NAV,
  STATS_NAV,
  preloadPage,
} from "@/lib/kx-nav";
import { NAV_ICON, navWeight } from "@/lib/nav-icons";
import { useStaff } from "@/lib/staff";
import { cn } from "@/lib/utils";
import { DeskDot } from "./DeskSelector";
import { Stats } from "./TokenMeter";
import {
  Drawer,
  DrawerClose,
  DrawerContent,
  DrawerDescription,
  DrawerTitle,
} from "@/components/ui/drawer";

/** The phone's round icon button: a near-black fill with a thin light rim and an outline icon, sized by the phone scale. */
export function RoundButton({
  label,
  className,
  children,
  ...props
}: React.ComponentProps<typeof Button> & { label: string }) {
  return (
    <Button
      type="button"
      variant="ghost"
      size="icon"
      aria-label={label}
      className={cn(
        "fd-hit size-[var(--phone-btn)] shrink-0 rounded-full bg-[var(--phone-glass)] text-foreground shadow-[var(--phone-glass-rim)] hover:bg-[var(--phone-glass)] [&_svg]:size-[var(--phone-icon)]",
        className,
      )}
      {...props}
    >
      {children}
    </Button>
  );
}

/** A RoundButton's place while what it shows is still loading: the same icon, not pressable, so the buttons beside it
 * don't move when it comes. */
export function RoundSlot({ children }: { children: ReactNode }) {
  return (
    <RoundButton
      label=""
      aria-hidden
      tabIndex={-1}
      className="pointer-events-none"
    >
      {children}
    </RoundButton>
  );
}

/** The top bar of every phone page: one round button (Back or Menu), the title with a grey subtitle, then the
 * page's actions grouped in one pill. It sits on the page background with a thin line under it. */
export function PhoneTopBar({
  left,
  title,
  subtitle,
  meter,
  children,
}: {
  left: ReactNode;
  title: ReactNode;
  subtitle?: ReactNode;
  /** The subtitle holds the token meter, which needs less room than a title. */
  meter?: boolean;
  /** The actions, RoundButtons; the pill hides while none renders. */
  children?: ReactNode;
}) {
  // the icons from the top-bar scale, over RoundButton's own size
  const icons = "[&_svg]:size-[var(--phone-topbar-icon)]! [&_svg]:stroke-2";
  return (
    <div className="sticky top-0 z-30 flex min-h-[calc(var(--phone-topbar)+env(safe-area-inset-top))] fd-edge-fade shrink-0 items-center gap-3 bg-background pl-[max(1rem,env(safe-area-inset-left))] pr-[max(1rem,env(safe-area-inset-right))] pt-[env(safe-area-inset-top)] md:hidden">
      <div
        className={cn(
          "flex shrink-0 [&_button]:size-[var(--phone-topbar-btn)]",
          icons,
        )}
      >
        {left}
      </div>
      <div
        className={cn(
          "min-w-0 py-2 leading-tight",
          // the title keeps room for a word or two (Issues, Artifacts) however many buttons show
          meter ? "grow basis-19" : "grow basis-24",
        )}
      >
        <div
          className={cn(
            "select-none py-0.5 text-[length:var(--phone-topbar-title)] font-semibold [-webkit-touch-callout:none]",
            // one line, cut with an ellipsis and never inside a word; a control in the title, such as the desk switch,
            // keeps its own height
            typeof title === "string" && "truncate",
          )}
        >
          {title}
        </div>
        {subtitle ? (
          <div className="mt-0.5 truncate select-none text-[length:var(--phone-topbar-sub)] text-muted-foreground">
            {subtitle}
          </div>
        ) : null}
      </div>
      <div
        className={cn(
          "h-[var(--phone-topbar-btn)] items-center rounded-full bg-[var(--phone-glass)] px-0.5 shadow-[var(--phone-glass-rim)] empty:hidden [&_button]:h-full [&_button]:bg-transparent [&_button]:shadow-none",
          // the buttons narrow first (from 40 to 32px), the title's column after them; with the meter, where they are
          // narrowest, each takes only its own taps
          "grid shrink-[9999] auto-cols-[minmax(2rem,2.5rem)] grid-flow-col [&_button]:w-full",
          meter && "pointer-coarse:[&_button]:after:inset-x-0",
          icons,
        )}
      >
        {children}
      </div>
    </div>
  );
}

/** The top bar's approvals: the Inbox icon with the count of open Inbox cards, and nothing at zero. */
export function PhoneInboxCount({
  count,
  onOpen,
}: {
  count: number;
  onOpen: () => void;
}) {
  if (!count) return null;
  return (
    <RoundButton
      label={`Approvals, ${count} waiting`}
      className="relative"
      onClick={onOpen}
    >
      <NAV_ICON.inbox aria-hidden />
      <CountBadge n={count} />
    </RoundButton>
  );
}

/** The list screen's title: the page, with a desk switcher for an admin with several desks. */
export function PhoneListTitle({
  viewer,
  desks,
  desk,
  page,
}: {
  viewer: FrontDeskViewer;
  desks: Desk[];
  desk: Desk;
  /** The page on screen. */
  page: string;
}) {
  const { ordered } = resolveDesks(viewer, desks, desk.id);
  if (!viewer.admin || ordered.length < 2)
    return <span className="block truncate">{page}</span>;
  return (
    <Menu>
      <MenuTrigger
        render={
          <Button
            variant="ghost"
            aria-label={`Choose Front desk, current: ${deskName(desk, viewer.login)}`}
            className="h-auto max-w-full gap-1 p-0 text-[length:inherit] font-[inherit] hover:bg-transparent"
          />
        }
      >
        <span className="truncate">{page}</span>
        <ChevronDown className="size-4 shrink-0 text-muted-foreground" />
      </MenuTrigger>
      <MenuContent align="start" className="w-72">
        <PhoneDeskRows desks={ordered} desk={desk} viewer={viewer} />
      </MenuContent>
    </Menu>
  );
}

/** The phone picker's rows, mounted only while it is open. */
function PhoneDeskRows({
  desks,
  desk,
  viewer,
}: {
  desks: Desk[];
  desk: Desk;
  viewer: FrontDeskViewer;
}) {
  const ahead = useDeskPrefetch(desks, desk.id);
  return (
    <>
      {desks.map((d) => (
        <MenuCheckboxItem
          key={d.id}
          value={d.id}
          {...ahead(d.id)}
          checked={d.id === desk.id}
          closeOnSelect
          onCheckedChange={() => pickDesk(d.id)}
          className="gap-2 py-2.5"
        >
          <DeskDot state={d.state} small />
          <span className="min-w-0 flex-1 truncate">
            {deskTitle(d, viewer.login)}
          </span>
          {d.unread > 0 ? (
            <span className="text-xs text-blue-500">{d.unread} new</span>
          ) : null}
        </MenuCheckboxItem>
      ))}
    </>
  );
}

/** One of the Open / Done or Open / All pills. */
export type PhoneFilter = "open" | "done";
const PILLS: [PhoneFilter, string][] = [
  ["open", "Open"],
  ["done", "Done"],
];

/** Sideways-scrolling filter pills and the other desks, each with an online dot. */
export function PhonePills({
  value,
  onChange,
  desks,
  desk,
  admin,
  viewer,
}: {
  value: PhoneFilter;
  onChange: (f: PhoneFilter) => void;
  desks: Desk[];
  desk: Desk;
  admin: boolean;
  /** The viewer's login: their own loop desks go without the owner hint. */
  viewer: string;
}) {
  const others = admin ? desks.filter((d) => d.id !== desk.id) : [];
  const edges = useScrollEdges<HTMLDivElement>();
  return (
    <div
      ref={edges}
      className="fd-scroll-x flex scroll-px-3 gap-1 overscroll-x-contain px-3 py-2 md:hidden"
    >
      <Tabs
        type="single"
        value={value}
        aria-label="Show tasks"
        onValueChange={(v) => v && onChange(v as PhoneFilter)}
        className="overflow-visible"
      >
        {PILLS.map(([f, label]) => (
          <Tab key={f} value={f}>
            {label}
          </Tab>
        ))}
      </Tabs>
      {others.map((d) => (
        <Button
          key={d.id}
          type="button"
          variant="ghost"
          onClick={() => pickDesk(d.id)}
          className="h-8 shrink-0 gap-1.5 rounded-full px-2.5 text-[length:var(--phone-ui)] font-medium text-muted-foreground hover:bg-transparent hover:text-foreground"
        >
          <DeskDot state={d.state} />
          {deskName(d, viewer)}
        </Button>
      ))}
    </div>
  );
}

const NAV = [
  { key: "home", label: "Front desk", icon: NAV_ICON.home },
  { key: "inbox", label: "Inbox", icon: NAV_ICON.inbox },
  { key: "tasks", label: "Progress", icon: ListChecks },
  {
    key: "backlog",
    label: "Backlog",
    icon: NAV_ICON.backlog,
    href: "/factory/issues?status=backlog",
  },
  {
    key: "issues",
    label: "Issues",
    icon: NAV_ICON.issues,
    href: "/factory/issues",
  },
  {
    key: "artifacts",
    label: "Artifacts",
    icon: NAV_ICON.artifacts,
    href: "/factory/artifacts",
  },
  {
    key: "docs",
    label: "Docs",
    icon: NAV_ICON.docs,
    href: "/factory/docs",
  },
] as const;

export function PhoneDrawer({
  controller,
  open,
  onOpenChange,
  current,
  inbox,
  onInbox,
  onProgress,
  onSearch,
  onNew,
  filters,
}: {
  controller: DrawerController<unknown, unknown>;
  open: boolean;
  onOpenChange: (o: boolean) => void;
  /** The nav entry that is current, by key. */
  current: string;
  /** How many cards wait in the Inbox. */
  inbox: number;
  /** Opens the Inbox; without it the menu has no Inbox. */
  onInbox?: () => void;
  /** Opens Progress; without it (a layout with no task list, or outside Front desk) the menu has no Progress. */
  onProgress?: () => void;
  onSearch: () => void;
  onNew: () => void;
  /** The filter list under the nav, where the person's layout has it (task fd-the user-phone-filters). */
  filters?: ReactNode;
}) {
  const navigate = useNavigate();
  const staff = useStaff();
  const router = useRouter();
  const warmPage = useWarmPage();
  const [settings, setSettings] = useState(false);
  const [settingsMounted, settingsClosed] = usePresence(settings);
  const [stats, setStats] = useState(false);
  const statsTrigger = useRef<HTMLButtonElement>(null);
  const [searchOnClose, setSearchOnClose] = useState(false);
  const close = () => onOpenChange(false);
  const more = (
    staff?.gateAdmin
      ? [STATS_NAV, SHIPPED_NAV, SLACK_NAV, MACHINES_NAV]
      : [SHIPPED_NAV]
  ).map((n) => ({ key: n.href, label: n.name, icon: n.icon, href: n.href }));
  // the filter list, under its own divider, follows the Factory's own pages and comes before the others, so it shows
  // without a scroll
  const filterList = filters ? (
    <>
      <Separator className="mx-3 my-2 w-auto" />
      {filters}
    </>
  ) : null;
  const nav = NAV.filter(
    (n) => (n.key !== "inbox" || onInbox) && (n.key !== "tasks" || onProgress),
  );
  const act = (key: string, href?: string) => {
    if (key === "home") onNew();
    else if (key === "inbox") onInbox?.();
    else if (key === "tasks") onProgress?.();
    else if (href) void navigate({ href });
    close();
  };
  return (
    <>
      <Drawer
        controller={controller}
        side="left"
        open={open}
        modal={!settings && !stats}
        dismissible={!settings && !stats}
        onOpenChange={onOpenChange}
        onOpenChangeComplete={(open) => {
          if (open || !searchOnClose) return;
          setSearchOnClose(false);
          onSearch();
        }}
      >
        <DrawerContent
          finalFocus={searchOnClose ? "none" : undefined}
          className="h-full gap-0 overflow-hidden rounded-r-[28px] bg-sidebar p-0 [--border:var(--sidebar-border)] pt-[env(safe-area-inset-top)] pb-[max(1.5rem,env(safe-area-inset-bottom))] shadow-lg data-[side=left]:w-[80%] data-[side=left]:border-0 data-[side=left]:sm:max-w-none"
        >
          <div className="sr-only">
            <DrawerClose>Close menu</DrawerClose>
          </div>
          <DrawerTitle className="sr-only">Front desk menu</DrawerTitle>
          <DrawerDescription className="sr-only">
            Go to another part of the factory
          </DrawerDescription>
          <div className="flex h-[var(--phone-bar)] items-center justify-between px-5">
            <div className="text-[length:var(--phone-title)] font-semibold">
              Front desk
            </div>
            <RoundButton
              label="Search tasks"
              onClick={() => {
                setSearchOnClose(true);
                close();
              }}
            >
              <Search strokeWidth={1.5} />
            </RoundButton>
          </div>
          <div className="mt-2 min-h-0 flex-1 overflow-y-auto overscroll-contain">
            <nav className="flex flex-col gap-0.5 px-3" aria-label="Front desk">
              {[...nav, ...more].map((n, i) => {
                const href = "href" in n ? n.href : undefined;
                return (
                  <Fragment key={n.key}>
                    {/* the pages after the Factory's own, Stats first, sit under a divider */}
                    {i === nav.length ? (
                      <>
                        {filterList}
                        <Separator className="mx-3 my-2 w-auto" />
                      </>
                    ) : null}
                    <Button
                      type="button"
                      variant="ghost"
                      onClick={() => act(n.key, href)}
                      // a touch starts the page loading before the tap ends (the menu's rows are buttons, so the router
                      // preloads on this intent here, as it does for links); Stats' reads are warmed beside it
                      onPointerDown={
                        href
                          ? () => {
                              preloadPage(router, href);
                              warmPage(href);
                            }
                          : undefined
                      }
                      aria-current={n.key === current ? "page" : undefined}
                      className={cn(
                        "h-[var(--phone-row)] w-full justify-start gap-3 rounded-xl px-3 text-[length:var(--phone-ui)] font-medium [&_svg]:size-[var(--phone-icon)]",
                        n.key === current && "bg-muted hover:bg-muted",
                      )}
                    >
                      {n.key === "tasks" ? (
                        <n.icon aria-hidden />
                      ) : (
                        <n.icon
                          weight={navWeight(n.key === current)}
                          aria-hidden
                        />
                      )}
                      {n.label}
                      {n.key === "inbox" && inbox ? (
                        <Badge
                          variant="count"
                          className="ml-auto bg-foreground text-background"
                        >
                          {inbox}
                        </Badge>
                      ) : null}
                    </Button>
                  </Fragment>
                );
              })}
            </nav>
            {more.length ? null : filterList}
          </div>
          <div className="flex items-center justify-between px-5 pt-3">
            <Button
              type="button"
              onClick={() => {
                onNew();
                close();
              }}
              className="h-[var(--phone-btn-lg)] rounded-full bg-foreground px-4 text-[length:var(--phone-ui)] font-medium text-background hover:bg-foreground/90"
            >
              <SquarePen strokeWidth={1.5} className="size-4" />
              Chat
            </Button>
            <div className="flex items-center gap-2">
              <RoundButton
                ref={statsTrigger}
                label="Stats"
                onClick={() => setStats(true)}
              >
                <ChartColumn strokeWidth={1.5} />
              </RoundButton>
              <RoundButton label="Settings" onClick={() => setSettings(true)}>
                <NAV_ICON.settings aria-hidden />
              </RoundButton>
            </div>
          </div>
        </DrawerContent>
      </Drawer>
      {settingsMounted ? (
        <Suspense fallback={null}>
          <SettingsDialog
            open={settings}
            onClose={() => setSettings(false)}
            onClosed={settingsClosed}
            onPickDesk={close}
          />
        </Suspense>
      ) : null}
      <PhoneListDrawer
        open={stats}
        onOpenChange={setStats}
        title="Stats"
        finalFocus={() => statsTrigger.current}
        padded
      >
        <Stats />
      </PhoneListDrawer>
    </>
  );
}

/** The row of chips that floats above a phone's input. */
export function PhoneChips({ children }: { children: ReactNode }) {
  return (
    <div className="pointer-events-none absolute inset-x-4 bottom-full z-10 flex justify-center gap-2 pb-2 md:hidden">
      {children}
    </div>
  );
}
import type { DrawerController } from "@ui-sdk/react/drawer";
