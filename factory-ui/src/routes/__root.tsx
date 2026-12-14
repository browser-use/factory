import type { QueryClient } from "@tanstack/react-query";
import {
  createRootRouteWithContext,
  HeadContent,
  Outlet,
  ScriptOnce,
  Scripts,
} from "@tanstack/react-router";
import { useEffect } from "react";
import ScrollRestore from "@/components/ScrollRestore";
import Hotkeys from "@/components/cmdk/Hotkeys";
import palette from "@/components/cmdk/palette.css?url";
import { ChatPanelHost } from "@/components/factory/ChatPanel";
import { FactoryChatPill } from "@/components/factory/ChatPill";
import PhoneChrome from "@/components/factory/PhoneChrome";
import LiveStream from "@/components/factory/LiveStream";
import NewVersion from "@/components/kx/NewVersion";
import TopNav from "@/components/kx/TopNav";
import kit from "@/components/kit/kit.css?url";
import { AppearanceSync } from "@/components/factory/Appearance";
import {
  DEFAULT_APPEARANCE,
  fontLinks,
  lookAttributes,
  themeOf,
} from "@/lib/appearance";
import { DashboardQueryProvider } from "@/lib/dashboard-query";
import { kxFonts } from "@/lib/kpi/fonts";
import { useOutdated } from "@/lib/reload-on-deploy";
import { restoreCheckScript } from "@/lib/restore-check";
import { gateApi } from "@/lib/factory-auth";
import { checkGateSession } from "@/lib/gate-session";
import { StaffProvider } from "@/lib/staff";
import { getShell, keepAlive, visit } from "@/lib/staff.functions";
import globals from "@/styles/globals.css?url";
import workspace from "@/styles/workspace.css?url";
import stats from "@/styles/stats.css?url";
import factoryPages from "@/styles/factory-pages.css?url";
import { watchLinks } from "@/lib/external-links";
import { keepCode } from "@/lib/app-shell";

const GOOGLE_FONTS =
  "https://fonts.googleapis.com/css2?family=Geist:wght@100..900&family=Geist+Mono:wght@100..900&display=swap";

// The Front desk skips the Stats and kit sheets.
const STYLES = [globals, workspace, stats, palette, factoryPages, kit];
const FRONT_DESK_STYLES = [globals, workspace, palette, factoryPages];

export const Route = createRootRouteWithContext<{
  queryClient: QueryClient;
}>()({
  head: ({ matches }: { matches: { routeId: string }[] }) => ({
    meta: [
      { charSet: "utf-8" },
      {
        name: "viewport",
        content:
          "width=device-width, initial-scale=1, viewport-fit=cover, interactive-widget=resizes-content",
      },
      { title: "Factory" },
      { name: "description", content: "Factory" },
      // Front desk on a phone's home screen
      { name: "theme-color", content: "#1b1917" },
      { name: "mobile-web-app-capable", content: "yes" },
      { name: "apple-mobile-web-app-capable", content: "yes" },
      {
        name: "apple-mobile-web-app-status-bar-style",
        content: "black",
      },
      { name: "apple-mobile-web-app-title", content: "Front desk" },
    ],
    links: [
      // Geist from Google Fonts
      {
        rel: "preconnect",
        href: "https://fonts.gstatic.com",
        crossOrigin: "anonymous",
      },
      { rel: "stylesheet", href: GOOGLE_FONTS },
      ...(matches.some((m) => m.routeId === "/factory/")
        ? FRONT_DESK_STYLES
        : STYLES
      ).map((href) => ({ rel: "stylesheet", href })),
      {
        rel: "icon",
        href: "/icons/factory.svg",
        type: "image/svg+xml",
      },
      { rel: "manifest", href: "/manifest.webmanifest" },
      { rel: "apple-touch-icon", href: "/icons/factory-180.png" },
    ],
  }),
  // Client navigations log from the router's onResolved instead, off the critical path.
  beforeLoad: async ({ location: { pathname } }) => {
    if (typeof window !== "undefined" || pathname.startsWith("/auth")) return;
    await visit({ data: pathname });
  },
  loader: () => getShell(),
  // Read once at page load; the theme toggle keeps its own state after that.
  staleTime: Number.POSITIVE_INFINITY,
  component: Root,
});

function Root() {
  const { staff, theme: last, look: saved } = Route.useLoaderData();
  const look = saved ?? { ...DEFAULT_APPEARANCE, mode: last };
  // Match system draws the theme this device last showed; the client corrects it if the system changed since
  const theme = themeOf(look.mode, undefined, last);
  const { data, vars } = lookAttributes(look);
  const outdated = useOutdated();
  // links that leave the Factory open in the default browser from a Safari web app
  useEffect(watchLinks, []);
  // break-ui's worst-case data switch (lib/worst-case.ts): dev builds only, never shipped
  useEffect(() => {
    if (import.meta.env.DEV)
      void import("@/lib/worst-case").then((m) => m.mount());
  }, []);
  // the code kept on this device, for an open that doesn't wait for it (lib/app-shell.ts)
  useEffect(() => {
    if (staff) keepCode();
  }, [staff]);
  useEffect(() => {
    if (!staff) return;
    const t = setInterval(() => void keepAlive().catch(() => {}), 3600_000);
    // back after a while: a session that ended goes straight to sign-in, before any read fails
    const back = () => {
      if (document.visibilityState === "visible") checkGateSession();
    };
    document.addEventListener("visibilitychange", back);
    return () => {
      clearInterval(t);
      document.removeEventListener("visibilitychange", back);
    };
  }, [staff]);
  return (
    <html
      lang="en"
      data-theme={theme}
      {...data}
      style={vars}
      className={`${theme === "dark" ? "dark " : ""}${kxFonts}`}
    >
      <head>
        <HeadContent />
        <ScriptOnce>
          {restoreCheckScript(`${gateApi}/session`, staff?.email ?? "")}
        </ScriptOnce>
        {fontLinks(look).map(({ key, href }) => (
          <link key={key} rel="stylesheet" href={href} data-font={key} />
        ))}
      </head>
      <body className="font-sans">
        <StaffProvider value={staff}>
          <DashboardQueryProvider>
            <ChatPanelHost>
              <TopNav />
              <PhoneChrome />
              <LiveStream />
              <FactoryChatPill />
              <main className="bg-background">
                <Outlet />
              </main>
              <AppearanceSync />
              <Hotkeys />
              <ScrollRestore />
              {outdated ? <NewVersion /> : null}
            </ChatPanelHost>
          </DashboardQueryProvider>
        </StaffProvider>
        <Scripts />
      </body>
    </html>
  );
}
