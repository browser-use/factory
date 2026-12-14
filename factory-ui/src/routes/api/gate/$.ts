import { createFileRoute } from "@tanstack/react-router";
import { gateApi } from "@/lib/factory-auth";
import { proxyGate } from "@/lib/gate-proxy.server";

function forward({ request }: { request: Request }) {
  if (new URL(request.url).pathname === `${gateApi}/unavailable`)
    return new Response(null, { status: 404 });
  return proxyGate(request);
}

export const Route = createFileRoute("/api/gate/$")({
  server: {
    handlers: {
      GET: forward,
      HEAD: forward,
      POST: forward,
      PATCH: forward,
      PUT: forward,
      DELETE: forward,
      OPTIONS: forward,
    },
  },
});
