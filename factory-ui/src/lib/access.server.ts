import { auditLog } from "@/lib/audit-log";
import { sanitizePathname } from "@/lib/audit-sanitize";
import { gateIdentity } from "@/lib/gate-session.server";

/** Who sent a request: the address and place Vercel saw, the client name, and the id of the Vercel log line. */
function caller(request: Request) {
  const ip =
    request.headers.get("x-forwarded-for")?.split(",")[0]?.trim() ?? null;
  return {
    ip,
    client_ip: ip,
    client_name: request.headers.get("user-agent")?.slice(0, 256) ?? null,
    vercel_id: request.headers.get("x-vercel-id") ?? null,
    country: request.headers.get("x-vercel-ip-country") ?? null,
    city: request.headers.get("x-vercel-ip-city") ?? null,
  };
}

export async function logPageVisit(request: Request, path: string) {
  const identity = await gateIdentity(request);
  if (!identity || identity === "unavailable" || identity.state !== "ok")
    return;
  auditLog({
    event: "dashboard.access",
    email: identity.email,
    session_id: null,
    // Sanitized: /c/<email> would otherwise put a customer address in Datadog.
    path: sanitizePathname(path),
    method: "GET",
    status: null,
    ...caller(request),
  });
}
