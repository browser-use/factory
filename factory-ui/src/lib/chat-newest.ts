import type { InfiniteData, Query, QueryClient } from "@tanstack/react-query";
import { apiService } from "./api";
import { type Conversation, conversationKey, desksKey } from "./front-desk";
import { withNewest } from "./front-desk-stream";

/** The newest refresh of each chat; an earlier one that is still out stops and waits for it. */
const latest = new WeakMap<object, { done?: Promise<void> }>();
/** How many times a refresh reads; the last read lands whatever happened while it was out, so a change shows. */
const TRIES = 3;

/** Resolves once the chat has no read of its own running (loading older pages, its first read); a read paused while
 * offline does not hold it up, but no page is written over one (`free`). */
function idle(qc: QueryClient, q: Query) {
  return new Promise<void>((resolve) => {
    if (q.state.fetchStatus !== "fetching") return resolve();
    const stop = qc.getQueryCache().subscribe((e) => {
      if (e.query === q && q.state.fetchStatus !== "fetching") {
        stop();
        resolve();
      }
    });
  });
}

/**
 * After the person sends or changes a message: each chat under queryKey that is on screen reads its newest page again
 * and puts it in front of the pages it has (withNewest); one not on screen is only marked stale, for its next open.
 * Invalidating the chat instead read every loaded page again, one after another, and each read drew the whole chat:
 * twenty reads during one reply on a long chat (desk-stream-perf). The chat stream sends the same page within a second
 * anyway; this read covers a stream that is reconnecting. A read lands only on the chat it was read for: when the chat
 * changed (a stream page) or read itself meanwhile, the page is read again, so the newest one lands last; no read of
 * the chat's own is cancelled. Resolves when the chat's latest refresh has landed, so a change waiting on it (the
 * tray's) stays pending until the chat shows it.
 */
export function refreshNewest(
  qc: QueryClient,
  queryKey: readonly unknown[],
): Promise<void> {
  return Promise.all(
    qc
      .getQueryCache()
      .findAll({ queryKey })
      .map(async (q) => {
        if (!q.isActive()) {
          await qc.invalidateQueries({
            queryKey: q.queryKey,
            exact: true,
            refetchType: "none",
          });
          return;
        }
        // the conversation key ends with the desk
        const at = q.queryKey.indexOf(conversationKey[0]);
        const deskId = q.queryKey[at + 2] as string | undefined;
        // the desk list's unread marks and states, as the chat's own read of its newest page refreshes them (ChatPill)
        void qc.invalidateQueries({
          queryKey: [...q.queryKey.slice(0, at), ...desksKey],
        });
        const me: { done?: Promise<void> } = {};
        latest.set(q, me);
        me.done = (async () => {
          for (let tries = 0; tries < TRIES; tries++) {
            await idle(qc, q);
            if (latest.get(q) !== me) return;
            const before = q.state.data;
            let newest: Conversation;
            try {
              newest = await apiService.getFrontDeskConversation(
                0,
                undefined,
                deskId,
              );
            } catch {
              return; // the chat stays as it is: the stream brings the page when it is back
            }
            if (latest.get(q) !== me) return;
            const free = q.state.fetchStatus === "idle";
            if (free && (q.state.data === before || tries === TRIES - 1)) {
              qc.setQueryData<InfiniteData<Conversation, number>>(
                q.queryKey,
                (d) => withNewest(newest, d),
              );
              return;
            }
          }
        })();
        // a later refresh that replaced this one is the one the chat waits for
        let waited = me;
        await me.done;
        for (
          let next = latest.get(q);
          next && next !== waited;
          next = latest.get(q)
        ) {
          waited = next;
          await next.done;
        }
      }),
  ).then(() => {});
}
