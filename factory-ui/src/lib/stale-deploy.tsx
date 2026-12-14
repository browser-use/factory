import {
  ErrorComponent,
  type ErrorComponentProps,
} from "@tanstack/react-router";
import { type ComponentType, lazy, useEffect } from "react";
import { markOutdated } from "./reload-on-deploy";

// A tab opened before a deploy asks for chunks and server functions the new build no longer has. The page never reloads
// by itself: it marks the tab out of date, so the New version notice offers the Reload.
const STALE =
  /Importing a module script failed|Failed to fetch dynamically imported module|error loading dynamically imported module|Unable to preload CSS|Server function info not found/i;

export function isStale(error: unknown) {
  const msg = error instanceof Error ? error.message : String(error ?? "");
  return STALE.test(msg);
}

/** Marks the tab out of date for a stale-deploy error. TanStack Router reloads the page by itself on a route chunk that is
 * gone unless its once-per-message key is already set, so it is set here: the error is shown instead. */
export function noteStale(error: unknown) {
  if (!isStale(error)) return;
  markOutdated();
  try {
    sessionStorage.setItem(
      `tanstack_router_reload:${(error as Error).message}`,
      "1",
    );
  } catch {
    // without storage the router can't reload either: it keys its one reload on this storage
  }
}

/** A route whose code is from a newer deploy than this tab can't render: it says so, and the notice above has Reload. */
export function StaleOrError(props: ErrorComponentProps) {
  const stale = isStale(props.error);
  useEffect(() => {
    if (stale) markOutdated();
  }, [stale]);
  if (!stale) return <ErrorComponent {...props} />;
  return (
    <div
      role="alert"
      className="mx-auto max-w-md px-4 pt-32 pb-24 text-center text-sm text-muted-foreground"
    >
      This page changed in a new version. Reload to open it.
    </div>
  );
}

function StalePart() {
  return (
    <p className="py-4 text-sm text-muted-foreground">
      This part changed in a new version. Reload to open it.
    </p>
  );
}

/** The loader behind lazyPart: a part whose code is gone after a deploy loads as a line that says to reload. */
// biome-ignore lint/suspicious/noExplicitAny: the same constraint as React.lazy's
export function orStalePart<T extends ComponentType<any>>(
  load: () => Promise<{ default: T }>,
) {
  return () =>
    load().catch((error) => {
      if (!isStale(error)) throw error;
      markOutdated();
      return { default: StalePart as unknown as T };
    });
}

/** React.lazy for a part of a working page: when its code is gone after a deploy, the rest of the page stays usable and
 * the part says to reload instead of taking the page down. */
// biome-ignore lint/suspicious/noExplicitAny: the same constraint as React.lazy's
export const lazyPart = <T extends ComponentType<any>>(
  load: () => Promise<{ default: T }>,
) => lazy(orStalePart(load));
