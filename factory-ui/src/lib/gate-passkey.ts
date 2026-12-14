import { gateApi } from "./factory-auth";
import { checkGateSession } from "./gate-session";
import { creationOptions, credentialJSON, requestOptions } from "./passkey";

export class GateRequestError extends Error {
  constructor(
    message: string,
    readonly status: number,
  ) {
    super(message);
  }
}

export async function gateRequest(path: string, init?: RequestInit) {
  const response = await fetch(`${gateApi}${path}`, {
    cache: "no-store",
    ...init,
  });
  if (response.ok) return response;
  if (response.status === 401) checkGateSession();
  const body = (await response.text()).trim();
  throw new GateRequestError(
    body.length > 0 && body.length <= 160 && !body.startsWith("<")
      ? body
      : "The Factory could not complete that request. Try again.",
    response.status,
  );
}

export function gatePost(path: string, body?: unknown) {
  return gateRequest(path, {
    method: "POST",
    ...(body !== undefined && {
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    }),
  });
}

function credentials() {
  if (typeof PublicKeyCredential === "undefined" || !navigator.credentials)
    throw new Error("This browser cannot use passkeys.");
  return navigator.credentials;
}

function chosen(credential: Credential | null) {
  if (!(credential instanceof PublicKeyCredential))
    throw new Error("No passkey was selected.");
  return credentialJSON(credential);
}

/** One touch at a time: a second press while the browser's sheet is open joins the first. */
function singleFlight<Args extends unknown[]>(
  run: (...args: Args) => Promise<void>,
) {
  let pending: Promise<void> | undefined;
  return (...args: Args) =>
    (pending ??= run(...args).finally(() => {
      pending = undefined;
    }));
}

async function getAssertion(begin: string, hints?: string[]) {
  const store = credentials();
  const { flow, publicKey } = await (await gatePost(begin)).json();
  const credential = await store.get({
    publicKey: { ...requestOptions(publicKey), ...(hints && { hints }) },
  });
  return { flow, credential: chosen(credential) };
}

// A touch bound to the signed-in session (step-ups): it confirms that session's owner and never makes a new session.
export const passkeyLogin = singleFlight(async () => {
  const { credential } = await getAssertion("/passkey/login/begin");
  await gatePost("/passkey/login/finish", credential);
});

export async function passkeyRegister(name?: string) {
  const store = credentials();
  const query = name ? `?${new URLSearchParams({ name })}` : "";
  const { publicKey } = await (
    await gatePost(`/passkey/register/begin${query}`)
  ).json();
  const credential = await store.create({
    publicKey: creationOptions(publicKey),
  });
  await gatePost("/passkey/register/finish", chosen(credential));
}

// Sign-in is one touch with no session first: the browser offers any Factory passkey it holds (phone: one on a nearby
// phone) and the gate finds whose it is (factory-gate signin.go).
export const passkeySignIn = singleFlight(async (phone = false) => {
  const assertion = await getAssertion(
    "/passkey/signin/begin",
    phone ? ["hybrid"] : undefined,
  );
  await gatePost("/passkey/signin/finish", assertion);
});

export function gateError(error: unknown) {
  if (
    error instanceof Error &&
    ["NotAllowedError", "AbortError"].includes(error.name)
  )
    return "The passkey request was cancelled or timed out. Try again.";
  return error instanceof GateRequestError
    ? error.message
    : "Could not complete the request. Try again.";
}
