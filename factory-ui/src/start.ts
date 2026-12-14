import { redirect } from "@tanstack/react-router";
import { createMiddleware, createStart } from "@tanstack/react-start";
import {
  factoryApiUrl,
  gateApi,
  legacyAdminProxy,
  legacyFrontDeskApi,
} from "@/lib/factory-auth";
import { proxyGate } from "@/lib/gate-proxy.server";
import { gateIdentity } from "@/lib/gate-session.server";
import { legacyRedirect } from "@/lib/legacy-redirects";
import { linkPreviewPage } from "@/lib/link-preview.server";

const gate = createMiddleware().server(async ({ request, next }) => {
  const url = new URL(request.url);
  const moved = legacyRedirect(url);
  if (moved) throw redirect({ href: moved, statusCode: 307 });
  if (url.pathname.startsWith(`${gateApi}/`)) {
    const result = await next();
    result.response.headers.set("Cache-Control", "no-store");
    // signed out: the browser drops its stored Factory pages, the back-forward cache's included
    if (
      url.pathname === `${gateApi}/signout` &&
      request.method === "POST" &&
      result.response.ok
    )
      result.response.headers.set("Clear-Site-Data", '"cache"');
    return result;
  }
  if (
    (request.method === "GET" || request.method === "HEAD") &&
    url.pathname.startsWith(`${legacyFrontDeskApi}/`) &&
    url.pathname.length > legacyFrontDeskApi.length + 1
  ) {
    const path = factoryApiUrl(
      url.pathname.slice(legacyAdminProxy.length) + url.search,
    );
    if (path) return proxyGate(new Request(new URL(path, url), request));
  }
  if (/^\/api\/(auth|admin-proxy|admin-sessions)(\/|$)/.test(url.pathname))
    throw new Response(null, { status: 404 });
  if (/^\/auth\/(signin|passkey|error)$/.test(url.pathname))
    throw redirect({ href: `/auth/gate${url.search}`, statusCode: 307 });
  if (
    url.pathname === "/api/version" ||
    /^\/auth\/og(?:-artifact)?\/?$/.test(url.pathname)
  )
    return next();
  const open =
    url.pathname === "/auth/gate" ||
    /^\/auth(?!\/gate(?:\/|$))(\/|$)/.test(url.pathname);
  const identity = open ? null : await gateIdentity(request);
  if (
    open ||
    (identity && identity !== "unavailable" && identity.state === "ok")
  ) {
    const result = await next();
    // A signed-in page may be kept, so Back and Forward restore it at once (lib/restore-check.ts checks the session
    // first); data reads, server functions, the sign-in page and redirects are never stored.
    const page =
      !open &&
      (request.method === "GET" || request.method === "HEAD") &&
      result.response.status === 200 &&
      !/^\/(api|_serverFn)(\/|$)/.test(url.pathname) &&
      result.response.headers.get("content-type")?.startsWith("text/html");
    result.response.headers.set(
      "Cache-Control",
      page ? "private, no-cache" : "private, no-store",
    );
    return result;
  }
  // A known preview bot on an artifact link marked for preview gets its tags; anyone else gets the sign-in redirect.
  const preview = await linkPreviewPage(request, url);
  if (preview) throw preview;
  // A server function call comes from a page; send the user back to that page after sign-in.
  const from = url.pathname.startsWith("/_serverFn")
    ? new URL(request.headers.get("referer") ?? "/", url)
    : url;
  const back = new URLSearchParams({
    callbackUrl: from.pathname + from.search,
  });
  throw redirect({
    href: `/auth/gate?${back}`,
    statusCode: 307,
    reloadDocument: true,
    headers: { "Cache-Control": "private, no-store" },
  });
});

export const startInstance = createStart(() => ({
  requestMiddleware: [gate],
}));
