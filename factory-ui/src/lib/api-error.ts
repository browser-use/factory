// Turn a failed admin-API response into something a metric card can show.
//
// Gateways in front of the backend answer 5xx with an HTML error page, not
// JSON. Using that body as the message rendered a whole HTML document inside
// every card and chart on the page.

const MAX_BODY_CHARS = 200;

/** GET/HEAD have no side effects, so a lost response is safe to retry. For
 *  anything else the request may already have applied: admin credit grants
 *  have no idempotency key, and retrying one can pay a customer twice. */
export function isSafeMethod(method?: string): boolean {
  return !method || method === "GET" || method === "HEAD";
}

function statusMessage(
  status: number,
  statusText: string,
  safeToRetry: boolean,
): string {
  const unresolved =
    "The server did not answer, so it is unknown whether this applied — " +
    "check before retrying.";
  if (status === 504) {
    return safeToRetry
      ? "Timed out (504) — the query took too long. Try a shorter time range."
      : `Timed out (504). ${unresolved}`;
  }
  if (status === 502 || status === 503) {
    return safeToRetry
      ? `The API is unavailable (${status}). Try again in a moment.`
      : `The API is unavailable (${status}). ${unresolved}`;
  }
  return `API request failed: ${statusText || status}`;
}

/** True for markup or a serialized object — neither reads as a message. */
function isStructured(body: string): boolean {
  return /^[<{[]/.test(body);
}

/** Fallback message for an error body, used unless the caller finds a `detail`
 *  to unpack. Structured, empty, or card-busting bodies yield the status. */
export function describeErrorBody(
  body: string,
  status: number,
  statusText: string,
  safeToRetry: boolean,
): string {
  const plain = body.trim();
  if (!plain || isStructured(plain) || plain.length > MAX_BODY_CHARS) {
    return statusMessage(status, statusText, safeToRetry);
  }
  return plain;
}

// Browsers clamp timers above 2^31-1 ms to 1 ms, so long waits are capped at five minutes.
const MAX_RETRY_MS = 300_000;

export function retryAfterMs(value: string | null): number | null {
  if (!value?.trim()) return null;
  const header = value.trim();
  if (/^\d+$/.test(header))
    return Math.min(Number(header) * 1000, MAX_RETRY_MS);
  // HTTP dates (IMF-fixdate, RFC 850, asctime) start with a weekday; do not let Date.parse read malformed seconds.
  if (!/^[A-Za-z]{3}(day|sday|nesday|rsday|urday)?,? /.test(header))
    return null;
  const date = Date.parse(header);
  return Number.isFinite(date)
    ? Math.min(Math.max(0, date - Date.now()), MAX_RETRY_MS)
    : null;
}

/** The frontend goes live minutes before its backend, so for about ten minutes after a merge the gateway answers a
 *  read with a 404 (the old build lacks the route) or a 502/503 (tasks swapping), as plain text or an HTML page.
 *  Handled errors are {"detail"} JSON and a computing read sends Retry-After; neither is an update. Writes never
 *  count: they may have applied. */
export function isBackendUpdating(
  status: number,
  safeToRetry: boolean,
  hasDetail: boolean,
  retryAfter: string | null,
): boolean {
  if (!safeToRetry || hasDetail || retryAfter) return false;
  return status === 404 || status === 502 || status === 503;
}

export const BACKEND_UPDATING_MESSAGE = "Updating the dashboard backend...";

/** How long a read keeps retrying while the backend updates: a deploy takes about ten minutes. */
const BACKEND_UPDATING_MS = 12 * 60_000;

export const updatingDelayMs = (failures: number) =>
  Math.min(2_000 * 2 ** failures, 30_000);

/** The retries that add up to BACKEND_UPDATING_MS of backoff. */
export const UPDATING_RETRIES = (() => {
  let n = 0;
  for (let t = 0; t < BACKEND_UPDATING_MS; n++) t += updatingDelayMs(n);
  return n;
})();
