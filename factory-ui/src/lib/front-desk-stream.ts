import { liveHeard } from "@/lib/live-health";
import { finished } from "@/components/factory/TaskFilter";
import { checkGateSession } from "@/lib/gate-session";
import {
  type InfiniteData,
  onlineManager,
  type QueryClient,
  replaceEqualDeep,
  useQueryClient,
} from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { factoryFileUrl } from "./factory-auth";
import { useDashboardScope } from "./dashboard-query";
import {
  approvalsKey,
  cardChatKey,
  cardHistoryKey,
  type Conversation,
  type FrontDeskTasks,
  type Step,
  type Task,
  PAGE_SIZE,
  conversationKey,
  finishOpenTask,
  mergeTask,
  deskParams,
  normalizeConversation,
  normalizeTasks,
  oneTaskKey,
  openTasksKey,
  tasksKey,
} from "./front-desk";

const STREAM = "/admin/factory/front-desk/live/stream";
const CHAT_STREAM = "/admin/factory/front-desk/conversation/stream";
const SIDE_CHAT = "/admin/factory/front-desk/side-chat";
const RETRY_MS = 5_000;
/** The service sends a heartbeat event every 10 s on a quiet stream; one silent this long has died without the browser
 * noticing (a proxy that kept the connection, a phone that slept) and is opened again. */
export const SILENT_MS = 30_000;

const TAB_KEY = "front-desk-tab";
const TAB_ID = /^[A-Za-z0-9_-]{8,64}$/;
/** The id this page took over the stored one: after a duplicated tab replaced its streams, or with no sessionStorage. */
let pageTab: string | undefined;
/** Opens again every stream this page follows, under its current id. */
const reopeners = new Set<() => void>();
/**
 * This tab's id, kept in sessionStorage so a reload sends the same one. The proxies in front of the service keep a
 * stream open for minutes after its page went away, so the service ends a tab's older stream when the tab opens the
 * same one again (tab_streams.go); without it rapid reloads piled up streams until every read got 429 (factory-429).
 * It is a random name the service keys streams by, not a secret.
 */
function tabId(): string {
  if (pageTab) return pageTab;
  try {
    const id = sessionStorage.getItem(TAB_KEY);
    if (id && TAB_ID.test(id)) return id;
  } catch {}
  return newTabId();
}
/** A new id, stored for the next reload; one sessionStorage refuses stays this page's. */
function newTabId(): string {
  const id = crypto.randomUUID();
  try {
    sessionStorage.setItem(TAB_KEY, id);
  } catch {
    pageTab = id;
  }
  return id;
}
/**
 * Another page with this tab's id opened the same stream (a duplicated tab copies sessionStorage): this page takes a
 * new id, once, and opens all its streams again under it, so the two pages stop replacing each other and its next
 * reload replaces every one of them.
 */
function replacedUnder(tab: string) {
  if (tab === tabId()) pageTab = newTabId();
  for (const reopen of reopeners) reopen();
}

/**
 * Opens an event stream and keeps it open: the browser reconnects a dropped one by itself, one the server refused is
 * reopened after a pause, and one silent for SILENT_MS is reopened, once the service has shown it sends heartbeats (an
 * older one does not, and its quiet streams are healthy). `onOpen` runs on every open, for what changed while
 * no stream was open. A page's own streams (`tabbed`: the live and chat streams, one of each per page) carry this tab's
 * id, so the service ends the stream a reload replaces; a side chat's, one per reply, does not. Returns the function
 * that closes it for good.
 */
function follow(
  url: string,
  on: Record<string, (e: Event) => void>,
  onOpen?: () => void,
  tabbed = true,
  /** Each error: the stream dropped, and the browser or this function is opening it again. */
  onError?: () => void,
  /** Each time the stream is heard: it opened, or sent an event or a heartbeat. */
  onHeard?: () => void,
) {
  url = factoryFileUrl(url);
  let source: EventSource | undefined;
  let retry: ReturnType<typeof setTimeout> | undefined;
  let heard = 0;
  let beats = false;
  const open = () => {
    clearTimeout(retry);
    source?.close();
    heard = Date.now();
    const tab = tabbed ? tabId() : ""; // this stream's id, which its own replaced notice names
    const s = new EventSource(
      tabbed
        ? `${url}${url.includes("?") ? "&" : "?"}tab=${encodeURIComponent(tab)}`
        : url,
    );
    source = s;
    s.onopen = () => {
      heard = Date.now();
      onHeard?.();
      onOpen?.();
    };
    const all: Record<string, (e: Event) => void> = {
      ...on,
      heartbeat() {
        beats = true;
      },
      replaced() {
        replacedUnder(tab);
      },
    };
    for (const [name, fn] of Object.entries(all)) {
      s.addEventListener(name, (e) => {
        heard = Date.now();
        onHeard?.();
        fn(e);
      });
    }
    s.onerror = () => {
      checkGateSession(); // a stream can't see its status: a session that ended opens sign-in
      onError?.();
      if (s.readyState === EventSource.CLOSED)
        retry = setTimeout(open, RETRY_MS);
    };
  };
  // a timer in a sleeping tab fires late, so it compares times instead of counting on its own schedule
  const watch = setInterval(() => {
    if (beats && Date.now() - heard > SILENT_MS) {
      onError?.(); // a silent stream dropped too: the reconnect notice counts it until the new one opens
      open();
    }
  }, SILENT_MS / 3);
  if (tabbed) reopeners.add(open);
  // back online: open at once rather than at the browser's or this function's next try, up to RETRY_MS later
  const back = onlineManager.subscribe((online) => {
    if (online) open();
  });
  // restored by Back or Forward: its streams were cut while the page was stored, so open them now (onOpen rereads)
  const restored = (e: PageTransitionEvent) => {
    if (e.persisted) open();
  };
  addEventListener("pageshow", restored);
  open();
  return () => {
    back();
    removeEventListener("pageshow", restored);
    reopeners.delete(open);
    clearInterval(watch);
    clearTimeout(retry);
    source?.close();
  };
}

