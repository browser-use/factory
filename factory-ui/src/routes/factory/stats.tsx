import type { QueryClient } from "@tanstack/react-query";
import { createFileRoute } from "@tanstack/react-router";
import { createIsomorphicFn } from "@tanstack/react-start";
import Overview from "@/components/factory/Overview";
import { AdminOnly } from "@/components/factory/AdminOnly";
import { parseOverviewSearch, segmentOf } from "@/lib/factory";
import type { LeadSegment } from "@/lib/front-desk";
import { fillOverview } from "@/lib/factory.server";

const prefill = createIsomorphicFn()
  .server((qc: QueryClient, segment: LeadSegment) => fillOverview(qc, segment))
  .client(() => {});

export const Route = createFileRoute("/factory/stats")({
  validateSearch: parseOverviewSearch,
  loaderDeps: ({ search }) => ({ segment: segmentOf(search.view) }),
  loader: ({ context, deps }) => prefill(context.queryClient, deps.segment),
  head: () => ({ meta: [{ title: "Stats" }] }),
  component: Stats,
});

function Stats() {
  return (
    <AdminOnly message="Stats are visible only to admins.">
      <Overview />
    </AdminOnly>
  );
}
