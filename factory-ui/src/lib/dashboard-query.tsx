import { liveStreamAlive } from "@/lib/live-health";
import {
  useEffect,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from "react";
import {
  hashKey,
  IsRestoringProvider,
  type keepPreviousData,
  QueryClientProvider,
  useQuery,
  useQueryClient,
  type UseQueryResult,
} from "@tanstack/react-query";
import { useRouteContext } from "@tanstack/react-router";
import { ApiError } from "@/lib/api";
import { serverRendered } from "@/lib/query-client";
import { clearPersisted, persistQueries } from "@/lib/query-persist";
import { useStaff } from "@/lib/staff";

import {
  dashboardKey,
  factoryCacheScope,
  ScopeContext,
  useDashboardScope,
} from "./dashboard-scope";

export { useDashboardScope };

function QueryBoundary({
  scope,
  enabled,
  children,
}: {
  scope: string;
  enabled: boolean;
  children: ReactNode;
}) {
  const { queryClient: client } = useRouteContext({ from: "__root__" });
  useEffect(() => () => client.clear(), [client]);
  // Queries wait for the IndexedDB restore so a reload paints the last data first, then refreshes it.
  const [restoring, setRestoring] = useState(enabled);
  useEffect(() => {
    if (enabled)
      return persistQueries(client, scope, () => setRestoring(false));
  }, [client, scope, enabled]);
  return (
    <ScopeContext.Provider
      value={{
        key: dashboardKey(scope),
        enabled,
      }}
    >
      <QueryClientProvider client={client}>
        <IsRestoringProvider value={restoring}>{children}</IsRestoringProvider>
      </QueryClientProvider>
    </ScopeContext.Provider>
  );
}

export function DashboardQueryProvider({ children }: { children: ReactNode }) {
  const email = useStaff()?.email;
  const scope = email ? factoryCacheScope(email) : "unauthenticated";
  // A lapsed session leaves nothing on disk for the next person at this browser.
  useEffect(() => {
    if (!email) void clearPersisted();
  }, [email]);
  return (
    <QueryBoundary key={scope} scope={scope} enabled={!!email}>
      {children}
    </QueryBoundary>
  );
}

/** A read is fresh this long, so the parts of a page that share it ask for it once. */
const READ_STALE_MS = 5_000;

type DashboardReadOptions = {
  retry?: false;
  /** Kept current by the live stream (front-desk-stream.ts), which sends it or reads it again each time it opens: while
   * that stream is heard it is not read again when the tab comes back or goes online, which read it twice on a phone's
   * every return (ios-safari-perf). */
  live?: boolean;
  staleTime?: number;
  /** A read with no live stream to refresh it polls this often (ms). */
  refetchInterval?: number;
  gcTime?: number;
  allowUnauthenticated?: boolean;
  placeholderData?: typeof keepPreviousData;
  meta?: Record<string, unknown>;
};

export function useDashboardRead<T>(
  key: readonly unknown[],
  fetcher: (signal: AbortSignal) => Promise<T>,
  enabled = true,
  options: DashboardReadOptions = {},
) {
  const scope = useDashboardScope();
  const {
    allowUnauthenticated = false,
    live = false,
    ...queryOptions
  } = options;
  const queryKey = [...scope.key, ...key];
  const read = useQuery({
    queryKey,
    queryFn: ({ signal }) => fetcher(signal),
    enabled: (scope.enabled || allowUnauthenticated) && enabled,
    ...queryOptions,
    // no timer: a section reads again when it opens and when the tab comes back; what must show at once arrives on the
    // live stream (front-desk-stream.ts)
    staleTime: options.staleTime ?? READ_STALE_MS,
    // a live read rereads only while the live stream isn't heard (live-health.ts)
    refetchOnWindowFocus: live ? () => !liveStreamAlive() : true,
    refetchOnReconnect: live ? () => !liveStreamAlive() : true,
  });
  return useServerView(read, queryKey);
}

const never = () => () => {};
/** True while React hydrates the server's HTML; React renders again with false right after. */
const useHydrating = () =>
  useSyncExternalStore(
    never,
    () => false,
    () => true,
  );

/** While hydrating, the read as the server rendered it, so a copy restored from IndexedDB before the page hydrates
 * (a server read that missed its budget, then a reload) cannot differ from the HTML (React #418). The cloud dashboard's
 * KPI reads do the same (internal-dashboard lib/kpi/queries.ts). */
function useServerView<T>(
  read: UseQueryResult<T>,
  queryKey: readonly unknown[],
): UseQueryResult<T> {
  // the server renders straight from its own cache
  if (!useHydrating() || !serverRendered) return read;
  const s = serverRendered.get(hashKey(queryKey));
  return {
    ...read,
    data: s?.data as T | undefined,
    dataUpdatedAt: s?.dataUpdatedAt ?? 0,
    error: null,
    status: s ? "success" : "pending",
    fetchStatus: "idle",
    isPending: !s,
    isSuccess: !!s,
    isError: false,
    isLoading: false,
    isFetching: false,
    isRefetching: false,
    isPlaceholderData: false,
  } as UseQueryResult<T>;
}

/** A list behind a button (the bell, the alerts, the desk picker) is read again when it opens, as a page is when it opens:
 * its read stays mounted while it is closed, for the count on the button. */
export function useReadOnOpen(key: readonly unknown[], open: boolean) {
  const scope = useDashboardScope();
  const qc = useQueryClient();
  // eslint-disable-next-line react-hooks/exhaustive-deps -- the key's parts are constants of the caller
  useEffect(() => {
    if (open) void qc.invalidateQueries({ queryKey: [...scope.key, ...key] });
  }, [open, qc, scope.key]);
}

export function useOptionalRead<T>(
  ...[key, fetcher, enabled, options]: Parameters<typeof useDashboardRead<T>>
) {
  const read = async (signal: AbortSignal) => {
    try {
      return await fetcher(signal);
    } catch (error) {
      if (error instanceof ApiError && [403, 404].includes(error.status))
        return null;
      throw error;
    }
  };
  return useDashboardRead(key, read, enabled, options);
}