/** A side chat's reply so far; every event is the whole of it. */
export type SideReply = {
  running: boolean;
  failed: boolean;
  text: string;
  steps: Step[];
};

/** Follows one reply until it finishes. Returns the function that stops following. */
export function followSideChat(
  chat: string,
  deskId: string | undefined,
  onReply: (reply: SideReply) => void,
) {
  const stop = follow(
    `${SIDE_CHAT}/${chat}/stream?${deskParams(deskId)}`,
    {
      reply: (e) => {
        const reply = parse<SideReply>(e);
        if (!reply) return;
        if (!reply.running) stop();
        onReply(reply);
      },
    },
    undefined,
    false,
  );
  return stop;
}

/** Reads a list again. A first read still on its way may hold what it read before the change, and an invalidation (or a
 * refetch) of a read with no answer yet reuses it: that read is cancelled and starts again. */
function readAgain(
  qc: QueryClient,
  queryKey: readonly unknown[],
  exact: boolean,
) {
  const state = qc.getQueryState(queryKey);
  const again = () => qc.invalidateQueries({ queryKey, exact });
  if (state?.fetchStatus === "fetching" && state.data === undefined)
    void qc.cancelQueries({ queryKey, exact: true }).then(again);
  else void again();
}

/** The cards read again after a change. A first read still on its way lands first, so the cards draw from it at once, and
 * then they are read again, as it may predate the change (web-desk-light: cancelling it cost every open a read now that
 * the page no longer carries its cards). */
function rereadCardsList(qc: QueryClient, queryKey: readonly unknown[]) {
  const again = () => void qc.invalidateQueries({ queryKey, exact: false });
  const first = qc.getQueryCache().find({ queryKey, exact: true });
  if (
    first?.state.fetchStatus === "fetching" &&
    first.state.data === undefined &&
    first.promise
  )
    void first.promise.then(again, again);
  else again();
}

function rereadCards(qc: QueryClient, scope: readonly unknown[], chat = false) {
  rereadCardsList(qc, [...scope, ...approvalsKey]);
  void qc.invalidateQueries({ queryKey: [...scope, ...cardChatKey] });
  if (chat) return;
  void qc.invalidateQueries({ queryKey: [...scope, ...cardHistoryKey] });
}

/**
 * The Factory's live stream, open on every Factory page (LiveStream.tsx): it sends the whole task list when it connects
 * and then each task as it changes, and says when a card or a card chat changed, so the card reads run again at once.
 * Each time it opens they are read again too, for what changed while it was not.
 */
