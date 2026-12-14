import {
  type DehydratedState,
  hydrate,
  QueryClient,
  type QueryState,
} from "@tanstack/react-query";
import {
  retryAfterMs,
  UPDATING_RETRIES,
  updatingDelayMs,
} from "@/lib/api-error";
import { ApiError } from "@/lib/api";
import { DASHBOARD_REFRESH_MS } from "@/lib/dashboard-refresh";

export function createQueryClient() {
  const client = new QueryClient({
    defaultOptions: {
      queries: {
        // Reads fill on request now; a 503 with Retry-After means the server is still computing it.
        // A read also retries for minutes while the backend updates (see isBackendUpdating).
        retry: (failures, error) =>
          error instanceof ApiError &&
          (error.updating
            ? failures < UPDATING_RETRIES
            : failures < 6 &&
              error.status === 503 &&
              retryAfterMs(error.retryAfter) !== null),
        retryDelay: (failures, error) =>
          error instanceof ApiError && error.updating
            ? updatingDelayMs(failures)
            : Math.max(
                DASHBOARD_REFRESH_MS,
                error instanceof ApiError
                  ? (retryAfterMs(error.retryAfter) ?? DASHBOARD_REFRESH_MS)
                  : DASHBOARD_REFRESH_MS,
              ) +
              Math.random() * 1000,
        refetchOnWindowFocus: false,
        refetchOnReconnect: false,
        gcTime: DASHBOARD_REFRESH_MS,
      },
      // A write made offline fails at once instead of queueing until reconnect.
      mutations: { retry: false, networkMode: "always" },
    },
  });
  if (typeof window !== "undefined") askWhilePaused(client);
  return client;
}

/** A write that waits for the network (a Front desk message, networkMode "online") lives only in this page until the
 * service has it: while one is pending, paused offline or on its way, closing or reloading the page asks first, as the
 * browser does for unsaved work. The listener is there only then, so it never keeps an idle page out of the
 * back/forward cache. */
function askWhilePaused(client: QueryClient) {
  const ask = (e: BeforeUnloadEvent) => e.preventDefault();
  const mutations = client.getMutationCache();
  let asking = false;
  mutations.subscribe(() => {
    const paused = mutations
      .getAll()
      .some(
        (m) =>
          m.state.status === "pending" && m.options.networkMode === "online",
      );
    if (paused === asking) return;
    asking = paused;
    if (paused) addEventListener("beforeunload", ask);
    else removeEventListener("beforeunload", ask);
  });
}

/** Each query as the server rendered the page this browser loaded, so hydration can ignore an IndexedDB restore that
 * lands first; unset on the server, which never receives a server state. */
export let serverRendered: ReadonlyMap<string, QueryState> | undefined;

export function hydrateFromServer(qc: QueryClient, state: DehydratedState) {
  serverRendered = new Map(state.queries.map((q) => [q.queryHash, q.state]));
  hydrate(qc, state);
}
