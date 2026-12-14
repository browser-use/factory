import { WIDE } from "@/lib/phone-media";
// The desktop page frame's toolbar parts: the icon button, back and forward, the actions on the right that every Factory
// page shares, and the bar of every Factory page that has no chat title bar of its own. The frame itself (thin right and
// bottom edges, the rounded content panel) is in globals.css.
import { useHotkey } from "@tanstack/react-hotkeys";
import { useCanGoBack, useNavigate, useRouter } from "@tanstack/react-router";
import {
  ArrowLeft,
  ArrowRight,
  ChartColumn,
  Copy,
  Ellipsis,
  PanelRight,
  SquarePlus,
} from "lucide-react";
import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useState,
  useSyncExternalStore,
} from "react";
import { createPortal } from "react-dom";
import {
  ApprovalsButton,
  useWaitingOnYou,
} from "@/components/factory/Approvals";
import { ExplainersButton } from "@/components/factory/Explainers";
import { DesktopAlerts } from "@/components/factory/FrontDeskAlerts";
import { IconButton } from "@/components/factory/IconButton";
import {
  DesktopBell,
  type OpenNotification,
  useNotificationToasts,
} from "@/components/factory/Notifications";
import { ShortcutTip } from "@/components/factory/ShortcutTip";
import { Stats } from "@/components/factory/TokenMeter";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "@/components/ui/dialog";
import { Toaster } from "@/components/ui/sonner";
import {
  Menu,
  MenuContent,
  MenuItem,
  MenuSeparator,
  MenuTrigger,
} from "@/components/ui/menu";
import { useMedia } from "@/lib/use-media";
import { cn } from "@/lib/utils";
import { instantly } from "@/lib/keyboard-instant";

export { IconButton };

// TanStack's history has canGoBack but no canGoForward; the browser's Navigation API answers where it exists
type Nav = EventTarget & { canGoForward: boolean };
const nav = () => (globalThis as { navigation?: Nav }).navigation;
const onNavChange = (cb: () => void) => {
  nav()?.addEventListener("currententrychange", cb);
  return () => nav()?.removeEventListener("currententrychange", cb);
};
const noChange = () => () => {};

/** Back and forward through the page's history. ⌘[ and ⌘] are the browser's own keys in a tab; the installed app,
 * which has no browser buttons, binds them here. */
export function NavArrows() {
  const { history } = useRouter();
  const canGoBack = useCanGoBack();
  const canGoForward = useSyncExternalStore(
    onNavChange,
    () => nav()?.canGoForward ?? true,
    () => false,
  );
  const installed = useSyncExternalStore(
    noChange,
    () => matchMedia("(display-mode: standalone)").matches,
    () => false,
  );
  useHotkey("Mod+[BracketLeft]", () => history.back(), { enabled: installed });
  useHotkey("Mod+[BracketRight]", () => history.forward(), {
    enabled: installed,
  });
  return (
    <div className="-ml-2 mr-2 flex items-center">
      <ShortcutTip label="Back" keys={["⌘", "["]}>
        <IconButton
          label="Back"
          disabled={!canGoBack}
          onClick={() => history.back()}
        >
          <ArrowLeft strokeWidth={1.5} />
        </IconButton>
      </ShortcutTip>
      <ShortcutTip label="Forward" keys={["⌘", "]"]}>
        <IconButton
          label="Forward"
          disabled={!canGoForward}
          onClick={() => history.forward()}
        >
          <ArrowRight strokeWidth={1.5} />
        </IconButton>
      </ShortcutTip>
    </div>
  );
}

/** What the right panel offers the toolbar on a page other than the chat, from the panel host that wraps it. */
export type PanelControls = {
  open: boolean;
  openPanel: () => void;
  newSideChat?: () => void;
};
export const PanelControlsContext = createContext<PanelControls | null>(null);
export const usePanelControls = () => useContext(PanelControlsContext);