export function useTasksStream() {
  const qc = useQueryClient();
  // the page reads the list under the dashboard scope's key, so that is where the stream writes; the stream sends the
  // open tasks only, then every task that changes, a finished one too (FrontDesk.tsx reads the whole list on demand)
  const scope = useDashboardScope();
  const key = [...scope.key, ...openTasksKey];
  const other = [...scope.key, ...tasksKey];
  const live = scope.enabled;
  useEffect(() => {
    if (!live) return;
    const reread = () => rereadCards(qc, scope.key);
    const changed = (e: Event) =>
      rereadCards(
        qc,
        scope.key,
        parse<{ topic: string }>(e)?.topic === "card-chat",
      );
    return follow(
      `${STREAM}?open=1`,
      {
        changed,
        snapshot: (e) => {
          const list = parse<FrontDeskTasks>(e);
          if (!list) return;
          const tasks = normalizeTasks(list);
          // the page's own read of the same list (FrontDesk.tsx), still on its way at open, would parse and draw it again
          void qc.cancelQueries({ queryKey: key, exact: true });
          qc.setQueryData(key, tasks);
          // the snapshot holds the open tasks only: a task read alone may have changed while the stream was down, and so
          // may a whole list the page read, so they are read again
          for (const q of qc.getQueryCache().findAll({
            queryKey: [...scope.key, ...oneTaskKey("").slice(0, -1)],
          }))
            readAgain(qc, q.queryKey, true);
          if (
            qc.getQueryData(other) ||
            qc.getQueryState(other)?.fetchStatus === "fetching"
          )
            readAgain(qc, other, true);
        },
        task: (e) => {
          const task = parse<Task>(e);
          if (!task) return;
          const [one] = normalizeTasks({
            as_of: task.updated,
            tasks: [task],
          }).tasks;
          if (one) {
            // the open list keeps open tasks only: one that finished leaves it, counted with its desk's finished ones
            qc.setQueryData(key, (cur: FrontDeskTasks | undefined) =>
              finished(one) ? finishOpenTask(cur, one) : mergeTask(cur, one),
            );
            // the whole list, when the page has read it, stays current too; so does a task read alone, and one that
            // finished is kept alone at once, so a page showing it keeps it without a read
            qc.setQueryData(other, (cur: FrontDeskTasks | undefined) =>
              cur ? mergeTask(cur, one) : cur,
            );
            const alone = [...scope.key, ...oneTaskKey(one.id)];
            const keep = (always: boolean) =>
              qc.setQueryData(alone, (cur: FrontDeskTasks | undefined) =>
                always || cur || finished(one)
                  ? { as_of: cur?.as_of ?? one.updated, tasks: [one] }
                  : cur,
              );
            // a read of it on its way may answer with an older copy: it stops, and the event's copy stands.
            if (qc.getQueryState(alone)?.fetchStatus === "fetching")
              void qc
                .cancelQueries({ queryKey: alone, exact: true })
                .then(() => keep(true));
            else keep(false);
          }
        },
      },
      reread,
      true,
      undefined,
      liveHeard,
    );
  }, [qc, live]);
}

/**
 * Keeps the chat live: the stream sends the newest page when it connects and again each time a reply line, a message or
 * a transcript block arrives, and the page replaces its newest page with it.
 */
export function useConversationStream(deskId?: string): number | null {
  const qc = useQueryClient();
  const scope = useDashboardScope();
  const key = [...scope.key, ...conversationKey, deskId];
  const enabled = scope.enabled;
  // when the stream dropped (Date.now() time), until it opens again: the reconnect notice counts it like a failed read
  const [downSince, setDownSince] = useState<number | null>(null);
  useEffect(() => {
    setDownSince(null);
    if (!enabled) return;
    // offline, the page says so itself (MainComposer): a stream that drops then is not an outage
    const offline = onlineManager.subscribe((online) => {
      if (!online) setDownSince(null);
    });
    const params = deskParams(deskId);
    params.set("page_size", String(PAGE_SIZE));
    params.set("view", "all");
    const stop = follow(
      `${CHAT_STREAM}?${params}`,
      {
        conversation: (e) => {
          const raw = parse<Conversation>(e);
          let newest: Conversation;
          try {
            if (!raw) return;
            newest = normalizeConversation(raw, 0, PAGE_SIZE);
          } catch {
            return; // the regular read shows the page instead
          }
          // a read still in flight would land after this page and replace it with an older one
          void qc.cancelQueries({ queryKey: key, exact: true });
          qc.setQueryData<InfiniteData<Conversation, number>>(key, (d) =>
            withNewest(newest, d),
          );
        },
      },
      () => setDownSince(null),
      true,
      () => {
        if (onlineManager.isOnline()) setDownSince((was) => was ?? Date.now());
      },
    );
    return () => {
      offline();
      stop();
    };
  }, [qc, enabled, deskId]);
  return downSince;
}

/**
 * The loaded pages with the newest one in front. A newest page that shares no line with the one on screen (a long
 * outage) replaces every loaded page, which would otherwise leave a gap; older pages load again as the reader scrolls.
 * A line that did not change stays the object the page already has, so the chat draws only the lines that did
 * (ChatLine); matching by id, not by place, as each new line moves every other one down the page.
 */
export function withNewest(
  newest: Conversation,
  d: InfiniteData<Conversation, number> | undefined,
): InfiniteData<Conversation, number> {
  // the newest page on screen holds every line the new one shares with it (older pages can hold an older copy)
  const had = new Map(d?.pages[0]?.items.map((it) => [it.id, it]));
  const kept = {
    ...newest,
    items: newest.items.map((it) => {
      const was = had.get(it.id);
      return was ? replaceEqualDeep(was, it) : it;
    }),
  };
  return d && newest.items.some((it) => had.has(it.id))
    ? { pageParams: d.pageParams, pages: [kept, ...d.pages.slice(1)] }
    : { pageParams: [0], pages: [kept] };
}

function parse<T>(e: Event): T | undefined {
  try {
    return JSON.parse((e as MessageEvent<string>).data) as T;
  } catch {
    return undefined;
  }
}
