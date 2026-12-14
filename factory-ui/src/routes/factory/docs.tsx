import type { QueryClient } from "@tanstack/react-query";
import { createFileRoute } from "@tanstack/react-router";
import { createIsomorphicFn } from "@tanstack/react-start";
import Docs from "@/components/factory/Docs";
import { apiService } from "@/lib/api";
import { DEFAULT_DOC, docFileKey, docsKey, parseDocSearch } from "@/lib/docs";
import { DOCS_STALE_MS } from "@/lib/docs-warm";
import { loadRead } from "@/lib/page-load";
import { fillDocs } from "@/lib/factory.server";

const prefill = createIsomorphicFn()
  .server((qc: QueryClient, path?: string, _root?: Promise<unknown>) =>
    fillDocs(qc, path),
  )
  // the list, then the open doc at the list's version; a card template opens in the viewer, which reads no doc text
  .client(async (qc: QueryClient, path?: string, root?: Promise<unknown>) => {
    const fresh = { staleTime: DOCS_STALE_MS };
    const list = await loadRead(
      qc,
      root as never,
      { key: docsKey, fetch: (s) => apiService.getFrontDeskDocs(s) },
      fresh,
    );
    const doc = path ?? DEFAULT_DOC;
    if (
      !list ||
      list.items.some((d) => d.path === doc && d.group === "templates")
    )
      return;
    await loadRead(
      qc,
      root as never,
      {
        key: docFileKey(doc, list.version),
        fetch: (s) => apiService.getFrontDeskDocFile(doc, list.version, s),
      },
      fresh,
    );
  });

export const Route = createFileRoute("/factory/docs")({
  validateSearch: parseDocSearch,
  loaderDeps: ({ search }) => ({ path: search.path }),
  loader: ({ context, deps, parentMatchPromise }) =>
    prefill(context.queryClient, deps.path, parentMatchPromise),
  head: () => ({ meta: [{ title: "Docs" }] }),
  component: Docs,
});
