import { type DehydratedState, dehydrate } from "@tanstack/react-query";
import {
  createRouter,
  parseSearchWith,
  stringifySearchWith,
} from "@tanstack/react-router";
import { pageTransition } from "@/lib/kx-nav";
import { createQueryClient, hydrateFromServer } from "@/lib/query-client";
import { noteStale, StaleOrError } from "@/lib/stale-deploy";
import { visit } from "@/lib/staff.functions";
import { routeTree } from "./routeTree.gen";

export function getRouter() {
  const queryClient = createQueryClient();
  const router = createRouter({
    routeTree,
    context: { queryClient },
    // Server loaders fill this request's cache; the browser starts from it. The cast: query data is API JSON.
    dehydrate: () => ({ queries: dehydrate(queryClient) }) as never,
    hydrate: (d: { queries: DehydratedState }) =>
      hydrateFromServer(queryClient, d.queries),
    // Query strings stay plain text, so `?days=7` is the string "7" and bookmarked URLs keep their exact form.
    parseSearch: parseSearchWith((v) => v),
    stringifySearch: stringifySearchWith(String),
    // A link about to be used (hover, focus, touch) loads its page's code and first read; the reads live in Query, which
    // decides freshness, so every preload asks it again (page-load.ts).
    defaultPreload: "intent",
    defaultPreloadStaleTime: 0,
    // A move to another page cross-fades (globals.css); filters and search on the same page, and less motion, do not.
    // Only where the browser takes transition types: elsewhere the router would cross-fade every search change too.
    defaultViewTransition:
      typeof CSS !== "undefined" &&
      CSS.supports?.("selector(:active-view-transition-type(a))")
        ? {
            types: ({ pathChanged }) =>
              pathChanged && pageTransition() ? ["page"] : false,
          }
        : false,
    // A page whose first read is not cached yet shows its skeleton soon, and long enough not to flash.
    defaultPendingMs: 200,
    defaultPendingMinMs: 300,
    // ScrollRestore owns Back/Forward scrolling.
    scrollRestoration: false,
    defaultOnCatch: (error) => {
      if (typeof window !== "undefined") noteStale(error);
    },
    defaultErrorComponent: StaleOrError,
  });
  if (typeof window !== "undefined") {
    // Every chunk load goes through Vite's preload, which raises this first; the error still reaches the page.
    window.addEventListener("vite:preloadError", (e) =>
      noteStale((e as Event & { payload?: unknown }).payload),
    );
    // The server logged the first load; later views log once resolved so the call never delays a navigation.
    // parseLocation decodes the pathname the same way toLocation does.
    let viewed = router.parseLocation(router.history.location).pathname;
    router.subscribe("onResolved", ({ toLocation: { pathname } }) => {
      if (pathname === viewed) return;
      viewed = pathname;
      if (!pathname.startsWith("/auth"))
        void visit({ data: pathname }).catch(() => {});
    });
  }
  return router;
}

declare module "@tanstack/react-router" {
  interface Register {
    router: ReturnType<typeof getRouter>;
  }
}
