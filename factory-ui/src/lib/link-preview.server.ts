import { gateApi } from "@/lib/factory-auth";
import { proxyGate } from "@/lib/gate-proxy.server";
import {
  artifactPreviewID,
  type LinkPreview,
  parsePreview,
  previewBot,
  previewHTML,
} from "@/lib/link-preview";

/** A wrong id, an unmarked page, the gate limit, an outage and a slow answer all give no preview. */
export async function fetchLinkPreview(
  request: Request,
  id: string,
): Promise<LinkPreview | undefined> {
  try {
    const res = await proxyGate(request, {
      path: `${gateApi}/link-preview/${id}`,
      signal: AbortSignal.timeout(2000),
    });
    return res.ok ? parsePreview(await res.json()) : undefined;
  } catch {
    return undefined;
  }
}

/** The tags-only page for a known preview bot on a marked artifact link; undefined leaves today's sign-in answer. */
export async function linkPreviewPage(
  request: Request,
  url: URL,
): Promise<Response | undefined> {
  if (request.method !== "GET" && request.method !== "HEAD") return undefined;
  if (!previewBot(request.headers.get("user-agent"))) return undefined;
  const configuredOrigin = process.env.FACTORY_PUBLIC_ORIGIN;
  if (!configuredOrigin) return undefined;
  const publicUrl = URL.parse(configuredOrigin);
  if (
    publicUrl?.protocol !== "https:" ||
    publicUrl.host !== (request.headers.get("x-forwarded-host") ?? url.host)
  )
    return undefined;
  const origin = publicUrl.origin;
  const id = artifactPreviewID(request.url);
  if (!origin || !id) return undefined;
  const p = await fetchLinkPreview(request, id);
  if (!p) return undefined;
  return new Response(
    request.method === "HEAD" ? null : previewHTML(p, origin, id),
    {
      status: 200,
      headers: {
        "Content-Type": "text/html; charset=utf-8",
        // the same URL answers a person with the sign-in page: never kept by a shared cache
        "Cache-Control": "private, max-age=300",
        Vary: "User-Agent",
        "X-Robots-Tag": "noindex, nofollow",
      },
    },
  );
}