export function PageActions({
  meter,
  approvals,
  onOpenNotification,
  onSideChat,
  panelOpen,
  onOpenPanel,
  panelTip,
}: {
  /** The token meter, before the approvals, where the person's layout has it. */
  meter?: ReactNode;
  approvals: ReactNode;
  onOpenNotification: OpenNotification;
  onSideChat?: () => void;
  panelOpen: boolean;
  onOpenPanel?: () => void;
  /** The right panel button's tooltip, where it has one. */
  panelTip?: { label: string; keys: string[] };
}) {
  const copyLink = useCallback(() => {
    void navigator.clipboard.writeText(location.href);
  }, []);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const editing = (e.target as HTMLElement | null)?.closest?.(
        "input, textarea, [contenteditable], [role=dialog]",
      );
      if (!e.altKey || !e.metaKey || editing) return;
      if (e.code === "KeyS" && onSideChat) {
        e.preventDefault();
        onSideChat();
      } else if (e.code === "KeyL") {
        e.preventDefault();
        copyLink();
      }
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [copyLink, onSideChat]);
  const [statsOpen, setStatsOpen] = useState(false);
  const panelButton = (
    <IconButton
      label={panelTip?.label ?? "Open right panel"}
      onClick={onOpenPanel}
    >
      <PanelRight strokeWidth={1.5} />
    </IconButton>
  );
  return (
    <div
      className={cn(
        "fd-actions flex items-center justify-end gap-0.5",
        meter && "min-w-0",
      )}
    >
      {meter ? (
        // one line high: what doesn't fit wraps out of sight, the last part first (even the first, after the empty span),
        // and only the meter gives way, never the buttons; a part out of sight shows, below the bar, while the keyboard is on it
        <div className="relative z-10 flex h-8 min-w-0 shrink-[9999] flex-wrap justify-end overflow-clip has-[:focus-visible]:overflow-visible">
          <span className="h-8" />
          {meter}
        </div>
      ) : null}
      {approvals}
      <DesktopAlerts onOpen={onOpenNotification} />
      <DesktopBell onOpen={onOpenNotification} />
      <Menu>
        <MenuTrigger
          render={
            <IconButton
              label="Page menu"
              className="data-open:bg-accent data-open:text-foreground"
            />
          }
        >
          <Ellipsis strokeWidth={1.5} />
        </MenuTrigger>
        <MenuContent align="end" className="fd-menu w-[244px]">
          {onSideChat ? (
            <>
              <MenuItem className="fd-menu-row" onSelect={onSideChat}>
                <SquarePlus strokeWidth={1.5} /> New side chat
                <span className="ml-auto pl-6 text-[length:var(--fd-text-xs)] text-muted-foreground">
                  ⌥⌘S
                </span>
              </MenuItem>
              <MenuSeparator />
            </>
          ) : null}
          <MenuItem className="fd-menu-row" onSelect={copyLink}>
            <Copy strokeWidth={1.5} /> Copy link
            <span className="ml-auto pl-6 text-[length:var(--fd-text-xs)] text-muted-foreground">
              ⌥⌘L
            </span>
          </MenuItem>
          <MenuSeparator />
          <MenuItem className="fd-menu-row" onSelect={() => setStatsOpen(true)}>
            <ChartColumn strokeWidth={1.5} /> Stats
          </MenuItem>
        </MenuContent>
      </Menu>
      <Dialog open={statsOpen} onOpenChange={setStatsOpen}>
        <DialogContent className="max-h-[85dvh] w-[28rem] overflow-y-auto overscroll-contain text-[length:var(--fd-text-sm)]">
          <DialogTitle>Stats</DialogTitle>
          <DialogDescription className="sr-only">
            Impact score, messages and output tokens
          </DialogDescription>
          <Stats />
        </DialogContent>
      </Dialog>
      {panelOpen || !onOpenPanel ? null : panelTip ? (
        <ShortcutTip label={panelTip.label} keys={panelTip.keys}>
          {panelButton}
        </ShortcutTip>
      ) : (
        panelButton
      )}
    </div>
  );
}

/** Toasts on a desktop page other than the chat, as on the chat page: a new notification, and Undo or a failure after an
 * answer in the Approvals window. A phone has its own (PhoneChrome). */
function DesktopToasts({ onOpen }: { onOpen: OpenNotification }) {
  useNotificationToasts(onOpen);
  // in the body, not the fixed bar, whose stacking order would put an open Approvals window over them
  return createPortal(
    <Toaster
      position="top-center"
      offset={{ top: 56 }}
      // an open dialog turns pointer events off outside it; a toast stays pressable, for Undo
      toastOptions={{ style: { pointerEvents: "auto" } }}
    />,
    document.body,
  );
}

/** The chat page's actions on any other Factory page: Approvals (⌥A, as on the chat page) opens the cards on the chat
 * page, where they show beside the chat; a notification opens its link, and the right panel comes from the page's
 * panel host. */
function OffChatActions() {
  const navigate = useNavigate();
  const waiting = useWaitingOnYou();
  // in the server's page already, so the toolbar doesn't move when the page wakes; a phone hides it (globals.css)
  const wide = useMedia(WIDE, true);
  // the toasts go into the body, which the server has none of
  const awake = useMedia(WIDE);
  const panel = usePanelControls();
  const review = () => void navigate({ href: "/factory?approvals" });
  useHotkey("Alt+[KeyA]", () => instantly(review), {
    enabled: wide,
    ignoreInputs: false,
  });
  if (!wide) return null;
  return (
    <>
      <PageActions
        approvals={
          <>
            <ApprovalsButton count={waiting.length} onOpen={review} />
            <ExplainersButton />
          </>
        }
        onOpenNotification={(url) => void navigate({ href: url })}
        onSideChat={panel?.newSideChat}
        panelOpen={panel?.open ?? false}
        onOpenPanel={panel?.openPanel}
        panelTip={{ label: "Front desk chat", keys: ["⌥", "S"] }}
      />
      {awake ? (
        <DesktopToasts onOpen={(url) => void navigate({ href: url })} />
      ) : null}
    </>
  );
}

/** The desktop toolbar of a Factory page other than the chat: back and forward, the title, the page's own tools and the
 * actions every Factory page shares. A phone names the page in its own bar. */
export function PageBar({
  title,
  sub,
  children,
}: {
  title: string;
  sub?: ReactNode;
  children?: ReactNode;
}) {
  return (
    <header className="top fd-bar @container/titlebar">
      <span className="fd-arrows">
        <NavArrows />
      </span>
      <h1>
        {title}
        {sub ? <small>{sub}</small> : null}
      </h1>
      <div className="fd-bar-end">
        {children}
        <OffChatActions />
      </div>
    </header>
  );
}
