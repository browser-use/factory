import type { QueryClient } from "@tanstack/react-query";
import { createFileRoute } from "@tanstack/react-router";
import { createIsomorphicFn } from "@tanstack/react-start";
import { AdminOnly } from "@/components/factory/AdminOnly";
import SlackLog from "@/components/factory/SlackLog";
import { fillSlackLog } from "@/lib/factory.server";
import { parseSlackSearch, type SlackQuery, slackQuery } from "@/lib/slack-log";

const prefill = createIsomorphicFn()
  .server((qc: QueryClient, q: SlackQuery) => fillSlackLog(qc, q))
  .client(() => {});

export const Route = createFileRoute("/factory/slack")({
  validateSearch: parseSlackSearch,
  loaderDeps: ({ search }) => slackQuery(search),
  loader: ({ context, deps }) => prefill(context.queryClient, deps),
  head: () => ({ meta: [{ title: "Slack" }] }),
  component: Slack,
});

function Slack() {
  return (
    <AdminOnly message="The Slack page is visible only to admins.">
      <SlackLog search={Route.useSearch()} />
    </AdminOnly>
  );
}
