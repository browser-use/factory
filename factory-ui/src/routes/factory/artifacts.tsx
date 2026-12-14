import type { QueryClient } from "@tanstack/react-query";
import { createFileRoute } from "@tanstack/react-router";
import { createIsomorphicFn } from "@tanstack/react-start";
import Artifacts from "@/components/factory/Artifacts";
import {
  type ArtifactQuery,
  artifactQuery,
  parseArtifactSearch,
} from "@/lib/artifacts";
import { ArtifactsSkeleton } from "@/components/factory/Skeletons";
import { fillArtifacts } from "@/lib/factory.server";
import { artifactsRead } from "@/lib/instant";
import { loadRead } from "@/lib/page-load";

const prefill = createIsomorphicFn()
  .server((qc: QueryClient, q: ArtifactQuery, _root: Promise<unknown>) =>
    fillArtifacts(qc, q),
  )
  .client((qc: QueryClient, q: ArtifactQuery, root: Promise<unknown>) =>
    loadRead(qc, root as never, artifactsRead(q)),
  );

export const Route = createFileRoute("/factory/artifacts")({
  validateSearch: parseArtifactSearch,
  loaderDeps: ({ search }) => artifactQuery(search),
  loader: ({ context, deps, parentMatchPromise }) =>
    prefill(context.queryClient, deps, parentMatchPromise),
  pendingComponent: ArtifactsSkeleton,
  head: () => ({ meta: [{ title: "Artifacts" }] }),
  component: Artifacts,
});
