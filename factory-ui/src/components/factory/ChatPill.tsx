// The way back to the Front desk chat from every other page: a pill in the middle of the desktop toolbar, a round button
// in the phone's top bar. Both say whether Front desk is replying or has replied since the chat was last on screen.
import { useInfiniteQuery, useQueryClient } from "@tanstack/react-query";
import { useHotkey } from "@tanstack/react-hotkeys";
import { useLocation, useNavigate } from "@tanstack/react-router";
import { bindPersistentLayer } from "@ui-sdk/core";
import { MessageCircle } from "lucide-react";
import {
  cloneElement,
  type ReactElement,
  type RefObject,
  useEffect,
  useId,
  useSyncExternalStore,
} from "react";
import { useCurrentDesk } from "@/components/factory/DeskSelector";
import { RoundButton, RoundSlot } from "@/components/factory/FrontDeskPhone";
import { ShortcutTip } from "@/components/factory/ShortcutTip";
import { apiService } from "@/lib/api";
import { useDashboardScope } from "@/lib/dashboard-scope";
import {
  type ChatItem,
  type Conversation,
  conversationKey,
  desksKey,
  IDLE_POLL_MS,
  nextOffset,
} from "@/lib/front-desk";
import { inFactory } from "@/lib/kx-nav";
import { cn } from "@/lib/utils";
import { useDashboardRead } from "@/lib/dashboard-query";
import type { MainChat } from "./FrontDesk";

type ChatView = Pick<MainChat, "deskId">;

/** Main chat pages, newest first; the pill reads only the newest page. */
export function useConversationPages(deskId?: string, enabled = true) {
  const scope = useDashboardScope();
  const qc = useQueryClient();
  return useInfiniteQuery({
    queryKey: [...scope.key, ...conversationKey, deskId],
    queryFn: ({ pageParam, signal }) => {
      if (pageParam === 0)
        void qc.invalidateQueries({ queryKey: [...scope.key, ...desksKey] });
      return apiService.getFrontDeskConversation(pageParam, signal, deskId);
    },
    initialPageParam: 0,
    getNextPageParam: (last: Conversation) => nextOffset(last),
    // a page read ahead from the desk picker (DeskSelector's prefetchDesk) shows without a second read; the stream keeps
    // it current
    staleTime: IDLE_POLL_MS,
    enabled: scope.enabled && enabled,
    // no query retry: the dashboard's waits 30 s or more, so one failed read would show "Reconnecting" that long; the
    // chat's reconnect notice (useMainChat) reads again every two seconds instead
    retry: false,
    // kept on disk (its newest page), so a reload while the service restarts still shows the chat
    meta: { persist: true },
  });
}

// The newest reply this browser has shown on the chat, per desk: the service keeps no read mark for a desk's own
// viewer, so a reply after it is new.
const markKey = (desk: string) => `fd-chat-read:${desk}`;
const marks = new Set<() => void>();
// null until this browser has a mark for the desk
const readMark = (desk: string) => {
  try {
    const at = localStorage.getItem(markKey(desk));
    return at === null ? null : Number(at);
  } catch {
    return null;
  }
};
const writeMark = (desk: string, at: number) => {
  try {
    localStorage.setItem(markKey(desk), String(at));
  } catch {
    // a private window keeps no mark; nothing then shows as new
  }
  for (const l of marks) l();
};
const onMark = (l: () => void) => {
  marks.add(l);
  addEventListener("storage", l);
  return () => {
    marks.delete(l);
    removeEventListener("storage", l);
  };
};
const finishedReplies = (items: ChatItem[]) =>
  items.filter((it) => it.role === "front-desk" && !it.running && !it.quiet);
const newest = (items: ChatItem[]) =>
  Math.max(0, ...finishedReplies(items).map((it) => Date.parse(it.at) || 0));

/** While the chat is on screen, its replies are read. */
export function useChatRead(desk: string, items: ChatItem[], shown: boolean) {
  const latest = newest(items);
  useEffect(() => {
    const mark = readMark(desk);
    if (shown && (mark === null || latest > mark)) writeMark(desk, latest);
  }, [desk, latest, shown]);
}

