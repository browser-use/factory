import { type QueryClient, useQueryClient } from "@tanstack/react-query";
import {
  type PointerEvent,
  useEffect,
  useRef,
  useSyncExternalStore,
} from "react";
import { Badge } from "@/components/ui/badge";
import { MenuCheckboxItem, MenuContent } from "@/components/ui/menu";
import { apiService } from "@/lib/api";
import { useDashboardScope } from "@/lib/dashboard-scope";
import {
  type Desk,
  type FrontDeskViewer,
  conversationKey,
  deskLabel,
  desksKey,
  nextOffset,
  senderName,
} from "@/lib/front-desk";
import { cn } from "@/lib/utils";
import { createListeners } from "@/lib/listeners";
import { useDashboardRead, useReadOnOpen } from "@/lib/dashboard-query";
import { useStaff } from "@/lib/staff";

// The desk picked in the top bar; the page below reads it, so the two never keep separate copies. A pick among a
// person's own desks is kept in the browser, so the page opens on it again.
const PICK_KEY = "front-desk-desk";
let picked: string | undefined;
try {
  picked = localStorage.getItem(PICK_KEY) ?? undefined;
} catch {
  // the server and a locked-down browser have no localStorage
}
const { subscribe, emit } = createListeners();
export const pickDesk = (id: string, remember = false) => {
  picked = id;
  try {
    if (remember) localStorage.setItem(PICK_KEY, id);
  } catch {
    // the pick still holds until the page reloads
  }
  emit();
};
export const usePickedDesk = () =>
  useSyncExternalStore(
    subscribe,
    () => picked,
    () => undefined,
  );

/** A desk's state as a dot: green while it works; `small` in menus, where it is also read aloud. */
export function DeskDot({ state, small }: { state: string; small?: boolean }) {
  return (
    <span
      {...(small
        ? { role: "img", "aria-label": state }
        : { "aria-hidden": true })}
      className={cn(
        "shrink-0 rounded-full",
        small ? "size-1.5" : "size-2",
        state === "working" ? "bg-green-500" : "bg-muted-foreground/50",
      )}
    />
  );
}

/** The viewer and the desk they picked; when the desks can't be read, the viewer's own desk. */
export function useCurrentDesk() {
  const query = useFrontDeskDesks();
  const selected = usePickedDesk();
  const staff = useStaff();
  const login = staff?.email.toLowerCase().trim();
  const fallback = login
    ? {
        viewer: { login, admin: false },
        desks: [
          {
            id: senderName(login),
            name: senderName(login),
            unread: 0,
            state: "idle" as const,
          },
        ],
      }
    : undefined;
  // a failed read that is still retrying opens the own desk too, rather than nothing for minutes
  const data =
    query.data ??
    (query.isError || query.failureCount > 0 ? fallback : undefined);
  return {
    query,
    data,
    desk: data
      ? resolveDesks(data.viewer, data.desks, selected).desk
      : undefined,
  };
}

/** The viewer's own desk first, the desks they own (their own, then its loop desks), and the desk on screen: an
 * admin's pick among every desk, anyone else's among their own. */
export function resolveDesks(
  viewer: FrontDeskViewer,
  desks: Desk[],
  pick: string | undefined,
) {
  const own =
    desks.find(
      (d) => d.name.toLowerCase() === senderName(viewer.login).toLowerCase(),
    ) ?? desks[0];
  const mine = own
    ? [own, ...desks.filter((d) => d.id !== own.id && d.owner === own.id)]
    : [];
  const desk = (viewer.admin ? desks : mine).find((d) => d.id === pick) ?? own;
  const ordered = own ? [own, ...desks.filter((d) => d.id !== own.id)] : desks;
  return { desk, ordered, mine };
}

// kept on disk, so a reload while the service restarts opens the desk that was on screen with its saved chat
export const useFrontDeskDesks = () =>
  useDashboardRead(
    desksKey,
    (signal) => apiService.getFrontDeskDesks(signal),
    true,
    {
      meta: { persist: true },
    },
  );

// A desk in the picker is read ahead once the pointer or focus rests on it this long, so passing over it reads nothing.
const HOVER_MS = 150;
// On a phone or tablet nothing hovers: the first few desks are read ahead as the picker opens.
const TOUCH_DESKS = 3;

