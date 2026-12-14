import type { QueryClient } from "@tanstack/react-query";
import { dashboardKey, factoryCacheScope } from "@/lib/dashboard-scope";
import { instant } from "@/lib/instant";

type Read<T> = {
  key: readonly unknown[];
  fetch: (signal?: AbortSignal) => Promise<T>;
};

/** Who the root loader signed in: the Factory's query keys start with their scope. */
type RootMatch = { loaderData?: { staff?: { email: string } | null } };

/** A Factory page's loader in the browser: its first read goes into the Query cache, from a kept copy when there is one
 * (the page refreshes it behind), so a link the router preloads on intent (hover, focus, touch) opens already filled.
 * A failed read is left to the page, which shows its own error. */
export async function loadRead<T>(
  qc: QueryClient,
  root: Promise<RootMatch>,
  read: Read<T>,
  options: { staleTime?: number } = {},
) {
  const email = (await root).loaderData?.staff?.email;
  if (!email) return undefined;
  return qc
    .ensureQueryData({
      ...instant,
      ...options,
      queryKey: [...dashboardKey(factoryCacheScope(email)), ...read.key],
      queryFn: ({ signal }) => read.fetch(signal),
    })
    .catch(() => undefined);
}
