import {
  mutationOptions,
  type QueryClient,
  useMutation,
  useQueryClient,
} from "@tanstack/react-query";
import { toast } from "sonner";
import { apiService } from "./api";
import { useDashboardRead, useDashboardScope } from "./dashboard-query";
import { type Desk, type FrontDeskViewer, isOtherDesk } from "./front-desk";
import { type Layout, parseLayout } from "./front-desk-layout";

export const FRONT_DESK_LAYOUT_KEY = ["front-desk-layout"] as const;

export type LayoutChange = (current: Layout) => Layout;

/** The saved layout of another person, the owner of the desk (an admin's view of it). Apart from the viewer's own, so a
 * save in My page never touches it. */
export const OWNER_LAYOUT_KEY = ["front-desk-owner-layout"] as const;

/** The viewer's own saved layout, or the owner's of the desk named. */
const useLayoutQuery = (desk?: string) =>
  useDashboardRead(
    desk ? [...OWNER_LAYOUT_KEY, desk] : FRONT_DESK_LAYOUT_KEY,
    async (signal) =>
      parseLayout((await apiService.getFrontDeskLayout(signal, desk)).layout),
  );

/** Whether the desk's owner's saved layout has been read (or failed): until then the page shows the default layout, so
 * whatever depends on which panels it has waits for it. The same read as useFrontDeskLayout. */
export function useFrontDeskLayoutSettled(desk: Desk, viewer: FrontDeskViewer) {
  return !useLayoutQuery(
    isOtherDesk(desk, viewer) ? desk.owner || desk.id : undefined,
  ).isPending;
}

/** The saved layout of the desk's owner: the viewer's own on their desks, someone else's on a desk an admin views. */
export function useFrontDeskLayout(desk: Desk, viewer: FrontDeskViewer) {
  // the last layout read stays while a later read fails, so a refresh error never swaps the page
  return (
    useLayoutQuery(
      isOtherDesk(desk, viewer) ? desk.owner || desk.id : undefined,
    ).data ?? null
  );
}

/** The saved layout, whether its first read is still out, and whether it failed with nothing read: in both cases a
 * person's fallback is not yet theirs to edit, since a save would replace what they stored. */
export function useFrontDeskLayoutState() {
  const query = useLayoutQuery();
  return {
    saved: query.data ?? null,
    pending: query.isPending,
    failed: query.isError && query.data === undefined,
  };
}

export function frontDeskLayoutSave(
  client: QueryClient,
  scope: readonly string[],
  fallback: Layout,
) {
  const queryKey = [...scope, ...FRONT_DESK_LAYOUT_KEY];
  const refresh = () =>
    client.invalidateQueries({
      queryKey,
      // Don't replace optimistic edits while newer layouts are still queued.
      refetchType:
        client.isMutating({ mutationKey: queryKey, exact: true }) > 1
          ? "none"
          : "active",
    });
  const options = mutationOptions({
    mutationKey: queryKey,
    // saves run one after another in the order made, so quick switches all land and the last one wins
    scope: { id: queryKey.join("/") },
    mutationFn: (layout: Layout) => apiService.saveFrontDeskLayout(layout),
    onError: () => {
      toast.error("Couldn't save your page. Try again.");
      return refresh();
    },
    onSuccess: refresh,
  });
  return {
    options,
    save: <Result>(
      change: LayoutChange,
      mutate: (layout: Layout) => Result,
    ) => {
      void client.cancelQueries({ queryKey });
      const next = change(client.getQueryData<Layout>(queryKey) ?? fallback);
      client.setQueryData(queryKey, next);
      return mutate(next);
    },
  };
}

export function useSaveFrontDeskLayout(fallback: Layout) {
  const client = useQueryClient();
  const scope = useDashboardScope();
  const { options, save } = frontDeskLayoutSave(client, scope.key, fallback);
  const { mutate } = useMutation(options);
  return {
    save: (change: LayoutChange) => {
      if (scope.enabled) save(change, mutate);
    },
  };
}