/** What the way back says, or null on the chat itself and off the Factory pages. */
function useChatPill(conversation?: ChatView) {
  const path = useLocation({ select: (l) => l.pathname });
  // the Front desk page's own desk, with its fallback when the desks can't be read
  const { data: desks, desk } = useCurrentDesk();
  const shown = inFactory(path) && !!desk;
  const deskId = desks?.viewer.admin ? desk?.id : undefined;
  // On the Front desk page the pill reads the page's own chat query from the cache.
  const frontDesk = path === "/factory" || path === "/factory/";
  // the page fetches its query; the pill only reads it, so switching to the chat starts no read of its own
  const pages = useConversationPages(
    conversation ? conversation.deskId : deskId,
    false,
  );
  // off the chat, only the newest page, read when the page opens and when the tab comes back
  const newestPage = useDashboardRead(
    ["front-desk-newest-page", 1, deskId],
    (signal) => apiService.getFrontDeskConversation(0, signal, deskId),
    shown && !frontDesk,
  );
  const id = desk?.id ?? "";
  const mark = useSyncExternalStore(
    onMark,
    () => readMark(id),
    () => null,
  );
  const page = frontDesk ? pages.data?.pages[0] : newestPage.data;
  // a first visit starts with nothing new
  useEffect(() => {
    if (id && page && readMark(id) === null) writeMark(id, newest(page.items));
  }, [id, page]);
  if (!shown) return null;
  const replying = page ? page.running : desk.state === "working";
  // the newest page holds 20 messages, enough for what came while away
  const fresh =
    mark === null
      ? 0
      : finishedReplies(page?.items ?? []).filter(
          (it) => Date.parse(it.at) > mark,
        ).length;
  return { replying, fresh };
}

const pillLabel = (s: { replying: boolean; fresh: number }) =>
  s.replying
    ? "Replying…"
    : s.fresh
      ? `${s.fresh} new ${s.fresh === 1 ? "reply" : "replies"}`
      : "Chat";

export function dismissTopPopup() {
  document.dispatchEvent(
    new KeyboardEvent("keydown", {
      key: "Escape",
      bubbles: true,
      cancelable: true,
    }),
  );
}

export function keepChatLauncherAbovePopups(button: HTMLButtonElement | null) {
  const anchor = button?.parentElement;
  if (!anchor || !button?.showPopover) return;
  button.setAttribute("popover", "manual");
  const unbind = bindPersistentLayer(button);
  button.showPopover();
  if (CSS.supports("top", "anchor(top)")) return unbind;

  let previous: DOMRect | undefined;
  let frame: number;
  const position = () => {
    const rect = anchor.getBoundingClientRect();
    const { top, left, width, height } = rect;
    if (
      !previous ||
      top !== previous.top ||
      left !== previous.left ||
      width !== previous.width ||
      height !== previous.height
    ) {
      Object.assign(button.style, {
        top: `${top}px`,
        left: `${left}px`,
        width: `${width}px`,
        height: `${height}px`,
      });
      previous = rect;
    }
    frame = requestAnimationFrame(position);
  };
  position();
  return () => {
    cancelAnimationFrame(frame);
    unbind();
  };
}

/** The way to the chat off the Front desk page: always the Front desk page (on a computer ⌥S opens it beside the page
 * instead). */
function useGoToChat(onChat?: () => void) {
  const navigate = useNavigate();
  return () => {
    dismissTopPopup();
    if (onChat) onChat();
    else void navigate({ href: "/factory" });
  };
}

/** The desktop toolbar's pill, centred in its bar; ⌥C goes the same way. */
function DesktopChatPill({ className }: { className?: string }) {
  const s = useChatPill();
  const go = useGoToChat();
  const anchor = `--chat-${useId()}`;
  // the physical key, since Option+C types ç on a Mac; also from a text field, where nothing gets typed
  useHotkey("Alt+[KeyC]", go, {
    enabled: !!s,
    ignoreInputs: false,
    requireReset: true,
  });
  if (!s) return null;
  const button = (
    <button
      type="button"
      aria-label={`Back to chat${s.replying || s.fresh ? `: ${pillLabel(s)}` : ""}`}
      className="flex h-[var(--fd-card-btn)] items-center gap-[7px] whitespace-nowrap rounded-full bg-muted pl-[11px] pr-[13px] text-[length:var(--fd-text-sm)] font-medium text-foreground shadow-[inset_0_0_0_1px_var(--border)] hover:bg-accent"
    >
      {s.replying ? (
        <span className="size-[7px] rounded-full bg-green-500" />
      ) : s.fresh ? (
        <span className="size-[7px] rounded-full bg-orange-500" />
      ) : (
        <MessageCircle strokeWidth={1.5} className="size-[15px]" />
      )}
      {pillLabel(s)}
    </button>
  );
  return (
    <ShortcutTip
      label="Back to chat"
      keys={["⌥", "C"]}
      className={cn(
        "pointer-events-auto relative z-[60] hidden md:flex",
        className,
      )}
    >
      {chatAnchor(button, anchor, go)}
    </ShortcutTip>
  );
}

