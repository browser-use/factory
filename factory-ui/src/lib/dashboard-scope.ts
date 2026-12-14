import { createContext, useContext } from "react";

// Kept apart from dashboard-query so light pages can read the query scope without pulling the API client.
export const ScopeContext = createContext<{
  key: readonly string[];
  enabled: boolean;
} | null>(null);

export function useDashboardScope() {
  const scope = useContext(ScopeContext);
  if (!scope)
    throw new Error("Dashboard queries require DashboardQueryProvider");
  return scope;
}

/** Every dashboard query key starts here, so one user's cached reads never serve another. */
export const dashboardKey = (scope: string) => ["dashboard", scope] as const;

export const factoryCacheScope = (email: string) => `gate:${email}`;
