import { gateApi } from "./factory-auth";
import { proxyGate } from "./gate-proxy.server";
import type { GateIdentity, GateSession } from "./gate-session";

const identities = new WeakMap<Request, Promise<GateIdentity>>();

export function gateIdentity(request: Request) {
  const known = identities.get(request);
  if (known) return known;
  const current = readIdentity(request);
  identities.set(request, current);
  return current;
}

async function readIdentity(request: Request): Promise<GateIdentity> {
  try {
    const response = await proxyGate(request, {
      path: `${gateApi}/session`,
      signal: AbortSignal.any([request.signal, AbortSignal.timeout(3000)]),
    });
    if (response.status === 401) return null;
    if (response.ok) {
      const identity = (await response.json()) as GateSession;
      if (identity.email && ["ok", "passkey_needed"].includes(identity.state))
        return identity;
    }
  } catch {}
  return "unavailable";
}
