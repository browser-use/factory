import { type Explainer, normalizeExplainers } from "@/lib/explainer-list";
import type { Activity } from "@/components/factory/TokenMeter";
import type {
  EndReason,
  TurnTiming,
  VoiceOpening,
  VoicePending,
} from "@/components/factory/voiceCall";
import type { Layout } from "@/lib/front-desk-layout";
import { noteSent } from "@/lib/sent-today";
import {
  type Artifact,
  type ArtifactPage,
  type ArtifactQuery,
  artifactPath,
  artifactsPath,
  normalizeArtifact,
  normalizeArtifacts,
} from "@/lib/artifacts";
import { type DocList, docFileUrl, docsPath, normalizeDocs } from "@/lib/docs";
import { type Note, normalizeNote, notesPath } from "@/lib/notes";
import {
  normalizeSlackLog,
  type SlackLog,
  type SlackQuery,
  slackPath,
} from "@/lib/slack-log";
import { requestSignal } from "./request-signal";
import { factoryApiUrl } from "./factory-auth";
import { checkGateSession } from "./gate-session";
import {
  BACKEND_UPDATING_MESSAGE,
  describeErrorBody,
  isBackendUpdating,
  isSafeMethod,
} from "./api-error";
import type {
  Issue,
  IssueBody,
  IssueList,
  FactoryOverview,
  IssueFlow,
  IssuesNow,
  IssueWaits,
  Shipped,
  IssueState,
  Severity,
} from "./factory";
import {
  type Conversation,
  type FactorySwitch,
  type FrontDeskAlerts,
  type AIUsage,
  type AccountLogin,
  type AccountProvider,
  type FrontDeskNotifications,
  type FrontDeskDesks,
  deskParams,
  type FrontDeskStatus,
  type FrontDeskTasks,
  taskRows,
  type DoneTasksPage,
  DONE_PAGE,
  PAGE_SIZE,
  conversationParams,
  normalizeAlerts,
  normalizeAIUsage,
  accountLoginsPath,
  aiOrderPath,
  deskAccountsPath,
  normalizeDeskAccounts,
  type DeskAccount,
  aiRemovePath,
  normalizeAccountLogin,
  normalizeNotifications,
  normalizeConversation,
  normalizeStatus,
  normalizeSwitch,
  normalizeTasks,
  type ApprovalAnswer,
  type FrontDeskApprovals,
  approvalAnswerUrl,
  approvalShareUrl,
  approvalTakeBackUrl,
  type CardChat,
  cardChatUrl,
  normalizeApprovals,
  type Step,
  type LeadSegment,
  type SpendRange,
  type SpendReport,
  type DecidedReport,
  type IncidentsReport,
} from "./front-desk";

// Same-origin backend calls route to Go, which verifies the NextAuth cookie.
// Admin keys remain server-only and must never enter the browser bundle.

export type SideChatMessage = {
  role: "user" | "assistant";
  text: string;
  at: string;
  /** What the person attached, on this device. */
  files?: File[];
  /** What was attached, as the service kept it (its name only), read back after a refresh. */
  saved?: { name: string; size: number; type: string }[];
  steps?: Step[];
  /** A press that went to the main chat, not to the side chat. */
};

const DEFAULT_REQUEST_TIMEOUT_MS = 120_000; // 120 seconds

/** What can be done to a queued message: new text, delete it, send it now, or move it in the queue. */
export type QueuedChange =
  | { text: string }
  | "delete"
  | "steer"
  | "up"
  | "down";

/** How a request failed: the page cancelled it (abort), it passed its own deadline (timeout), no answer came
 * (network), or the backend answered with an error (http). */
export type FailureKind = "abort" | "timeout" | "network" | "http";

export function failureKind(reason: unknown): FailureKind {
  if (reason instanceof ApiError) return reason.timedOut ? "timeout" : "http";
  if (reason instanceof DOMException && reason.name === "AbortError")
    return "abort";
  return "network";
}