/** Reads a desk's newest chat page into the cache the chat reads (ChatPill's useConversationPages), so a switch to it
 * shows it at once. A desk already in the cache shows at once anyway and its chat refreshes it, so it is not read; nor
 * is one being read. */
export const prefetchDesk = (
  qc: QueryClient,
  scopeKey: readonly unknown[],
  desk: string,
) => {
  const queryKey = [...scopeKey, ...conversationKey, desk];
  if (qc.getQueryData(queryKey) !== undefined) return;
  return qc.prefetchInfiniteQuery({
    queryKey,
    queryFn: ({ pageParam, signal }) =>
      apiService.getFrontDeskConversation(pageParam, signal, desk),
    initialPageParam: 0,
    getNextPageParam: nextOffset,
  });
};

/** The desks read as the picker opens on a device without hover: the first few after the one on screen. */
export const touchDesks = (desks: Desk[], selected: string) =>
  desks.filter((d) => d.id !== selected).slice(0, TOUCH_DESKS);

/** Reads desks ahead in an open picker; call it from a component inside the menu's content, which mounts as the picker
 * opens and unmounts as it closes. On a device without hover it reads the first few desks at once; the handlers it
 * returns for a desk's row read that desk once the pointer or focus rests on it. */
export function useDeskPrefetch(desks: Desk[], selected: string) {
  useReadOnOpen(desksKey, true); // the rows mount as the picker opens: their unread counts and states are read again
  const scope = useDashboardScope();
  const qc = useQueryClient();
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const prefetch = (desk: string) => {
    if (scope.enabled && desk !== selected)
      void prefetchDesk(qc, scope.key, desk);
  };
  // eslint-disable-next-line react-hooks/exhaustive-deps -- once per opening
  useEffect(() => {
    if (!matchMedia("(hover: hover)").matches)
      for (const d of touchDesks(desks, selected)) prefetch(d.id);
    return () => clearTimeout(timer.current);
  }, []);
  const cancel = () => clearTimeout(timer.current);
  const rest = (desk: string) => {
    cancel();
    timer.current = setTimeout(() => prefetch(desk), HOVER_MS);
  };
  return (desk: string) => ({
    onPointerEnter: (e: PointerEvent) =>
      e.pointerType === "mouse" && rest(desk),
    onPointerLeave: cancel,
    onFocus: () => rest(desk),
    onBlur: cancel,
  });
}

/** The desk list under the Front desk title; only an admin gets it. */
export function DeskPickerItems({
  desks,
  selected,
  viewer,
  onSelect,
}: {
  desks: Desk[];
  selected: Desk;
  /** The viewer's login: their own loop desks go without the owner hint. */
  viewer: string;
  onSelect: (id: string) => void;
}) {
  return (
    <MenuContent align="start" side="bottom" className="fd-menu w-72">
      <DeskPickerRows
        desks={desks}
        selected={selected}
        viewer={viewer}
        onSelect={onSelect}
      />
    </MenuContent>
  );
}

/** The picker's rows, mounted only while it is open. */
function DeskPickerRows({
  desks,
  selected,
  viewer,
  onSelect,
}: {
  desks: Desk[];
  selected: Desk;
  viewer: string;
  onSelect: (id: string) => void;
}) {
  const ahead = useDeskPrefetch(desks, selected.id);
  return (
    <>
      {desks.map((desk) => {
        const { name, owner } = deskLabel(desk, viewer);
        return (
          <MenuCheckboxItem
            key={desk.id}
            value={desk.id}
            {...ahead(desk.id)}
            checked={desk.id === selected.id}
            closeOnSelect
            onCheckedChange={() => onSelect(desk.id)}
            className="gap-2 py-2.5"
          >
            <span className="min-w-0 flex-1 truncate">
              {name}
              {owner ? (
                <span className="ml-1.5 text-xs text-muted-foreground">
                  ({owner})
                </span>
              ) : null}
            </span>
            {desk.unread > 0 ? (
              <Badge variant="count">{desk.unread}</Badge>
            ) : null}
          </MenuCheckboxItem>
        );
      })}
    </>
  );
}
