// Lightweight, fire-and-forget audit logging for the admin dashboard.
//
// The dashboard has no Vercel -> Datadog log drain, so bare console.log never
// reaches Datadog. This posts structured audit events straight to the Datadog
// Logs intake API (the same intake host used for the GitHub audit stream) so
// login/access events are queryable and alertable.
//
// It is intentionally best-effort: a logging failure must never break a request
// or a sign-in. Errors are swallowed (after a console.warn) and the POST is not
// awaited by callers.

import { waitUntil } from "@vercel/functions";

const DD_API_KEY = process.env.DD_API_KEY;
// US5 intake host. Override via DD_LOGS_INTAKE_URL if the site ever changes.
const DD_INTAKE_URL =
  process.env.DD_LOGS_INTAKE_URL ??
  "https://http-intake.logs.us5.datadoghq.com/api/v2/logs";

type AuditEvent = {
  event: string;
  email?: string | null;
  [key: string]: unknown;
};

// Build a concise, human-readable summary for Datadog's `message` field. Datadog
// treats `message` as the log's primary content — it's what renders in the log
// stream, what full-text search indexes, and what pattern clustering groups on.
// Without it these events show as blank rows and are awkward to search, so we
// always set it (the structured fields are still attached for faceted queries).
function buildMessage(payload: AuditEvent): string {
  const who = payload.email ?? "unknown";
  const where = typeof payload.path === "string" ? ` ${payload.path}` : "";
  return `[admin-dashboard] ${payload.event} ${who}${where}`;
}

export function auditLog(payload: AuditEvent): void {
  const enriched = {
    ...payload,
    message: buildMessage(payload),
    service: "admin-dashboard",
    ddsource: "admin-dashboard",
    env: process.env.VERCEL_ENV ?? "development",
    ts: new Date().toISOString(),
  };

  // Always mirror to stdout (visible in Vercel runtime logs) as a fallback.
  console.log(JSON.stringify(enriched));

  if (!DD_API_KEY) {
    return;
  }

  // Not awaited by callers, but the platform still has to be told to wait: on
  // Vercel the invocation can be frozen the moment the handler returns, and an
  // un-awaited fetch dies with it. That would lose the event silently, which is
  // the one failure this file cannot have — there is no log drain behind it.
  const shipped = fetch(DD_INTAKE_URL, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      "DD-API-KEY": DD_API_KEY,
    },
    body: JSON.stringify(enriched),
  })
    .then((res) => {
      if (!res.ok) throw new Error(`Datadog intake answered ${res.status}`);
    })
    .catch((err) => {
      console.warn("audit-log: failed to ship to Datadog", err);
    });

  try {
    // Keeps the invocation alive until the write lands.
    waitUntil(shipped);
  } catch {
    // Outside a request scope (tests, scripts) `waitUntil` may throw; the promise is
    // still running, and there is no invocation to be frozen.
    void shipped;
  }
}
