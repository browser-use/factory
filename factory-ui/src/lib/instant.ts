import {
  type QueryClient,
  useIsRestoring,
  useQueryClient,
} from "@tanstack/react-query";
import { useCallback, useContext } from "react";
import { apiService } from "@/lib/api";
import { artifactKey, artifactQuery } from "@/lib/artifacts";
import { ScopeContext } from "@/lib/dashboard-scope";
import {
  issueKey,
  issueQuery,
  issues,
  overviewKey,
  overviewParams,
  shippedKey,
  shippedMonthKey,
  shippedSince,
} from "@/lib/factory";
import {
  approvalsKey,
  type LeadSegment,
  type SpendRange,
} from "@/lib/front-desk";
import { PERSIST_MAX_AGE } from "@/lib/query-persist";
import { useStaff } from "@/lib/staff";

/** Pages that open at once. Their reads take `instant`, so the last copy is kept on disk between visits and in memory
 * for a day, and shows while a fresh one loads; each page's warm fetches its first read before it opens: when a menu
 * link to it is about to be used, and once any Factory page is idle. */

/** Query options for a read that is kept: query-persist writes any query with meta.persist to disk. */
export const instant = {
  meta: { persist: true },
  gcTime: PERSIST_MAX_AGE,
} as const;

/** The shipped changes, keyed by the day they are read from, worked out once so the key and the request agree. */
export const shippedRead = (since = shippedSince()) => ({
  key: shippedKey(since),
  fetch: (signal?: AbortSignal) =>
    apiService.getFactoryShipped({ since }, signal),
});

/** One earlier month's changes, for Jump to. */
export const shippedMonthRead = (month: string) => ({
  key: shippedMonthKey(month),
  fetch: (signal?: AbortSignal) =>
    apiService.getFactoryShipped({ month }, signal),
});

/** One page of Issues, as its filters ask; the menu link opens the default one. */
export const issuesRead = (q = issueQuery({})) => ({
  key: issueKey(q),
  fetch: (signal?: AbortSignal) => issues.list(q, signal),
});

/** One page of Artifacts, as its tab and search ask; the menu link opens the first page of every kind. */
export const artifactsRead = (q = artifactQuery({})) => ({
  key: artifactKey(q),
  fetch: (signal?: AbortSignal) => apiService.getFrontDeskArtifacts(q, signal),
});

/** The Stats page's reads on one side, each a key and its fetch; Spend opens on 30 days. */
export const statsReads = (segment: LeadSegment, range: SpendRange = "30") => ({
  overview: {
    key: overviewKey(segment),
    fetch: (signal?: AbortSignal) =>
      apiService.getFactoryOverview(overviewParams(segment), signal),
  },
  now: {
    key: ["factory", "now"] as const,
    fetch: (signal?: AbortSignal) => apiService.getFactoryNow(signal),
  },
  // both sides read one copy: the strip keeps its tab's changes
  shipped: shippedRead(),
  spend: {
    key: ["factory", "spend", segment, range] as const,
    fetch: (signal?: AbortSignal) =>
      apiService.getFrontDeskSpend(range, segment, signal),
  },
});

/** The reads of the top of Stats (StatsTop), one copy for both sides. The open cards share Front desk's read. */
export const statsTopReads = () => ({
  shipped: shippedRead(),
  now: statsReads("product").now,
  approvals: {
    key: approvalsKey,
    fetch: (signal?: AbortSignal) => apiService.getFrontDeskApprovals(signal),
  },
  incidents: {
    key: ["factory", "incidents"] as const,
    fetch: (signal?: AbortSignal) => apiService.getFrontDeskIncidents(signal),
  },
  decided: {
    key: ["factory", "decided"] as const,
    fetch: (signal?: AbortSignal) => apiService.getFrontDeskDecided(signal),
  },
  issueFlow: {
    key: ["factory", "issue-flow"] as const,
    fetch: (signal?: AbortSignal) => apiService.getFactoryIssueFlow(signal),
  },
  issueWaits: {
    key: ["factory", "issue-waits"] as const,
    fetch: (signal?: AbortSignal) => apiService.getFrontDeskIssueWaits(signal),
  },
  spend: {
    key: ["factory", "spend", "all", "7"] as const,
    fetch: (signal?: AbortSignal) =>
      apiService.getFrontDeskSpend("7", null, signal),
  },
});

/** Fetches one read into the cache unless a copy is there. */
const warmRead = <T>(
  qc: QueryClient,
  scope: readonly string[],
  r: { key: readonly unknown[]; fetch: (signal?: AbortSignal) => Promise<T> },
) => {
  const queryKey = [...scope, ...r.key];
  return qc.getQueryData(queryKey)
    ? undefined
    : qc.prefetchQuery({
        ...instant,
        queryKey,
        queryFn: ({ signal }) => r.fetch(signal),
      });
};

type InstantPage = {
  /** Where its menu link goes; a link to this path or below it warms the page. */
  href: string;
  /** Fetches the page's first reads unless a copy is cached: refreshing a cached one is the page's job, and refetching a
   * long-scrolled infinite read would fetch every page again. */
  warm: (
    qc: QueryClient,
    scope: readonly string[],
    admin: boolean,
  ) => Promise<unknown>;
};

const PAGES: InstantPage[] = [
  {
    href: "/factory/shipped",
    // every staff member's; Stats' strip reads the same copy
    warm: (qc, scope) => Promise.resolve(warmRead(qc, scope, shippedRead())),
  },
  {
    href: "/factory/stats",
    // both sides, and only for the user: the data is refused to everyone else
    warm: (qc, scope, admin) =>
      admin
        ? Promise.all(
            (["product", "factory"] as const)
              .flatMap((segment) => {
                const r = statsReads(segment);
                return [
                  warmRead(qc, scope, r.overview),
                  warmRead(qc, scope, r.spend),
                ];
              })
              .concat(warmStatsTop(qc, scope)),
          )
        : Promise.resolve(),
  },
];

const warmStatsTop = (qc: QueryClient, scope: readonly string[]) => {
  const t = statsTopReads();
  return [
    warmRead(qc, scope, t.shipped),
    warmRead(qc, scope, t.now),
    warmRead(qc, scope, t.approvals),
    warmRead(qc, scope, t.incidents),
    warmRead(qc, scope, t.decided),
    warmRead(qc, scope, t.issueFlow),
    warmRead(qc, scope, t.issueWaits),
    warmRead(qc, scope, t.spend),
  ];
};

/** Warms the instant page a link goes to, or every instant page with no link. It waits for the disk restore (a new
 * function once it lands, so effects that warm run again), which may already hold the copy. */
export function useWarmPage() {
  const qc = useQueryClient();
  const scope = useContext(ScopeContext);
  const restoring = useIsRestoring();
  const admin = useStaff()?.gateAdmin === true;
  return useCallback(
    (href?: string) => {
      if (!scope?.enabled || restoring) return;
      for (const p of PAGES)
        if (href === undefined || href.startsWith(p.href))
          void p.warm(qc, scope.key, admin).catch(() => {});
    },
    [qc, scope, restoring, admin],
  );
}
