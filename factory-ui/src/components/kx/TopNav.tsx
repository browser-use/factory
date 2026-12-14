import { GearSix, SignOut } from "@phosphor-icons/react";
import { useIsFetching } from "@tanstack/react-query";
import { Gauge } from "lucide-react";
import { Link, useLocation, useNavigate } from "@tanstack/react-router";
import { Suspense, useEffect, useRef, useState } from "react";
import {
  PoolSummary,
  lowestLeft,
  usePools,
} from "@/components/factory/AIUsage";
import { SettingsDialog } from "@/components/factory/SettingsLazy";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { useWarmPage } from "@/lib/instant";
import { kxFonts } from "@/lib/kpi/fonts";
import { inFactory, navFor, STATS_NAV } from "@/lib/kx-nav";
import { navWeight } from "@/lib/nav-icons";
import { clearPersisted, fromDisk } from "@/lib/query-persist";
import { signOut, useStaff } from "@/lib/staff";
import { toggleMode } from "@/lib/appearance";
import { usePresence } from "@/lib/use-presence";
import { ConfirmHost } from "@/components/factory/ConfirmDialog";
import { AgentFace, useAgent } from "../factory/Agent";
import { ignoreKey } from "@/lib/keys";

/** The only navigation: page links, Factory sub-tabs on Factory pages, and the user menu. */
export default function TopNav() {
  const path = useLocation({ select: (l) => l.pathname });
  const staff = useStaff();
  const warmPage = useWarmPage();
  // pages load when the pointer rests on their link (the router's intent preload, and warmPage below), never all at
  // once when a page opens: on a phone that fetched every other page's code and reads (2.8 MB) during the chat's own
  // load, as Safari has no idle callback (ios-safari-perf)
  if (path.startsWith("/auth")) return null;
  const rail = inFactory(path);
  return (
    <nav
      className={`kx kx-nav ${kxFonts}`}
      aria-label="Main"
      data-factory={rail || undefined}
    >
      <ConfirmHost>
        <div className="in">
          <div
            className="links"
            // once one icon has named itself, the next names itself at once, until the pointer leaves the icons
            onTransitionEnd={(e) => {
              const t = e.target as HTMLElement;
              // a label shown by hover, not by keyboard focus
              if (
                e.propertyName === "opacity" &&
                t.classList.contains("lbl") &&
                t.parentElement?.matches(":hover") &&
                getComputedStyle(t).opacity === "1"
              )
                e.currentTarget.dataset.warm = "";
            }}
            onPointerLeave={(e) => {
              delete e.currentTarget.dataset.warm;
            }}
          >
            {rail
              ? navFor(staff?.gateAdmin).map((n) => {
                  return (
                    // the router preloads the page on intent (router.tsx) and marks the link current (aria-current)
                    // as soon as the move starts; Stats' reads are warmed here
                    <Link
                      key={`f${n.href}`}
                      to={n.href}
                      activeOptions={{
                        exact: n.href === HOME,
                        includeSearch: false,
                      }}
                      aria-label={n.name}
                      onPointerEnter={() => warmPage(n.href)}
                      onFocus={() => warmPage(n.href)}
                      // Stats, the user’s own page, sits under a divider
                      className={
                        n.href === STATS_NAV.href ? "rail-sep" : undefined
                      }
                    >
                      {({ isActive }) => (
                        <>
                          {n.href === HOME ? (
                            <RailAgent />
                          ) : (
                            <n.icon
                              className="ico"
                              weight={navWeight(isActive)}
                              aria-hidden
                            />
                          )}
                          <span className="lbl" aria-hidden>
                            {n.name}
                          </span>
                        </>
                      )}
                    </Link>
                  );
                })
              : null}
          </div>
          <HomeKey />
          <Updating />
          {rail && staff?.gateAdmin ? <UsageButton /> : null}
          <ThemeKey />
          {rail && staff?.email ? <SettingsButton /> : null}
          <UserMenu />
        </div>
      </ConfirmHost>
    </nav>
  );
}

const HOME = "/factory";

/** The rail's Front desk link shows this person's agent instead of a house, its eyes moving; while the desk's own face
 * is on screen (the list's Front desk row, the empty chat) it holds still, so only one face moves (globals.css). */
export function RailAgent() {
  const [agent] = useAgent(useStaff()?.email);
  return (
    <AgentFace kind={agent} size={32} live decorative className="rail-agent" />
  );
}