/** The phone top bar's way back, with a dot for a reply not yet read. */
export function PhoneChatButton({
  onChat,
  conversation,
}: {
  onChat?: () => void;
  conversation?: ChatView;
}) {
  const s = useChatPill(conversation);
  const desks = useCurrentDesk().data;
  const go = useGoToChat(onChat);
  const anchor = `--chat-${useId()}`;
  if (!s)
    // its place while the desks load
    return desks ? null : (
      <RoundSlot>
        <MessageCircle strokeWidth={1.5} />
      </RoundSlot>
    );
  const button = (
    <RoundButton
      label={`Back to chat${s.replying || s.fresh ? `: ${pillLabel(s)}` : ""}`}
      className="relative"
    >
      <MessageCircle strokeWidth={1.5} />
      {s.fresh && !s.replying ? (
        <span className="absolute right-0 top-0 size-[9px] rounded-full bg-orange-500" />
      ) : null}
    </RoundButton>
  );
  return chatAnchor(button, anchor, go, true);
}

function chatAnchor(
  button: ReactElement<Record<string, unknown>>,
  anchor: string,
  go: () => void,
  stretch = false,
) {
  return (
    <span
      className={cn("fd-chat-anchor", stretch && "self-stretch")}
      style={{ anchorName: anchor }}
    >
      {cloneElement(button, {
        "data-chat-spacer": "",
        "aria-hidden": true,
        disabled: true,
      })}
      {cloneElement(button, {
        "data-chat-launcher": "",
        onClick: go,
        ref: keepChatLauncherAbovePopups,
        style: { positionAnchor: anchor },
      })}
    </span>
  );
}

/** The pill on the Factory pages other than Front desk (Stats, PRs, Issues, Release): fixed in the middle of their
 * toolbar (PageBar), beside the ⌥S panel when it is open, above it and above an open dialog (z-[60]). */
export function FactoryChatPill() {
  const path = useLocation({ select: (l) => l.pathname });
  if (!inFactory(path) || path === "/factory" || path === "/factory/")
    return null;
  return (
    <DesktopChatPill className="fixed left-[calc(var(--fd-rail)+(100vw-var(--fd-rail)-var(--fd-chat-width,0px))/2)] top-[calc((var(--fd-titlebar)-var(--fd-card-btn))/2)] -translate-x-1/2" />
  );
}

/** Where the chat was scrolled to, per desk, so coming back from another page lands in the same place. */
const scrollKey = (desk: string) => `fd-chat-scroll:${desk}`;
export const forgetChatPlace = (desk: string) => {
  try {
    sessionStorage.removeItem(scrollKey(desk));
  } catch {
    // nothing kept
  }
};
export function useChatScrollPlace(
  desk: string,
  viewport: RefObject<HTMLElement | null>,
  shown: boolean,
  loaded: boolean,
) {
  // the first message at the top of the view and how far above it the view starts; none at the end, where the chat
  // already opens
  useEffect(() => {
    const v = viewport.current;
    if (!v || !shown || !loaded) return;
    let place: { id: string; dy: number } | null = null;
    try {
      place = JSON.parse(sessionStorage.getItem(scrollKey(desk)) || "null");
    } catch {
      // nothing kept
    }
    // the scroller goes to the end on its own as it mounts, a few frames in: the saved place is put back on every frame
    // for half a second, or until the reader scrolls, and nothing is saved until then
    let restoring = !!place;
    let frames = 0;
    let frame = 0;
    const stop = () => {
      restoring = false;
    };
    const restore = () => {
      const el =
        place &&
        (v.querySelector<HTMLElement>(
          `[data-message-id="${CSS.escape(place.id)}"]`,
        ) ??
          // a line now inside a closed run of the chat: the run's own line
          v.querySelector<HTMLElement>(
            `[data-run-ids~="${CSS.escape(place.id)}"]`,
          ));
      if (!restoring) return;
      if (el && place)
        v.scrollTop +=
          el.getBoundingClientRect().top -
          v.getBoundingClientRect().top -
          place.dy;
      if (frames++ < 30) frame = requestAnimationFrame(restore);
      else stop();
    };
    if (restoring) frame = requestAnimationFrame(restore);
    const input = ["wheel", "touchstart", "keydown", "pointerdown"] as const;
    for (const e of input) v.addEventListener(e, stop, { passive: true });
    const save = () => {
      if (restoring) return;
      let at = "";
      if (v.scrollHeight - v.scrollTop - v.clientHeight > 8) {
        const top = v.getBoundingClientRect().top;
        const first = [
          ...v.querySelectorAll<HTMLElement>("[data-message-id]"),
        ].find((el) => el.getBoundingClientRect().bottom > top);
        if (first)
          at = JSON.stringify({
            id: first.dataset.messageId,
            dy: first.getBoundingClientRect().top - top,
          });
      }
      try {
        sessionStorage.setItem(scrollKey(desk), at);
      } catch {
        // nothing kept: the chat opens at its end
      }
    };
    v.addEventListener("scroll", save, { passive: true });
    return () => {
      cancelAnimationFrame(frame);
      v.removeEventListener("scroll", save);
      for (const e of input) v.removeEventListener(e, stop);
    };
  }, [desk, viewport, shown, loaded]);
}
