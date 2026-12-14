import type { QueryClient } from "@tanstack/react-query";
import { createFileRoute } from "@tanstack/react-router";
import { createIsomorphicFn } from "@tanstack/react-start";
import Shipped from "@/components/factory/Shipped";
import { fillShipped } from "@/lib/factory.server";
import { shippedRead } from "@/lib/instant";
import { loadRead } from "@/lib/page-load";
import { parseShippedSearch } from "@/lib/shipped";

const prefill = createIsomorphicFn()
  .server((qc: QueryClient, _root: Promise<unknown>) => fillShipped(qc))
  .client((qc: QueryClient, root: Promise<unknown>) =>
    loadRead(qc, root as never, shippedRead()),
  );

/** Every staff member's, as the Changelog it replaced was; dashboard-go decides who reads it (shippedViewer). */
export const Route = createFileRoute("/factory/shipped")({
  validateSearch: parseShippedSearch,
  loader: ({ context, parentMatchPromise }) =>
    prefill(context.queryClient, parentMatchPromise),
  head: () => ({ meta: [{ title: "Shipped" }] }),
  component: Shipped,
});
