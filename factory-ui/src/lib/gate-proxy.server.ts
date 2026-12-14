import { isIP } from "node:net";
import { gateApi } from "./factory-auth";

const sessionCookie = "__Host-factory-session";
const oidcHeader = "x-vercel-oidc-token";
const forwardedHeaders = [
  "accept",
  "content-type",
  "origin",
  "sec-fetch-site",
  "user-agent",
  "range",
  "last-event-id",
  "if-none-match",
  "if-modified-since",
  "if-match",
  "if-unmodified-since",
  "if-range",
  "x-factory-answer", // a phone answer signature, checked by the gate (factory-gate/phone.go)
];

function connectionHeaders(headers: Headers) {
  return new Set(
    (headers.get("connection") ?? "")
      .split(",")
      .map((name) => name.trim().toLowerCase()),
  );
}

export function gateRequestHeaders(
  request: Request,
  token: string | undefined,
  vercel: boolean,
  pathname = new URL(request.url).pathname,
) {
  const incoming = request.headers;
  const connection = connectionHeaders(incoming);
  const headers = new Headers({
    "accept-encoding": "identity",
  });
  if (token) headers.set(oidcHeader, token);
  for (const name of forwardedHeaders) {
    const value = incoming.get(name);
    if (value !== null && !connection.has(name)) headers.set(name, value);
  }
  if (
    pathname.startsWith(`${gateApi}/v1/`) &&
    !connection.has("authorization")
  ) {
    const authorization = incoming.get("authorization");
    if (authorization !== null) headers.set("authorization", authorization);
  }
  if (vercel) {
    for (const name of ["x-vercel-forwarded-for", "x-real-ip"]) {
      const address = incoming.get(name);
      if (
        address &&
        !address.includes("%") &&
        isIP(address) &&
        !connection.has(name)
      ) {
        headers.set("x-real-ip", address);
        break;
      }
    }
    for (const name of ["x-vercel-ip-country", "x-vercel-ip-city"]) {
      const value = incoming.get(name);
      if (value && !connection.has(name)) headers.set(name, value);
    }
  }
  if (!connection.has("cookie")) {
    const cookies = (incoming.get("cookie") ?? "")
      .split(";")
      .map((cookie) => cookie.trim())
      .filter((cookie) => cookie.startsWith(`${sessionCookie}=`));
    if (cookies.length === 1) headers.set("cookie", cookies[0]);
  }
  return headers;
}

function gateResponse(upstream: Response) {
  const headers = new Headers(upstream.headers);
  for (const name of [
    ...connectionHeaders(headers),
    "connection",
    "keep-alive",
    "proxy-authenticate",
    "proxy-authorization",
    "proxy-connection",
    "te",
    "trailer",
    "transfer-encoding",
    "upgrade",
    oidcHeader,
    "x-factory-edge-key",
  ])
    if (name) headers.delete(name);
  if (headers.has("content-encoding")) {
    headers.delete("content-encoding");
    headers.delete("content-length");
  }
  headers.set("Cache-Control", "no-store");
  return new Response(upstream.body, {
    status: upstream.status,
    statusText: upstream.statusText,
    headers,
  });
}

type GateTarget = { path?: string; signal?: AbortSignal };

export async function proxyGate(
  request: Request,
  { path, signal = request.signal }: GateTarget = {},
  send: typeof fetch = fetch,
): Promise<Response> {
  const vercel = process.env.VERCEL === "1";
  try {
    const base = new URL(process.env.FACTORY_GATE_URL ?? "");
    const local =
      !vercel &&
      base.protocol === "http:" &&
      (base.hostname === "127.0.0.1" || base.hostname === "[::1]");
    if (
      (!local && base.protocol !== "https:") ||
      base.username ||
      base.password ||
      base.pathname !== "/" ||
      base.search ||
      base.hash
    )
      throw new Error();
    const token = local
      ? undefined
      : (vercel && request.headers.get(oidcHeader)) ||
        process.env.VERCEL_OIDC_TOKEN?.trim();
    if (!local && !token)
      return new Response(
        "Factory gate unavailable: Vercel OIDC token missing",
        {
          status: 503,
          headers: { "Cache-Control": "no-store" },
        },
      );
    const incoming = new URL(request.url);
    const target = new URL(path ?? incoming.pathname + incoming.search, base);
    if (
      target.origin !== base.origin ||
      !target.pathname.startsWith(`${gateApi}/`)
    )
      return new Response(null, {
        status: 404,
        headers: { "Cache-Control": "no-store" },
      });
    const body = path ? null : request.body;
    const headers = gateRequestHeaders(request, token, vercel, target.pathname);
    const host = request.headers.get("host") || incoming.host || "localhost";
    headers.set("x-factory-origin", `https://${host}`);
    const init: RequestInit & { duplex?: "half" } = {
      method: path ? "GET" : request.method,
      headers,
      redirect: "manual",
      cache: "no-store",
      signal,
      ...(body && { body, duplex: "half" }),
    };
    return gateResponse(await send(target, init));
  } catch {
    return new Response("Factory gate unavailable", {
      status: 502,
      headers: { "Cache-Control": "no-store" },
    });
  }
}
