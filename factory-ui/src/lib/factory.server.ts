import type { QueryClient } from "@tanstack/react-query";
import { getRequest } from "@tanstack/react-start/server";
import {
  type ArtifactQuery,
  artifactKey,
  artifactsPath,
  normalizeArtifacts,
} from "@/lib/artifacts";
import {
  DEFAULT_DOC,
  docFileKey,
  docsKey,
  docsPath,
  normalizeDocs,
} from "@/lib/docs";
import { dashboardKey, factoryCacheScope } from "@/lib/dashboard-scope";
import { factoryApiUrl } from "@/lib/factory-auth";
import { proxyGate } from "@/lib/gate-proxy.server";
import { gateIdentity } from "@/lib/gate-session.server";
import {
  normalizeSlackLog,
  type SlackQuery,
  slackKey,
  slackPath,
} from "@/lib/slack-log";
import {
  type IssueQuery,
  issueKey,
  issueParams,
  overviewKey,
  overviewParams,
  shippedKey,
  shippedSince,
} from "./factory";
import type { LeadSegment } from "./front-desk";

/** A data read for the HTML, as JSON or text, with the reader's cache key; nothing when it fails or exceeds budget. */
async function read(path: string, budget: number, text = false) {
  const request = getRequest();
  const api = factoryApiUrl(path);
  if (!api) return undefined;
  try {
    const identity = await gateIdentity(request);
    if (!identity || identity === "unavailable" || identity.state !== "ok")
      return undefined;
    const res = await proxyGate(request, {
      path: api,
      signal: AbortSignal.timeout(budget),
    });
    if (!res.ok) return undefined;
    const body: unknown = text ? await res.text() : await res.json();
    return { body, scope: dashboardKey(factoryCacheScope(identity.email)) };
  } catch {
    return undefined;
  }
}

/** Caches a gate read for the HTML when it answers in budget (ms); otherwise the page fetches it. */
async function fill(
  qc: QueryClient,
  path: string,
  key: readonly unknown[],
  shape: (body: unknown) => unknown = (body) => body,
  budget = 500,
) {
  const got = await read(path, budget);
  try {
    if (got) qc.setQueryData([...got.scope, ...key], shape(got.body));
  } catch {} // a malformed answer is left for the page to fetch
}

/** The Shipped page's one read: the copy the Stats strip reads too. */
export const fillShipped = (qc: QueryClient, since = shippedSince()) =>
  fill(
    qc,
    `/admin/factory/shipped?${new URLSearchParams({ since })}`,
    shippedKey(since),
  );

async function hasAdminSession() {
  const identity = await gateIdentity(getRequest());
  return (
    identity &&
    identity !== "unavailable" &&
    identity.state === "ok" &&
    identity.admin
  );
}

export const fillOverview = async (
  qc: QueryClient,
  segment: LeadSegment,
  since = shippedSince(),
) => {
  if (!(await hasAdminSession())) return;
  await Promise.all([
    fill(
      qc,
      `/admin/factory/overview?${overviewParams(segment)}`,
      overviewKey(segment),
    ),
    fill(qc, "/admin/factory/now", ["factory", "now"]),
    fill(
      qc,
      `/admin/factory/shipped?${new URLSearchParams({ since })}`,
      shippedKey(since),
    ),
    fill(
      qc,
      `/admin/factory/front-desk/live/spend?days=30&segment=${segment}`,
      ["factory", "spend", segment, "30"],
    ),
  ]);
};

export const fillIssues = (qc: QueryClient, q: IssueQuery) =>
  fill(qc, `/admin/issues?${issueParams(q)}`, issueKey(q));

export const fillSlackLog = async (qc: QueryClient, q: SlackQuery) => {
  if (await hasAdminSession())
    await fill(qc, slackPath(q), slackKey(q), normalizeSlackLog);
};

export const fillArtifacts = (qc: QueryClient, q: ArtifactQuery) =>
  fill(qc, artifactsPath(q), artifactKey(q), normalizeArtifacts);

// The Docs page is nothing without its list and the open doc, so the HTML waits longer for them rather than arrive
// saying Loading: the list, then the doc at the list's version. A
// template page opens in the viewer instead, so only Markdown is read here.
export async function fillDocs(qc: QueryClient, path = DEFAULT_DOC) {
  const list = await read(docsPath, 3000);
  if (!list) return;
  const docs = normalizeDocs(list.body);
  qc.setQueryData([...list.scope, ...docsKey], docs);
  if (!path.endsWith(".md")) return;
  const q = new URLSearchParams(
    docs.version ? { path, v: docs.version } : { path },
  );
  const file = await read(`${docsPath}/file?${q}`, 3000, true);
  if (file)
    qc.setQueryData(
      [...file.scope, ...docFileKey(path, docs.version)],
      String(file.body),
    );
}