/** Shown only while a page refetches data restored from IndexedDB; fresh seeds and interval polls never light it. */
function Updating() {
  const n = useIsFetching({
    predicate: (q) => fromDisk.has(q) && q.getObserversCount() > 0,
  });
  return n ? (
    <span className="upd" role="status">
      updating
    </span>
  ) : null;
}

/** u jumps to the Front desk from any page. */
function HomeKey() {
  const home = "/factory";
  const navigate = useNavigate();
  const path = useLocation({ select: (l) => l.pathname });
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "u" || path === home || ignoreKey(e) || e.defaultPrevented)
        return;
      if ((e.target as HTMLElement)?.isContentEditable) return;
      e.preventDefault();
      void navigate({ to: home });
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [navigate, path, home]);
  return null;
}

/** the user’s AI usage at a glance, beside the theme switch: the Settings pool cards in a popover. The gauge turns amber
 * under 40% left and red under 15%, by the lowest window; an old or failed read stays uncoloured. */
function UsageButton() {
  // controlled, so opening it re-renders here and checks the usage's age again
  const [open, setOpen] = useState(false);
  const { pools, stale, empty } = usePools(open);
  const low = stale === null ? lowestLeft(pools) : null;
  const tone =
    low === null
      ? undefined
      : low < 15
        ? "red"
        : low < 40
          ? "amber"
          : undefined;
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        className="thm usage"
        data-tone={tone}
        aria-label={
          low === null
            ? "AI usage"
            : `AI usage: ${Math.round(low)}% left at the lowest`
        }
        title="AI usage"
      >
        <Gauge size={15} aria-hidden />
      </PopoverTrigger>
      <PopoverContent
        side="right"
        align="end"
        sideOffset={10}
        className="w-64 p-3"
      >
        <PoolSummary pools={pools} stale={stale} empty={empty} />
      </PopoverContent>
    </Popover>
  );
}

/** Settings at the foot of the Factory rail, above the account menu; closing Settings puts focus back on it. */
export function SettingsButton() {
  const [open, setOpen] = useState(false);
  const [mounted, closed] = usePresence(open);
  const button = useRef<HTMLButtonElement>(null);
  const close = () => {
    setOpen(false);
    // the dialog has no Radix trigger to return focus to, so return it after the dialog unmounts
    setTimeout(() => button.current?.focus());
  };
  return (
    <>
      <button
        ref={button}
        type="button"
        className="thm"
        aria-label="Settings"
        title="Settings"
        aria-haspopup="dialog"
        onClick={() => setOpen(true)}
      >
        <GearSix size={17} aria-hidden />
      </button>
      {mounted ? (
        <Suspense fallback={null}>
          <SettingsDialog open={open} onClose={close} onClosed={closed} />
        </Suspense>
      ) : null}
    </>
  );
}

/** The T key swaps paper and dark; the choice itself lives in Settings › Appearance (task factory-appearance). */
function ThemeKey() {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "t" || ignoreKey(e) || e.defaultPrevented) return;
      if ((e.target as HTMLElement)?.isContentEditable) return;
      e.preventDefault();
      toggleMode();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);
  return null;
}

/** The account menu: who is signed in, and Sign out. Settings has its own rail button. */
export function UserMenu({ initialOpen = false }: { initialOpen?: boolean }) {
  const email = useStaff()?.email;
  const [open, setOpen] = useState(initialOpen);
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    const close = (e: Event) => {
      if (
        e instanceof KeyboardEvent
          ? e.key === "Escape"
          : !box.current?.contains(e.target as Node)
      )
        setOpen(false);
    };
    document.addEventListener("pointerdown", close);
    document.addEventListener("keydown", close);
    return () => {
      document.removeEventListener("pointerdown", close);
      document.removeEventListener("keydown", close);
    };
  }, [open]);
  return (
    <div className="um" ref={box}>
      <button
        type="button"
        aria-haspopup="menu"
        aria-label="Account menu"
        aria-expanded={open}
        title={email ?? undefined}
        onClick={() => setOpen((o) => !o)}
      >
        <span className="nm">{email?.split("@")[0] ?? "Account"}</span>
        <span className="ini" aria-hidden>
          {(email ?? "?")[0].toUpperCase()}
        </span>
      </button>
      {open ? (
        <div className="menu" role="menu">
          {email ? <div className="who">{email}</div> : null}
          <hr />
          <button
            type="button"
            role="menuitem"
            onClick={() => void clearPersisted().finally(() => signOut())}
          >
            <SignOut aria-hidden />
            Sign out
          </button>
        </div>
      ) : null}
    </div>
  );
}
