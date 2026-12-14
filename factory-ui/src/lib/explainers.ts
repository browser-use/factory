// The explainers sent to the signed-in person: the pages, PDFs and Markdown files posted to them with --fyi in the last
// week (frontdesk-service explainers.go), each read or unread like mail in Mail. The toolbar's Explainers icon counts the
// unread ones; opening a file anywhere on the page marks its explainer read on every device, and the list marks one read or unread, or all read.
import { QueryClientContext } from "@tanstack/react-query";
import { useCallback, useContext } from "react";
import { apiService } from "@/lib/api";
import { useDashboardRead } from "@/lib/dashboard-query";
import { ScopeContext } from "@/lib/dashboard-scope";
import type { Explainer } from "@/lib/explainer-list";

export const explainersKey = ["front-desk", "explainers"] as const;

export type { Explainer } from "@/lib/explainer-list";

/** The last week's explainers, newest first; none while the read fails, so the icon never shows a stale or broken count. */
export function useExplainers(enabled = true) {
  const q = useDashboardRead(
    explainersKey,
    (signal) => apiService.getExplainers(signal),
    enabled,
  );
  // undefined while the first read is on its way
  return q.isError ? [] : q.data;
}

/** The kinds of file an explainer is made of. */
const EXPLAINER_MEDIA = new Set(["html", "pdf", "markdown"]);

/** Marks rows in the list at once, tells the service, then reads the list again; a failed write only comes back on that
 * read. Nothing where no list is mounted (a test, a bare preview). */
function useMark() {
  const qc = useContext(QueryClientContext);
  const scope = useContext(ScopeContext);
  return useCallback(
    (
      pick: (e: Explainer) => boolean,
      read: boolean,
      send: () => Promise<unknown>,
    ) => {
      if (!qc || !scope) return;
      const key = [...scope.key, ...explainersKey];
      qc.setQueryData<Explainer[]>(key, (l) =>
        l?.map((e) => (pick(e) ? { ...e, read } : e)),
      );
      void send()
        .catch(() => undefined)
        .finally(() => void qc.invalidateQueries({ queryKey: key }));
    },
    [qc, scope],
  );
}

/** Records that the person opened a page, PDF or Markdown file, which marks its explainer read (the file and its re-posts,
 * whichever of them was opened); the service keeps the open for the person's other devices. */
export function useReadExplainer() {
  const mark = useMark();
  return useCallback(
    (fileId: string, media: string) => {
      if (!EXPLAINER_MEDIA.has(media)) return;
      mark(
        (e) => e.id === fileId,
        true,
        () => apiService.readExplainer(fileId),
      );
    },
    [mark],
  );
}

/** Mark as Read or Unread on one explainer, and Mark All as Read. */
export function useMarkExplainers() {
  const mark = useMark();
  return {
    set: (e: Explainer, read: boolean) =>
      mark(
        (x) => x.id === e.id,
        read,
        () =>
          read
            ? apiService.readExplainer(e.id)
            : apiService.unreadExplainer(e.id),
      ),
    readAll: () =>
      mark(
        () => true,
        true,
        () => apiService.readAllExplainers(),
      ),
  };
}
