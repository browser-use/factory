import { useQueryClient } from "@tanstack/react-query";
import { useCallback, useContext } from "react";
import { apiService } from "@/lib/api";
import { ScopeContext } from "@/lib/dashboard-scope";
import { DEFAULT_DOC, docFileKey, docsKey } from "@/lib/docs";

/** The docs change only when software-factory merges, so a copy this fresh is shown without asking again. */
export const DOCS_STALE_MS = 10 * 60_000;

/** Fetches the docs list and a doc (the first one by default), so the Docs page opens already filled; the page reads
 * the same queries, and a fresh copy is not fetched again. */
export function useWarmDocs() {
  const qc = useQueryClient();
  const scope = useContext(ScopeContext);
  return useCallback(
    (path = DEFAULT_DOC) => {
      if (!scope?.enabled) return;
      void qc
        .fetchQuery({
          queryKey: [...scope.key, ...docsKey],
          queryFn: ({ signal }) => apiService.getFrontDeskDocs(signal),
          staleTime: DOCS_STALE_MS,
        })
        .then((list) =>
          qc.prefetchQuery({
            queryKey: [...scope.key, ...docFileKey(path, list.version)],
            queryFn: ({ signal }) =>
              apiService.getFrontDeskDocFile(path, list.version, signal),
            staleTime: DOCS_STALE_MS,
          }),
        )
        .catch(() => {});
    },
    [qc, scope],
  );
}
