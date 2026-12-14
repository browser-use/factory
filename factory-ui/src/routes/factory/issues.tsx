import type { QueryClient } from "@tanstack/react-query";
import { createFileRoute } from "@tanstack/react-router";
import { createIsomorphicFn } from "@tanstack/react-start";
import Issues from "@/components/factory/Issues";
import { type IssueQuery, issueQuery, parseIssueSearch } from "@/lib/factory";
import { fillIssues } from "@/lib/factory.server";
import { issuesRead } from "@/lib/instant";
import { loadRead } from "@/lib/page-load";

const prefill = createIsomorphicFn()
  .server((qc: QueryClient, q: IssueQuery, _root: Promise<unknown>) =>
    fillIssues(qc, q),
  )
  .client((qc: QueryClient, q: IssueQuery, root: Promise<unknown>) =>
    loadRead(qc, root as never, issuesRead(q)),
  );

export const Route = createFileRoute("/factory/issues")({
  validateSearch: parseIssueSearch,
  loaderDeps: ({ search }) => issueQuery(search),
  loader: ({ context, deps, parentMatchPromise }) =>
    prefill(context.queryClient, deps, parentMatchPromise),
  head: () => ({ meta: [{ title: "Issues" }] }),
  component: Issues,
});