export class ApiError extends Error {
  constructor(
    message: string,
    public readonly status: number,
    public readonly retryAfter: string | null = null,
    /** The backend is mid-deploy; a read is worth retrying for minutes. */
    public readonly updating = false,
    /** The page stopped waiting at its own deadline; no answer came. */
    public readonly timedOut = false,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

/** How often an open card notifies its person again. */
export type CardReminders = "hour" | "4h" | "day" | "never";
/** OpenAI's voices for GPT-Live calls, as the service accepts them (jobs/frontdesk-service/voice_choice.go). */
export const GPT_LIVE_VOICES = [
  "alloy",
  "ash",
  "ballad",
  "cedar",
  "coral",
  "echo",
  "marin",
  "sage",
  "shimmer",
  "verse",
] as const;
export type GptLiveVoice = (typeof GPT_LIVE_VOICES)[number];
export type VoiceSettings = {
  engine: string;
  chat_context: boolean;
  voice: GptLiveVoice;
};
export type VoiceCatchup = { due: boolean; away_hours: number; text: string };
class ApiService {
  private async request<T>(
    endpoint: string,
    options?: RequestInit & {
      timeoutMs?: number;
      /** Statuses the caller handles as an answer, such as a 404 that means "none": thrown as usual, never logged. */
      expected?: number[];
    },
  ): Promise<T> {
    const url = factoryApiUrl(endpoint);
    if (!url)
      throw new ApiError(
        "This feature is not available in Factory gate mode.",
        501,
        null,
        false,
      );
    const timeoutMs = options?.timeoutMs ?? DEFAULT_REQUEST_TIMEOUT_MS;

    const signal = requestSignal(timeoutMs, options?.signal);

    try {
      const response = await fetch(url, {
        ...options,
        signal,
        headers: {
          // a FormData body sets its own type, with the multipart boundary
          ...(options?.body instanceof FormData
            ? {}
            : { "Content-Type": "application/json" }),
          ...options?.headers,
        },
      });

      if (!response.ok) {
        if (response.status === 401) checkGateSession();
        const errorText = await response.text();
        if (!options?.expected?.includes(response.status))
          console.error(
            "API request failed:",
            response.status,
            response.statusText,
            errorText,
          );

        let errorMessage = describeErrorBody(
          errorText,
          response.status,
          response.statusText,
          isSafeMethod(options?.method),
        );
        let hasDetail = false;
        try {
          // Go answers {"detail": "..."} for every handled error.
          const { detail } = JSON.parse(errorText);
          if (typeof detail === "string") {
            errorMessage = detail;
            hasDetail = true;
          }
        } catch {
          // Not JSON: errorMessage already holds the body-or-status fallback.
        }

        const retryAfter = response.headers?.get("Retry-After") ?? null;
        const updating = isBackendUpdating(
          response.status,
          isSafeMethod(options?.method),
          hasDetail,
          retryAfter,
        );
        throw new ApiError(
          updating ? BACKEND_UPDATING_MESSAGE : errorMessage,
          response.status,
          retryAfter,
          updating,
        );
      }

      // 204 No Content has an empty body — calling response.json() throws.
      if (response.status === 204) {
        return undefined as T;
      }

      const data = await response.json();
      return data;
    } catch (err) {
      if (options?.signal?.aborted) throw options.signal.reason;
      if (
        err instanceof DOMException &&
        (err.name === "AbortError" || err.name === "TimeoutError")
      ) {
        throw new ApiError(
          `Request timed out after ${timeoutMs / 1000}s: ${endpoint}`,
          504,
          null,
          false,
          true,
        );
      }
      throw err;
    }
  }

  async getIssues(
    q: URLSearchParams,
    signal?: AbortSignal,
  ): Promise<IssueList> {
    return this.request(`/admin/issues?${q}`, { signal });
  }

  async getFactoryOverview(
    q: URLSearchParams,
    signal?: AbortSignal,
  ): Promise<FactoryOverview> {
    return this.request(`/admin/factory/overview?${q}`, { signal });
  }

  async getFactoryNow(signal?: AbortSignal): Promise<IssuesNow> {
    return this.request("/admin/factory/now", { signal });
  }

  async getFactoryIssueFlow(signal?: AbortSignal): Promise<IssueFlow> {
    return this.request("/admin/factory/issue-flow", { signal });
  }

  async getFrontDeskIssueWaits(signal?: AbortSignal): Promise<IssueWaits> {
    return this.request("/admin/factory/front-desk/live/issue-waits", {
      signal,
    });
  }

  /** The changes since a day, or with a month (2026-10), those merged in that month. */
  async getFactoryShipped(
    read: { since: string } | { month: string },
    signal?: AbortSignal,
  ): Promise<Shipped> {
    return this.request(`/admin/factory/shipped?${new URLSearchParams(read)}`, {
      signal,
    });
  }

  /** Without a segment, both sides together. */
  async getFrontDeskSpend(
    range: SpendRange,
    segment: LeadSegment | null,
    signal?: AbortSignal,
  ): Promise<SpendReport> {
    const q = new URLSearchParams({ days: range });
    if (segment) q.set("segment", segment);
    return this.request(`/admin/factory/front-desk/live/spend?${q}`, {
      signal,
    });
  }

  async getFrontDeskDecided(signal?: AbortSignal): Promise<DecidedReport> {
    return this.request("/admin/factory/front-desk/live/decided", { signal });
  }

  async getFrontDeskIncidents(signal?: AbortSignal): Promise<IncidentsReport> {
    return this.request("/admin/factory/front-desk/live/incidents", {
      signal,
    });
  }

  async getFrontDeskDesks(signal?: AbortSignal): Promise<FrontDeskDesks> {
    return this.request("/admin/factory/front-desk/desks", { signal });
  }

  /** The viewer's saved layout, or the saved layout of the owner of a desk they can open. */
  async getFrontDeskLayout(
    signal?: AbortSignal,
    desk?: string,
  ): Promise<{ layout: unknown }> {
    return this.request(
      `/admin/factory/front-desk/layout${desk ? `?${deskParams(desk)}` : ""}`,
      { signal },
    );
  }

  async saveFrontDeskLayout(layout: Layout): Promise<{ layout: unknown }> {
    return this.request("/admin/factory/front-desk/layout", {
      method: "POST",
      body: JSON.stringify({ layout }),
    });
  }

  /** This reads the person's loop desks with their schedules and progress. */
  async getFrontDeskDeskProgress(signal?: AbortSignal): Promise<unknown> {
    return this.request("/admin/factory/front-desk/desks/progress", { signal });
  }

  /** The factory's exe.dev machines for the Machines page (task machines-page); the user’s only. */
  async getFrontDeskMachines(signal?: AbortSignal): Promise<unknown> {
    return this.request("/admin/factory/front-desk/machines", { signal });
  }

  /** Output tokens per minute of every LLM call in the factory, the last hour. */
  async getFrontDeskActivity(signal?: AbortSignal): Promise<Activity> {
    // the best day of points counts days in the viewer's time zone (minutes east of UTC)
    const tzo = -new Date().getTimezoneOffset();
    return this.request(`/admin/factory/front-desk/live/activity?tzo=${tzo}`, {
      signal,
    });
  }

  async getFrontDeskStatus(signal?: AbortSignal): Promise<FrontDeskStatus> {
    return normalizeStatus(
      await this.request("/admin/factory/front-desk/status", { signal }),
    );
  }

  // the service lists every task the viewer may see, whichever desk is on screen; open: only the ones not finished
  async getFrontDeskTasks(
    signal?: AbortSignal,
    open = false,
  ): Promise<FrontDeskTasks> {
    return normalizeTasks(
      await this.request(
        `/admin/factory/front-desk/live/tasks${open ? "?open=1" : ""}`,
        { signal },
      ),
    );
  }

  /** One task, when the viewer may see it: none is an empty list. */
  async getFrontDeskTask(
    id: string,
    signal?: AbortSignal,
  ): Promise<FrontDeskTasks> {
    return normalizeTasks(
      await this.request(
        `/admin/factory/front-desk/live/tasks?${new URLSearchParams({ id })}`,
        { signal },
      ),
    );
  }

  /** One page of the finished tasks, newest finished first: the Done folder loads them as it scrolls. */
  async getFrontDeskDoneTasks(
    offset: number,
    signal?: AbortSignal,
  ): Promise<DoneTasksPage> {
    const q = new URLSearchParams({
      done: "1",
      offset: String(offset),
      limit: String(DONE_PAGE),
    });
    const body = await this.request(
      `/admin/factory/front-desk/live/tasks?${q}`,
      { signal },
    );
    const { total } = body as { total?: unknown };
    return {
      offset,
      total: typeof total === "number" ? total : 0,
      // newest finished first, as the service pages them; the open list's priority order would shuffle each page
      tasks: taskRows(body),
    };
  }

  /** Where an --fyi report sits, by the id `ask --fyi` printed: its task, its chat line and its desk; 404 when no report
   * the viewer may read has it. */
  async getFrontDeskReport(
    ts: string,
  ): Promise<{ task: string; id: string; desk: string }> {
    return this.request(
      `/admin/factory/front-desk/reports/${encodeURIComponent(ts)}`,
      // a card link that is no report's: the page says so itself
      { expected: [404] },
    );
  }

  async getFrontDeskApprovals(
    signal?: AbortSignal,
  ): Promise<FrontDeskApprovals> {
    return normalizeApprovals(
      await this.request("/admin/factory/front-desk/approvals", { signal }),
    );
  }

  /** One page of every file posted for a task, for the Artifacts page. */
  async getFrontDeskArtifacts(
    q: ArtifactQuery,
    signal?: AbortSignal,
  ): Promise<ArtifactPage> {
    return normalizeArtifacts(await this.request(artifactsPath(q), { signal }));
  }

  /** The artifact that holds a file, with every version: what a shared link opens. */
  async getFrontDeskArtifact(
    id: string,
    signal?: AbortSignal,
  ): Promise<Artifact> {
    const body = (await this.request(artifactPath(id), { signal })) as {
      item: Artifact;
    };
    return normalizeArtifact(body.item);
  }

  /** The factory's rules, skills, reference and card templates, for the Docs page. */
  async getFrontDeskDocs(signal?: AbortSignal): Promise<DocList> {
    return normalizeDocs(await this.request(docsPath, { signal }));
  }

  /** One doc's text, at the list's version, so the browser keeps it until the next merge. */
  async getFrontDeskDocFile(
    path: string,
    version: string,
    signal?: AbortSignal,
  ): Promise<string> {
    const res = await fetch(docFileUrl(path, version), { signal });
    if (!res.ok)
      throw new ApiError(`Doc could not be read (${res.status})`, res.status);
    return res.text();
  }

  /** A note's text and time; given the time the page has, only whether it changed since. */
  async getNote(
    path: string,
    modified: string | undefined,
    signal?: AbortSignal,
  ): Promise<Note> {
    const q = new URLSearchParams(modified ? { path, modified } : { path });
    return normalizeNote(
      await this.request(`${notesPath}/file?${q}`, { signal }),
    );
  }

  /** Replaces a note's text; the answer carries its new time. */
  async saveNote(
    path: string,
    text: string,
  ): Promise<{ path: string; modified: string }> {
    return this.request(`${notesPath}/file`, {
      method: "POST",
      body: JSON.stringify({ path, text }),
    });
  }

  /** Every card ever sent, newest first, each with its answer. */
  async getFrontDeskCardHistory(
    signal?: AbortSignal,
  ): Promise<FrontDeskApprovals> {
    return normalizeApprovals(
      await this.request("/admin/factory/front-desk/approvals/all", { signal }),
    );
  }

  /** Hands an open card over to one teammate (a desk id): it leaves the admin's desk and waits on them. */
  async handOverFrontDeskApproval(
    id: string,
    teammate: string,
  ): Promise<{ shared_with: string[] }> {
    return this.request(approvalShareUrl(id), {
      method: "POST",
      body: JSON.stringify({ teammates: [teammate] }),
    });
  }

  /** Takes a handed-over card back onto its own desk. */
  async takeBackFrontDeskApproval(id: string): Promise<{ ok: boolean }> {
    return this.request(approvalTakeBackUrl(id), {
      method: "POST",
      body: JSON.stringify({}),
    });
  }

  async answerFrontDeskApproval(
    id: string,
    answer: ApprovalAnswer,
  ): Promise<{ answered: string }> {
    return this.request(approvalAnswerUrl(id), {
      method: "POST",
      body: JSON.stringify(answer),
      // a Close or File as an issue held for its Undo is sent as the page goes away, and must outlive it
      keepalive: true,
    });
  }

  async refreshFrontDeskStepUp(
    id: string,
  ): Promise<{ url: string } | { approved: true }> {
    return this.request(
      `/admin/factory/front-desk/approvals/${encodeURIComponent(id)}/step-up`,
      { method: "POST", body: "{}" },
    );
  }

  /** The chat beside a card. */
  async getCardChat(id: string, signal?: AbortSignal): Promise<CardChat> {
    return this.request(cardChatUrl(id), { signal });
  }

  /** Words in the chat beside a card: a change request under the signed-in name, never an approval. */
  async sendCardChat(
    id: string,
    text: string,
    files: File[] = [],
  ): Promise<{ answered: string }> {
    if (files.length === 0)
      return this.request(cardChatUrl(id), {
        method: "POST",
        body: JSON.stringify({ text }),
      });
    const form = new FormData();
    form.set("text", text);
    for (const f of files) form.append("files", f, f.name);
    return this.request(cardChatUrl(id), { method: "POST", body: form });
  }

  /** One page of the Slack page: what the factory sent and received; the user only. */
  async getSlackLog(q: SlackQuery, signal?: AbortSignal): Promise<SlackLog> {
    return normalizeSlackLog(await this.request(slackPath(q), { signal }));
  }

  /** The accounts and any usage limits available for Settings. */
  async getFrontDeskAIUsage(signal?: AbortSignal): Promise<AIUsage> {
    return normalizeAIUsage(
      await this.request("/admin/factory/front-desk/ai-usage", { signal }),
    );
  }

  /** Starts a sign-in for a new account; the user only. */
  async startAccountLogin(provider: AccountProvider): Promise<AccountLogin> {
    return normalizeAccountLogin(
      await this.request(accountLoginsPath, {
        method: "POST",
        body: JSON.stringify({ provider }),
      }),
      provider,
    );
  }

  /** Sets the order the router uses one provider's accounts in, first used first; the user only. It names every account
   * of that provider, as the page last read them, so an order from an old list is refused (409). `automatic` (Reset)
   * drops the set order: the router then takes the account whose weekly limit resets soonest first. */
  async setAIAccountOrder(
    provider: AccountProvider,
    accounts: string[],
    automatic = false,
  ): Promise<void> {
    await this.request(aiOrderPath, {
      method: "POST",
      body: JSON.stringify({ provider, accounts, automatic }),
    });
  }

  /** Removes an account from the router: it stops using it now and deletes its saved sign-in; the user only. An account the
   * router no longer lists is refused (409). */
  async removeAIAccount(
    provider: AccountProvider,
    account: string,
  ): Promise<void> {
    await this.request(aiRemovePath, {
      method: "POST",
      body: JSON.stringify({ provider, account }),
    });
  }

  /** Which Claude account each desk runs on; the user only. */
  async getDeskAccounts(
    signal?: AbortSignal,
  ): Promise<{ desks: DeskAccount[] }> {
    return normalizeDeskAccounts(
      await this.request(deskAccountsPath, { signal }),
    );
  }

  /** Saves the account picked for a desk ("" for the top of the list); the desk keeps running as it is until Restart now. */
  async setDeskAccount(desk: string, account: string): Promise<void> {
    await this.request(deskAccountsPath, {
      method: "POST",
      body: JSON.stringify({ desk, account }),
    });
  }

  /** Restart now: the desk restarts in the same chat on its picked account; the user’s press is the approval it needs. */
  async restartDesk(desk: string): Promise<{ restarted: boolean }> {
    const r = await this.request<{ restarted?: unknown }>(
      `${deskAccountsPath}/restart`,
      { method: "POST", body: JSON.stringify({ desk }) },
    );
    // a desk that wasn't running, or an idle one, takes the account at its next start
    return { restarted: r?.restarted !== false };
  }

  /** Where a sign-in stands. */
  async getAccountLogin(
    id: string,
    provider: AccountProvider,
    signal?: AbortSignal,
  ): Promise<AccountLogin> {
    return normalizeAccountLogin(
      await this.request(`${accountLoginsPath}/${encodeURIComponent(id)}`, {
        signal,
      }),
      provider,
    );
  }

  /** Hands the router the code the sign-in page showed; the answer is the sign-in as it then stands. */
  async sendAccountLoginCode(
    id: string,
    provider: AccountProvider,
    code: string,
  ): Promise<AccountLogin> {
    return normalizeAccountLogin(
      await this.request(`${accountLoginsPath}/${encodeURIComponent(id)}`, {
        method: "POST",
        body: JSON.stringify({ code }),
      }),
      provider,
    );
  }

  async getFrontDeskAlerts(signal?: AbortSignal): Promise<FrontDeskAlerts> {
    return normalizeAlerts(
      await this.request("/admin/factory/front-desk/alerts", { signal }),
    );
  }

  /** The viewer's notifications, newest first. Reading them also tells the service the viewer is looking. */
  async getFrontDeskNotifications(
    signal?: AbortSignal,
  ): Promise<FrontDeskNotifications> {
    return normalizeNotifications(
      await this.request("/admin/factory/front-desk/notifications", { signal }),
    );
  }

  async getFrontDeskSwitch(signal?: AbortSignal): Promise<FactorySwitch> {
    return normalizeSwitch(
      await this.request("/admin/factory/front-desk/switch", { signal }),
    );
  }

  async setFrontDeskSwitch(state: "on" | "off"): Promise<FactorySwitch> {
    return normalizeSwitch(
      await this.request("/admin/factory/front-desk/switch", {
        method: "POST",
        body: JSON.stringify({ state }),
      }),
    );
  }

  async getPushKey(): Promise<{ public_key: string }> {
    return this.request("/admin/factory/front-desk/push/key");
  }

  async subscribePush(device: {
    endpoint: string;
    p256dh: string;
    auth: string;
  }): Promise<{ subscribed: boolean }> {
    return this.request("/admin/factory/front-desk/push/subscriptions", {
      method: "POST",
      body: JSON.stringify(device),
    });
  }

  /** Reports a Front desk read to the backend log and the service's health alert: a failing spell began (failed), the
   * "Reconnecting" notice has been on screen for RECONNECT_REPORT_MS (showing), or the reads are back after it showed for
   * ms (ended); read is the read that failed, status its HTTP status and kind how it failed; hidden says the page was
   * in the background at the failure or at any time during the outage. */
  async reportFrontDeskReconnect(report: {
    phase: "failed" | "showing" | "ended";
    ms: number;
    read: string;
    status: number;
    kind?: FailureKind;
    hidden: boolean;
    page: string;
  }): Promise<void> {
    await this.request("/admin/factory/front-desk/reconnected", {
      method: "POST",
      body: JSON.stringify(report),
    });
  }

  /** A one-minute secret for live dictation in the chat box; the browser streams the mic to OpenAI with it. */
  async voiceSession(): Promise<{
    secret: string;
    expires_at: number;
    model: string;
  }> {
    return this.request("/admin/factory/front-desk/voice/session", {
      method: "POST",
      timeoutMs: 10_000,
    });
  }

  voiceCatchup(deskId?: string): Promise<VoiceCatchup> {
    return this.request(
      `/admin/factory/front-desk/voice/catchup?${deskParams(deskId)}`,
      // above Haiku's 90 s, so a slow write still arrives
      { method: "GET", timeoutMs: 120_000 },
    );
  }

  /** What the browser needs to start one voice call on an engine: for GPT-Live, OpenAI's answer to its WebRTC offer; for
   * Gemini 4 Live, a one-use token, the socket and the setup to send. */
  async voiceCall(
    engine: "gpt-live" | "gemini-live",
    sdp?: string,
    deskId?: string,
    chatContext = false,
    call?: string,
    opening?: VoiceOpening,
  ): Promise<{
    engine: string;
    model: string;
    sdp?: string;
    token?: string;
    url?: string;
    setup?: unknown;
    seed?: unknown;
  }> {
    // the call starts with the desk's earlier voice turns, or its recent chat and the desk brief with chatContext
    // (tasks voice-seed-context, voice-context)
    return this.request(
      `/admin/factory/front-desk/voice/call?${deskParams(deskId)}`,
      {
        method: "POST",
        body: JSON.stringify({
          engine,
          ...(sdp ? { sdp } : {}),
          // always said, so a call made while turning the setting off never falls back on the saved layout
          context: chatContext ? "chat" : "voice",
          ...(call ? { call } : {}),
          ...(opening ? { opening } : {}),
        }),
        timeoutMs: 15_000,
      },
    );
  }

  /** Tells the service's call log the call ended, and why (voice_calls.go); sent as the page goes away too. */
  async voiceEnd(
    call: string,
    reason: EndReason,
    deskId?: string,
  ): Promise<void> {
    await this.request(
      `/admin/factory/front-desk/voice/end?${deskParams(deskId)}`,
      {
        method: "POST",
        body: JSON.stringify({ call, reason }),
        keepalive: true,
        timeoutMs: 10_000,
      },
    );
  }

  /** The read-back waiting for the person's spoken "confirm" on this desk, if any (voice_cards.go). */
  async voicePending(
    deskId?: string,
    signal?: AbortSignal,
  ): Promise<{ pending: VoicePending | null }> {
    return this.request(
      `/admin/factory/front-desk/voice/pending?${deskParams(deskId)}`,
      { signal, timeoutMs: 10_000 },
    );
  }

  /** The person tapped Confirm on the read-back shown: the service carries it out as a press would. */
  async voiceConfirm(id: string, deskId?: string): Promise<{ result: string }> {
    return this.request(
      `/admin/factory/front-desk/voice/pending/confirm?${deskParams(deskId)}`,
      { method: "POST", body: JSON.stringify({ id }), timeoutMs: 15_000 },
    );
  }

  /** The read-back has been on screen 2 s: only now does the person's spoken "confirm" count. */
  async voiceArm(id: string, deskId?: string): Promise<void> {
    await this.request(
      `/admin/factory/front-desk/voice/pending/arm?${deskParams(deskId)}`,
      {
        method: "POST",
        body: JSON.stringify({ id }),
        timeoutMs: 10_000,
      },
    );
  }

  /** Drops the read-back: its 10 seconds ran out, or the person tapped Cancel. */
  async voiceCancel(deskId?: string): Promise<void> {
    await this.request(
      `/admin/factory/front-desk/voice/pending/cancel?${deskParams(deskId)}`,
      { method: "POST", body: "{}", timeoutMs: 10_000 },
    );
  }

  /** Stores one finished voice-call turn's timing (moments only: no words or audio). */
  async voiceTurn(turn: TurnTiming, deskId?: string): Promise<void> {
    await this.request(
      `/admin/factory/front-desk/voice/turn?${deskParams(deskId)}`,
      { method: "POST", body: JSON.stringify(turn), timeoutMs: 10_000 },
    );
  }

  async getExplainers(signal?: AbortSignal): Promise<Explainer[]> {
    return normalizeExplainers(
      await this.request("/admin/factory/front-desk/explainers", { signal }),
    );
  }

  async readExplainer(id: string): Promise<{ ok: boolean }> {
    return this.request("/admin/factory/front-desk/explainers/read", {
      method: "POST",
      body: JSON.stringify({ id }),
    });
  }

  async unreadExplainer(id: string): Promise<{ ok: boolean }> {
    return this.request("/admin/factory/front-desk/explainers/unread", {
      method: "POST",
      body: JSON.stringify({ id }),
    });
  }

  async readAllExplainers(): Promise<{ ok: boolean }> {
    return this.request("/admin/factory/front-desk/explainers/read-all", {
      method: "POST",
      body: "{}",
    });
  }

  async getCardReminders(
    signal?: AbortSignal,
  ): Promise<{ every: CardReminders }> {
    return this.request("/admin/factory/front-desk/settings/card-reminders", {
      signal,
    });
  }

  async setCardReminders(
    every: CardReminders,
  ): Promise<{ every: CardReminders }> {
    return this.request("/admin/factory/front-desk/settings/card-reminders", {
      method: "POST",
      body: JSON.stringify({ every }),
    });
  }

  /** The person's voice settings; the page reads only the GPT-Live voice from here (the rest follows the layout). */
  async getVoiceSettings(signal?: AbortSignal): Promise<VoiceSettings> {
    return this.request("/admin/factory/front-desk/voice/settings", {
      signal,
    });
  }

  async setGptLiveVoice(voice: GptLiveVoice): Promise<VoiceSettings> {
    return this.request("/admin/factory/front-desk/voice/settings", {
      method: "POST",
      body: JSON.stringify({ voice }),
    });
  }

  async testPush(endpoint: string): Promise<{ sent: boolean }> {
    return this.request("/admin/factory/front-desk/push/test", {
      method: "POST",
      body: JSON.stringify({ endpoint }),
    });
  }

  /** Dismiss, Investigate (a worker starts) or Backlog (filed as a Backlog issue, then closed). */
  /** Closes the alert's whole row, recorded as closed by the signed-in person and not verified. */
  async frontDeskAlertAction(id: string): Promise<{ id: string }> {
    return this.request(
      `/admin/factory/front-desk/alerts/${encodeURIComponent(id)}/close`,
      { method: "POST" },
    );
  }

  async getFrontDeskConversation(
    offset: number,
    signal?: AbortSignal,
    deskId?: string,
  ): Promise<Conversation> {
    return normalizeConversation(
      await this.request(
        `/admin/factory/front-desk/conversation?${conversationParams(offset)}&${deskParams(deskId)}`,
        { signal },
      ),
      offset,
      PAGE_SIZE,
    );
  }

  /** Front desk's reply arrives later in the conversation, not in this answer. A queued message waits for its turn to end. */
  async sendFrontDeskMessage(
    text: string,
    files: File[] = [],
    deskId?: string,
    ref?: { card: string },
    queued = false,
    /** The task the message is about. */
    task?: string,
    /** Words said in a voice call: the service marks them, and they never answer or approve a card by themselves. */
    spoken = false,
    /** The card read-back on screen, armed, when the person began these spoken words, and how long after its arm their
     * transcript reached the page (task voice-approvals). */
    shown?: { id: string; ms: number },
  ): Promise<{ id: string }> {
    const route = `/admin/factory/front-desk/messages?${deskParams(deskId)}${queued ? "&queued=1" : ""}${task ? `&task=${encodeURIComponent(task)}` : ""}${spoken ? "&spoken=1" : ""}${spoken && shown ? `&shown=${encodeURIComponent(shown.id)}&shown_ms=${shown.ms}` : ""}`;
    if (files.length === 0 && !ref)
      return noteSent(
        this.request(route, {
          method: "POST",
          body: JSON.stringify({ text }),
        }),
      );
    const form = new FormData();
    form.set("text", text);
    if (ref) form.set("ref", JSON.stringify({ card: ref.card }));
    for (const f of files) form.append("files", f, f.name);
    return noteSent(
      this.request(route, {
        method: "POST",
        body: form,
      }),
    );
  }

  /** Edits, deletes, sends now (steer) or moves a queued message; 409 once it has gone to Front desk. */
  async changeQueuedMessage(
    id: string,
    how: QueuedChange,
    deskId?: string,
  ): Promise<{ id: string }> {
    const path = `/admin/factory/front-desk/messages/${encodeURIComponent(id)}`;
    const desk = deskParams(deskId);
    if (typeof how === "object")
      return this.request(`${path}?${desk}`, {
        method: "PATCH",
        body: JSON.stringify({ text: how.text }),
      });
    if (how === "delete")
      return this.request(`${path}?${desk}`, { method: "DELETE" });
    return this.request(`${path}/${how}?${desk}`, { method: "POST" });
  }

  /** A side chat's messages as the service kept them, and whether a reply is running (side_history.go). */
  async getSideChat(
    chat: string,
    deskId?: string,
    signal?: AbortSignal,
  ): Promise<{
    messages: {
      role: "user" | "assistant";
      text: string;
      at: string;
      steps?: Step[];
      files?: { name: string; size: number; type: string }[];
      failed?: boolean;
    }[];
    running: boolean;
  }> {
    return this.request(
      `/admin/factory/front-desk/side-chat/${chat}?${deskParams(deskId)}`,
      { signal },
    );
  }

  /** The viewer's open panes on a desk (factory_panes.go): null when none were saved. */
  async getFrontDeskPanes(
    desk: string,
    signal?: AbortSignal,
  ): Promise<{ panes: unknown }> {
    return this.request(`/admin/factory/front-desk/panes?${deskParams(desk)}`, {
      signal,
    });
  }

  async saveFrontDeskPanes(desk: string, panes: unknown): Promise<unknown> {
    return this.request(`/admin/factory/front-desk/panes?${deskParams(desk)}`, {
      method: "POST",
      body: JSON.stringify({ panes }),
    });
  }

  /** Starts a side chat's reply, read from its stream. It is never sent to Front desk: see the service's side_chat.go. */
  async sendSideChat(
    chat: string,
    text: string,
    files: File[],
    deskId?: string,
  ): Promise<{ id: string }> {
    const form = new FormData();
    form.set("text", text);
    for (const f of files) form.append("files", f, f.name);
    return noteSent(
      this.request(
        `/admin/factory/front-desk/side-chat/${chat}?${deskParams(deskId)}`,
        { method: "POST", body: form },
      ),
    );
  }

  async createIssue(body: IssueBody): Promise<Issue> {
    return this.request("/admin/issues", {
      method: "POST",
      body: JSON.stringify(body),
    });
  }

  async setIssueStatus(
    id: string,
    status: IssueState,
    ref?: string,
    note?: string,
  ): Promise<Issue> {
    return this.request(`/admin/issues/${encodeURIComponent(id)}/status`, {
      method: "PUT",
      body: JSON.stringify({ status, ref, note }),
    });
  }

  async setIssueSeverity(id: string, severity: Severity): Promise<Issue> {
    return this.request(`/admin/issues/${encodeURIComponent(id)}/severity`, {
      method: "PUT",
      body: JSON.stringify({ severity }),
    });
  }

  async updateIssue(n: string, body: IssueBody): Promise<Issue> {
    return this.request(`/admin/issues/${encodeURIComponent(n)}`, {
      method: "PUT",
      body: JSON.stringify(body),
    });
  }
}

export const apiService = new ApiService();
