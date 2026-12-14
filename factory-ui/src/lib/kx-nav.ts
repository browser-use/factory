import { NAV_ICON } from "@/lib/nav-icons";

export const FACTORY_NAV = [
  {
    name: "Overview",
    href: "/factory",
    key: "factory overview front desk chat areas",
    icon: NAV_ICON.home,
  },
  {
    name: "Issues",
    href: "/factory/issues",
    key: "issues findings",
    icon: NAV_ICON.issues,
  },
  {
    name: "Artifacts",
    href: "/factory/artifacts",
    key: "artifacts approvals explainers reports mock-ups pdfs images",
    icon: NAV_ICON.artifacts,
  },
  {
    name: "Docs",
    href: "/factory/docs",
    key: "docs skills rules agents reference templates",
    icon: NAV_ICON.docs,
  },
] as const;

export const STATS_NAV = {
  name: "Stats",
  href: "/factory/stats",
  key: "stats overview customer fixes",
  icon: NAV_ICON.stats,
} as const;

export const SHIPPED_NAV = {
  name: "Shipped",
  href: "/factory/shipped",
  key: "shipped merged pull requests",
  icon: NAV_ICON.shipped,
} as const;

export const SLACK_NAV = {
  name: "Slack",
  href: "/factory/slack",
  key: "slack messages sent received posts dms",
  icon: NAV_ICON.slack,
} as const;

export const MACHINES_NAV = {
  name: "Machines",
  href: "/factory/machines",
  key: "machines workers VM runner",
  icon: NAV_ICON.machines,
} as const;

export const navFor = (admin?: boolean) =>
  admin
    ? [...FACTORY_NAV, STATS_NAV, SHIPPED_NAV, SLACK_NAV, MACHINES_NAV]
    : [...FACTORY_NAV, SHIPPED_NAV];

/** Preloads a menu link's page (its code and loader) with the router; a menu href may carry a search (Issues' backlog),
 * which the router's options take apart from the path. */
export function preloadPage(
  router: { preloadRoute: (opts: never) => Promise<unknown> },
  href: string,
) {
  const [to, query = ""] = href.split("?");
  const search = Object.fromEntries(new URLSearchParams(query));
  void router.preloadRoute({ to, search } as never).catch(() => {});
}

/** A menu move between pages cross-fades (a View Transition), unless the person asked for less motion or the page is
 * hidden: a transition started in a hidden tab is aborted and rejects ("Document hidden"). */
export const pageTransition = () =>
  (typeof document === "undefined" || !document.hidden) &&
  (typeof matchMedia !== "function" ||
    !matchMedia("(prefers-reduced-motion: reduce)").matches);

export const inFactory = (p: string) =>
  p === "/factory" || p.startsWith("/factory/");
