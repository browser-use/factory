import { gateApi } from "./factory-auth";

export type GateSession = {
  email: string;
  name: string;
  admin: boolean;
  state: "ok" | "passkey_needed";
  expires: string;
  has_passkey: boolean;
  can_register: boolean;
  enrolment_closed: boolean;
  // false when the gate signs people in with one-time links instead of Google
  google?: boolean;
};

export type GateIdentity = GateSession | "unavailable" | null;

// A person with a passkey always gets the one-touch sign-in screen, whatever Google or gate cookies remain.
export function gateScreen(identity: GateIdentity) {
  if (identity === "unavailable") return "unavailable";
  if (identity?.state === "ok") return "ready";
  if (!identity || identity.has_passkey) return "signin";
  if (identity.can_register) return "first";
  return identity.enrolment_closed ? "approval" : "reauth";
}

export function gateReturnPath(raw?: string) {
  const base = "https://factory.invalid";
  if (!raw?.startsWith("/") || /^\/[/\\]/.test(raw) || /[\\\0\r\n\t]/.test(raw))
    return "/factory";
  try {
    const url = new URL(raw, base);
    const path = decodeURIComponent(url.pathname);
    if (
      url.origin === base &&
      !path.includes("//") &&
      !/[\\\0\r\n\t]/.test(path) &&
      !/^\/(auth|api|_serverFn)(\/|$)/.test(path)
    )
      return url.pathname + url.search + url.hash;
  } catch {}
  return "/factory";
}

const returnHashKey = "factory-gate-return-hash";

// Each sign-in replaces what an earlier, abandoned one stored, so a stale fragment never comes back.
export function saveGateReturnHash(
  hash: string,
  storage?: Pick<Storage, "setItem" | "removeItem">,
) {
  try {
    const store = storage ?? sessionStorage;
    if (hash.startsWith("#")) store.setItem(returnHashKey, hash);
    else store.removeItem(returnHashKey);
  } catch {}
}

export function restoreGateReturnHash(
  destination: string,
  storage?: Pick<Storage, "getItem" | "removeItem">,
) {
  try {
    const store = storage ?? sessionStorage;
    const hash = store.getItem(returnHashKey);
    store.removeItem(returnHashKey);
    if (!destination.includes("#") && hash?.startsWith("#"))
      return destination + hash;
  } catch {}
  return destination;
}

let checking = false;

/** The one place an open Factory page learns its session ended: a read the gate answered 401 (api.ts), a stream that
 * dropped (front-desk-stream.ts) and the tab coming back into view (__root.tsx) each ask the gate, and a session that
 * no longer stands opens the one-touch sign-in at once, which returns here after. A gate that can't be reached is left
 * to the page's own reconnect notice. */
export function checkGateSession() {
  if (
    checking ||
    typeof window === "undefined" ||
    location.pathname.startsWith("/auth")
  )
    return;
  checking = true;
  fetch(`${gateApi}/session`, {
    cache: "no-store",
    signal: AbortSignal.timeout(5000),
  })
    .then(async (r) => {
      if (r.status !== 401 && !(r.ok && (await r.json()).state !== "ok"))
        return;
      const { pathname, search, hash } = location;
      const back = new URLSearchParams({
        callbackUrl: pathname + search + hash,
      });
      location.assign(`/auth/gate?${back}`);
    })
    .catch(() => {})
    .finally(() => {
      checking = false;
    });
}
