// The main Front desk chat beside every other Factory page: ⌥S opens it in a right panel on a computer. On a phone or tablet the chat button goes to the Front desk page instead (ChatPill.tsx useGoToChat).
// The chat is the Front desk page's own (FrontDesk.tsx MainChatPanel), loaded only once it is first opened.
import { useHotkey } from "@tanstack/react-hotkeys";
import { useLocation } from "@tanstack/react-router";
import { MessageCircle, PanelRight } from "lucide-react";
import {
  type PointerEvent,
  type ReactNode,
  Suspense,
  useEffect,
  useRef,
  useSyncExternalStore,
} from "react";
import { lazyPart } from "@/lib/stale-deploy";
import { PanelTab } from "@/components/factory/DesktopShell";
import { useDrawers } from "@/components/factory/PhoneOverlay";
import { IconButton, PanelControlsContext } from "@/components/factory/Toolbar";
import {
  CHAT_PANEL_MIN,
  chatPanel,
  hasChatPanel,
  useChatPanel,
} from "@/lib/chat-panel";
import { useStaff } from "@/lib/staff";

const MainChatPanel = lazyPart(() =>
  import("@/components/factory/FrontDesk").then((m) => ({
    default: m.MainChatPanel,
  })),
);

/** The widest the panel goes: the page keeps at least half the window. */
const maxWidth = () => Math.max(CHAT_PANEL_MIN, window.innerWidth / 2);
const onResize = (cb: () => void) => {
  addEventListener("resize", cb);
  return () => removeEventListener("resize", cb);
};

function DesktopPanel() {
  const { width } = useChatPanel();
  const widest = useSyncExternalStore(onResize, maxWidth, () => width);
  const w = Math.min(width, widest);
  // the page frame stops short of the panel (globals.css, .fd-chat-panel)
  useEffect(() => {
    const root = document.documentElement.style;
    root.setProperty("--fd-chat-width", `${w}px`);
    return () => {
      root.removeProperty("--fd-chat-width");
    };
  }, [w]);
  // while dragging only a line moves (a transform, once a frame); the panel and the page take the width on release, so a
  // drag never lays the whole page out on every move
  const line = useRef<HTMLDivElement>(null);
  const stop = useRef<() => void>(undefined);
  useEffect(() => () => stop.current?.(), []);
  const drag = (e: PointerEvent<HTMLButtonElement>) => {
    const el = e.currentTarget;
    const guide = line.current;
    if (!guide) return;
    el.setPointerCapture(e.pointerId);
    let next = w;
    let moved = false;
    let frame = 0;
    guide.style.translate = "0px";
    guide.hidden = false;
    const move = (m: globalThis.PointerEvent) => {
      moved = true;
      next = Math.min(
        maxWidth(),
        Math.max(CHAT_PANEL_MIN, window.innerWidth - m.clientX),
      );
      frame ||= requestAnimationFrame(() => {
        frame = 0;
        guide.style.translate = `${w - next}px`;
      });
    };
    const end = () => {
      stop.current = undefined;
      cancelAnimationFrame(frame);
      guide.hidden = true;
      el.removeEventListener("pointermove", move);
      el.removeEventListener("pointerup", up);
      el.removeEventListener("pointercancel", up);
    };
    // a press without a move keeps the width the person chose, even where the window narrows it now
    const up = () => {
      end();
      if (moved) chatPanel.resize(Math.min(maxWidth(), next));
    };
    stop.current = end;
    el.addEventListener("pointermove", move);
    el.addEventListener("pointerup", up);
    el.addEventListener("pointercancel", up);
  };
  return (
    <aside
      aria-label="Front desk"
      style={{ width: w }}
      className="fd-chat-panel fd-desktop fd-panel fixed inset-y-0 right-0 z-40 flex flex-col bg-[var(--fd-chrome)] pb-[var(--fd-edge)] pl-2 pr-[var(--fd-edge)] text-foreground"
    >
      <button
        type="button"
        aria-label="Resize the Front desk panel"
        onPointerDown={drag}
        className="absolute bottom-[var(--fd-edge)] left-0 top-[var(--fd-titlebar)] w-2 cursor-col-resize"
      />
      <div
        ref={line}
        aria-hidden
        hidden
        className="pointer-events-none absolute inset-y-0 left-0 z-50 w-0.5 bg-primary"
      />
      <div className="flex h-[var(--fd-titlebar)] shrink-0 items-center gap-1">
        <PanelTab
          label="Front desk"
          icon={MessageCircle}
          keys={["⌥", "S"]}
          active
          onClick={chatPanel.show}
        />
        <span className="flex-1" />
        <IconButton label="Close right panel" onClick={chatPanel.close}>
          <PanelRight strokeWidth={1.5} />
        </IconButton>
      </div>
      <div className="relative flex min-h-0 flex-1 flex-col overflow-hidden rounded-[var(--fd-radius-frame)] bg-[var(--fd-content)]">
        <Suspense fallback={null}>
          <MainChatPanel shown />
        </Suspense>
      </div>
    </aside>
  );
}

/** Around every page: the panel and its controls on the Factory pages that have it, nothing elsewhere. */
export function ChatPanelHost({ children }: { children: ReactNode }) {
  const path = useLocation({ select: (l) => l.pathname });
  const staff = useStaff();
  const shown = !!staff && hasChatPanel(path);
  const touch = useDrawers();
  const { open } = useChatPanel();
  // the physical key, since Option+S types ß on a Mac; also from a text field, where nothing gets typed; once per press
  useHotkey("Alt+[KeyS]", chatPanel.toggleChat, {
    enabled: shown && !touch,
    ignoreInputs: false,
    requireReset: true,
  });
  return (
    <PanelControlsContext.Provider
      value={shown && !touch ? { open, openPanel: chatPanel.show } : null}
    >
      {children}
      {shown && !touch && open ? <DesktopPanel /> : null}
    </PanelControlsContext.Provider>
  );
}
