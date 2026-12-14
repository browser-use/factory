import { factoryFileUrl } from "./factory-auth";
// Factory > Front desk: the factory's area status and the team chat with Front desk, read through dashboard-go
// (/admin/factory/front-desk/...), which calls Factory main's service with a key the browser never sees.

export type FrontDeskViewer = { login: string; admin: boolean };

/** Product is the cloud repos outside internal-dashboard/; factory is software-factory and the dashboard. */
export type LeadSegment = "product" | "factory";

export type SpendRange = "7" | "30" | "all";

/** GET live/spend?days=: estimates at list prices, not the bill. The tiles ignore the range; the rest is within it. */
export type SpendReport = {
  today: number;
  yesterday: number;
  week: number;
  week_from: string;
  all_time: number;
  /** Empty when nothing is recorded yet. */
  all_from: string;
  claude_from: string;
  codex_from: string;
  in_task: number;
  no_task: number;
  unpriced_tokens: number;
  days: { day: string; models: Record<string, number> }[];
  models: { name: string; cost: number }[];
  tasks: { name: string; cost: number }[];
  services: { name: string; in_task: number; no_task: number }[];
  /** today against the 7 days before it; missing from a service before the Stats top */
  now?: { today: SpendSplit; prior7: SpendSplit };
};

export type SpendLine = { name: string; cost: number };
/** One stretch's cost by session, task (the costliest ten) and area. */
export type SpendSplit = {
  services: SpendLine[];
  tasks: SpendLine[];
  areas: SpendLine[];
};

/** GET live/decided: the last day's decisions taken without the user, newest first; skipped counts unreadable log lines. */
export type DecidedReport = {
  items: {
    at: string;
    what: string;
    why?: string;
    likely?: string;
    undo?: string;
    by?: string;
  }[];
  skipped: number;
};

/** GET live/incidents: open incidents and those of the last day, and the last day's rollback runs, newest first. */
export type IncidentsReport = {
  incidents: {
    started: string;
    url: string;
    fix: string;
    fix_url: string;
    open: boolean;
  }[];
  rollbacks: {
    started: string;
    url: string;
    state: "running" | "done" | "failed";
  }[];
};

export type Desk = {
  id: string;
  name: string;
  unread: number;
  state: "working" | "idle";
  /** The desk id of the person it belongs to; their own desk's is its own id. */
  owner?: string;
  /** A second desk's loop, such as Sales; empty for a person's own desk, which the page calls Tech. */
  loop?: string;
};
export type FrontDeskDesks = { viewer: FrontDeskViewer; desks: Desk[] };
export const desksKey = ["front-desk-desks", 1] as const;
export const deskParams = (deskId?: string) =>
  new URLSearchParams(deskId ? { desk: deskId } : {});

export type Health = "working" | "idle" | "needs_person" | "broken";

export type AreaStatus = {
  area: string;
  item: string;
  health: Health;
  needs?: string;
  desk_name?: string;
  updated: string;
  stale: boolean;
  // the newest message Front desk tagged with this area; the rail jumps to it only when set
  latest_message_id?: string;
};

/** An open critical alert. */
export type FactoryAlert = {
  id: string;
  title: string;
  source: string;
  /** Why it failed and what the factory is doing about it. */
  cause: string;
  /** Where to look: the run, its logs, the Datadog query, the Slack message. */
  links: { label: string; url: string }[];
  /** The end of the job's log, for a job with no page to link. */
  log: string;
  raised_at: string;
};

/** One cause: a row of the alerts list. */
export type FactoryAlertGroup = {
  id: string;
  title: string;
  /** Empty on an alert from before investigations started on their own. */
  status: "waiting" | "investigating" | "starting" | "finished" | "";
  line: string;
  /** The investigation the line opens, and the card it is waiting on. */
  task?: string;
  card?: string;
  raised_at: string;
  alerts: { id: string; label: string; detail: string }[];
};

export type FrontDeskAlerts = {
  as_of: string;
  alerts: FactoryAlert[];
  groups: FactoryAlertGroup[];
};

/**
 * One notification for the viewer: its plain title, its kind (severity), and the task it is about (may be empty); url is a
 * page of Front desk's own, which a tap opens.
 */
export type FrontDeskNotification = {
  id: number;
  at: string;
  severity: "info" | "live" | "done" | "needs" | "critical" | "late";
  title: string;
  task: string;
  url: string;
};
export type FrontDeskNotifications = {
  as_of: string;
  notifications: FrontDeskNotification[];
};

export type FrontDeskStatus = { as_of: string; rows: AreaStatus[] };

export type TaskStep = "building" | "testing" | "deployed";
/** stopped: unfinished, with nothing working on it (no live session and no declared wait). */
export type TaskState =
  | "running"
  | "done"
  | "blocked"
  | "cancelled"
  | "stopped";

/** How the page shows a kept file; every kind opens in the viewer, where a video or voice clip plays. */
export const FILE_KINDS = [
  "image",
  "video",
  "audio",
  "pdf",
  "html",
  "markdown",
  "text",
] as const;
export type FileKind = (typeof FILE_KINDS)[number];
/** The kinds the viewer shows: every kind. */
export type ViewKind = FileKind;

const KIND_OF_TYPE: Record<string, FileKind> = {
  "image/png": "image",
  "image/jpeg": "image",
  "image/gif": "image",
  "image/webp": "image",
  "video/mp4": "video",
  "video/webm": "video",
  "audio/mpeg": "audio",
  "audio/mp4": "audio",
  "audio/wave": "audio",
  "audio/ogg": "audio",
  "application/pdf": "pdf",
  "text/html": "html",
  "text/markdown": "markdown",
  "text/plain": "text",
};
const KIND_OF_NAME: Record<string, FileKind> = {
  pdf: "pdf",
  html: "html",
  htm: "html",
  md: "markdown",
  txt: "text",
};

/** A sent file's kind by its type, or by its name for one stored as a download before the service typed it. */
export const kindOfFile = (f: ChatFile): FileKind | undefined =>
  f.type === "application/octet-stream"
    ? KIND_OF_NAME[f.name.slice(f.name.lastIndexOf(".") + 1).toLowerCase()]
    : KIND_OF_TYPE[f.type];

/** A file kept by the Front desk service: posted for a task by ask, or sent by Front desk (url). */
export type TaskImage = {
  id: string;
  label: string;
  about?: string;
  kind: "approval" | "fyi";
  at: string;
  media: FileKind;
  /** A file Front desk sent: its bytes are here instead of under the card file route, and it has no first-screen
   * picture or Share link. */
  url?: string;
};

/** Where a kept file's bytes are. */
export const fileUrlOf = (f: TaskImage) => f.url ?? taskImageUrl(f.id);

/** The files posted together on one card; n counts the task's cards from 1, and 0 holds the files no card came with. */
export type TaskVersion = {
  n: number;
  at: string;
  /** What the card says changed since the version before. */
  changes?: string;
  images: TaskImage[];
};

export const taskImageUrl = (id: string) =>
  factoryFileUrl(
    `/admin/factory/front-desk/task-images/${encodeURIComponent(id)}`,
  );

/** A page stored directly on the card (Approval.drawn). */
export const drawnPageUrl = (ts: string) =>
  factoryFileUrl(
    `/admin/factory/front-desk/approvals/${encodeURIComponent(ts)}/page`,
  );

/** A PDF's first page, drawn by the service as a PNG. */
export const taskImagePreviewUrl = (id: string) =>
  `${taskImageUrl(id)}/preview`;

/** A card that waits for its person's answer. */
export type Approval = {
  /** The Slack post's timestamp. */
  id: string;
  passkey?: boolean;
  step_up?: string;
  /** The loop of the desk that asked for its task, such as Sales; empty for a person's own desk (Tech). */
  loop?: string;
  /** The id of the desk that asked for its task; empty when no desk did. */
  desk?: string;
  /** The service counts it as waiting on the viewer: the one rule behind every "waiting on you" count. */
  waits_on_you?: boolean;
  todo?: boolean;
  /** Its page is served from the post (drawnPageUrl), not as an attached file. */
  drawn?: boolean;
  /** Plain-words name of a to-do card; the other kinds lead with the first line of their text. */
  title?: string;
  feature: string;
  /** The task it belongs to; absent for an ask that is not tied to one, such as a sign-in link. */
  task?: string;
  text: string;
  at: string;
  images: TaskImage[];
  /** The card carries its own explainer page (ask with an HTML page), shown whole above its options. */
  explainer?: boolean;
  /** Which card of its task this is, from 1; later cards say what changed. */
  version?: number;
  changes?: string;
  /** The letter of the choice the poster recommends, and why in one plain sentence. */
  recommend?: string;
  why?: string;
  /** A post that offers variants has one Build button per choice instead of Approve. */
  choices?: { letter: string; label: string }[];
  /** The text of the Approve button; absent shows Approve. */
  approve_label?: string;
  changes_requested?: boolean;
  /** The teammate (email) an admin handed it over to, and that admin's login. */
  shared_with?: string[];
  handed_by?: string;
  /** Why it stays with an admin and can't be handed over, as the service says it. */
  hand_over_blocked?: string;
  /** The cards this one replaced, oldest first; the chat beside the card carries over from them. */
  versions?: CardVersion[];
  /** Who said the last word in the chat beside the card, and when; absent while nobody has. */
  chat_from?: "person" | "worker";
  chat_at?: string;
  /** In the Inbox's All list: how the card was closed and when; absent while it is open. */
  answer?: CardAnswer;
  answered_at?: string;
  /** Who answered, as the service verified them; absent when that was not recorded. */
  answered_by?: string;
  /** The letter they picked, for a card that offered choices. */
  choice?: string;
  /** The newer card that took over from a replaced one. */
  replaced_by?: string;
};

/** An earlier version of an open card. */
export type CardVersion = {
  id: string;
  version?: number;
  changes?: string;
  images: TaskImage[];
  at: string;
};

/** The chat beside a card, read while it is on screen. */
export type CardChat = {
  messages: {
    id: number;
    from: "person" | "worker";
    sender?: string;
    text: string;
    at: string;
    /** A person's attachments; fetch each with fileUrl(`chat-${id}`, position). */
    files?: ChatFile[];
  }[];
  /** The last word is a person's; `worker` says who has it. */
  waiting: boolean;
  worker?: "live" | "none";
  /** The worker said a new version follows, and it has not come yet. */
  revising: boolean;
};

/** What stays the same for a card's chat from one version to the next. */
export const chatRoot = (a: Pick<Approval, "id" | "versions">) =>
  a.versions?.[0]?.id ?? a.id;

/** How a card was closed, as the Inbox's All list words it. */
export const CARD_ANSWERS = {
  approved: "Approved",
  changes: "Changes",
  done: "Done",
  investigate: "Investigating",
  cancelled: "Closed",
  resolved: "Closed",
  replaced: "Replaced",
  backlogged: "Filed as issue",
} as const;

export type CardAnswer = keyof typeof CARD_ANSWERS;

export type FrontDeskApprovals = { as_of: string; approvals: Approval[] };

export type ApprovalAnswer =
  | { kind: "approve" | "backlog" | "done" | "cancelled" }
  | { kind: "changes"; text: string }
  | { kind: "choose"; choice: string };

export const approvalsKey = ["front-desk-approvals", 1] as const;
export const cardHistoryKey = ["front-desk-card-history", 1] as const;
/** Every card's chat; one card's is this with its id after. */
export const cardChatKey = ["front-desk-card-chat"] as const;

export const cardChatUrl = (id: string) =>
  `/admin/factory/front-desk/approvals/${encodeURIComponent(id)}/chat`;

export const approvalShareUrl = (id: string) =>
  `/admin/factory/front-desk/approvals/${encodeURIComponent(id)}/share`;
export const approvalTakeBackUrl = (id: string) =>
  `/admin/factory/front-desk/approvals/${encodeURIComponent(id)}/take-back`;

export const approvalAnswerUrl = (id: string) =>
  `/admin/factory/front-desk/approvals/${encodeURIComponent(id)}/answer`;

export type TaskEvent = { at: string; text: string; url: string };

// the Task tracker's view of one piece of work, events newest first
export type Task = {
  id: string;
  title: string;
  /** The loop of the desk that asked for it, such as Sales; empty for a person's own desk (Tech). */
  loop?: string;
  /** The desk that asked for it; empty when nobody did (the user’s desk). */
  asker?: string;
  step: TaskStep;
  state: TaskState;
  updated: string;
  events: TaskEvent[];
  /** One plain sentence on what is happening now and whether anything waits on the user; shown as Now. */
  status_line?: string;
  /** One or two plain sentences on what the task is for, written once. */
  about?: string;
  /** Whether the task's session is working, waiting or finished. */
  thread?: string;
  /** The part of the product the task works on: Factory, Internal dashboard, Cloud frontend, Cloud backend, Infra or Observability. */
  area?: string;
  /** P1 (customer-facing cloud work) to P5 (internal dashboard), worked out by the service; absent while the task has no area. */
  priority?: string;
  /** Time from the ask to the end by stage, as one line, with the ask and done times; absent while the ask time or stages are unknown. */
  timing?: { text: string; asked_at?: string; done_at?: string };
  /** Newest first. */
  images?: TaskImage[];
  /** The images grouped by card, newest version first. */
  versions?: TaskVersion[];
};

export type FrontDeskTasks = {
  as_of: string;
  tasks: Task[];
  /** An open list's finished tasks it left out, counted by who asked (the service's ?open=1); a whole list has none. */
  done?: DoneCount[];
};
/** How many finished tasks one desk asked for; loop is that desk's loop name, as on its tasks. */
export type DoneCount = { asker?: string; loop?: string; n: number };

/** How many of an open list's left-out finished tasks `keep` keeps: it sees each count as a task with that asker and loop
 * and no id, so a test of a task's own id (a card waiting on it) never keeps one. */
export const doneLeftOut = (done: DoneCount[], keep: (t: Task) => boolean) =>
  done.reduce(
    (sum, d) =>
      sum + (keep({ id: "", asker: d.asker, loop: d.loop } as Task) ? d.n : 0),
    0,
  );

/** One page of the finished tasks, newest finished first, for the Done folder. */
export type DoneTasksPage = { offset: number; total: number; tasks: Task[] };
export const DONE_PAGE = 30;

export const STAGES = [
  { step: "building", label: "Built" },
  { step: "testing", label: "Tested" },
  { step: "deployed", label: "Deployed" },
] as const;

export type ToolCall = {
  id: string;
  name: string;
  summary: string;
  input: string;
  output: string;
  truncated: boolean;
};

// tool_calls may be null for a step that only narrates
export type Step = { text?: string; tool_calls: ToolCall[] | null };

/** An attachment; fetch it with fileUrl(item.id, position). */
export type ChatFile = { name: string; size: number; type: string };

/** A file Front desk sent with SendUserFile, kept by the service; fetch it with mediaUrl(id, n). */
export type ChatMedia = ChatFile & { id: string; n: number; caption?: string };

/** A factory file linked in the desk's reply. */
export type ReplyFile = Pick<TaskImage, "id" | "media" | "label" | "about">;

const ARTIFACT_LINK =
  /^\/factory\/artifacts\?(?:[^#]*&)?a=([0-9a-fA-F]{24})(?:[&#]|$)/;

export function artifactIdOf(href?: string): string | null {
  const origin =
    typeof window === "undefined" ? undefined : window.location.origin;
  const path =
    href && origin && href.startsWith(`${origin}/`)
      ? href.slice(origin.length)
      : href;
  return path?.match(ARTIFACT_LINK)?.[1] ?? null;
}

type ChatViewItem = { text: string; detail?: string; card?: string };

/** A view in a Front desk reply (views.go): data only, drawn as plain text by FactoryViews. */
export type ChatView = {
  kind: "table" | "chart" | "list" | "card" | "progress";
  title?: string;
  columns?: string[];
  rows?: string[][];
  chart?: "bar" | "line";
  labels?: string[];
  values?: number[];
  unit?: string;
  items?: ChatViewItem[];
  card?: string;
  steps?: (ChatViewItem & { state: "done" | "now" | "next" })[];
};

const strings = (v: unknown) =>
  Array.isArray(v) && v.every((s) => typeof s === "string");

/** A view as the service sends it; anything else is dropped, never drawn. */
/** A view by the service's own rules (views.go valid): the right fields for its kind, a table's rows as wide as its
 * columns, a chart's labels as many as its values, a card by its ts. Anything else is not drawn as a view. */
export const isChatView = (v: unknown): v is ChatView => {
  if (typeof v !== "object" || v === null) return false;
  const view = v as ChatView;
  const text = (t: unknown) => t === undefined || typeof t === "string";
  if (!text(view.title) || !text(view.unit)) return false;
  const card = (t: unknown) =>
    typeof t === "string" && /^[0-9]{1,12}\.[0-9]{1,6}$/.test(t);
  const stepText = (t: unknown): t is string =>
    typeof t === "string" && [...t].length <= 200 && !/\p{Cc}/u.test(t);
  if (view.kind !== "progress" && view.steps != null) return false;
  switch (view.kind) {
    case "table":
      return (
        strings(view.columns) &&
        (view.columns?.length ?? 0) > 0 &&
        (view.columns?.length ?? 0) <= 6 &&
        (view.rows?.length ?? 0) <= 20 &&
        Array.isArray(view.rows) &&
        view.rows.length > 0 &&
        view.rows.every((r) => strings(r) && r.length === view.columns?.length)
      );
    case "chart":
      return (
        (view.chart === "bar" || view.chart === "line") &&
        Array.isArray(view.values) &&
        view.values.length > 0 &&
        view.values.length <= 31 &&
        view.values.every((x) => typeof x === "number" && Number.isFinite(x)) &&
        strings(view.labels) &&
        view.labels?.length === view.values.length
      );
    case "list":
      return (
        Array.isArray(view.items) &&
        view.items.length > 0 &&
        view.items.length <= 20 &&
        view.items.every(
          (it) =>
            typeof it === "object" &&
            it !== null &&
            typeof it.text === "string" &&
            it.text !== "" &&
            text(it.detail) &&
            (it.card === undefined || card(it.card)),
        )
      );
    case "card":
      return card(view.card);
    case "progress":
      return (
        (view.title === undefined || stepText(view.title)) &&
        view.columns === undefined &&
        view.rows === undefined &&
        view.chart === undefined &&
        view.labels === undefined &&
        view.values === undefined &&
        view.unit === undefined &&
        view.items === undefined &&
        view.card === undefined &&
        Array.isArray(view.steps) &&
        view.steps.length > 0 &&
        view.steps.length <= 8 &&
        view.steps.every(
          (step) =>
            typeof step === "object" &&
            step !== null &&
            stepText(step.text) &&
            step.text !== "" &&
            (step.detail === undefined || stepText(step.detail)) &&
            (step.card === undefined || card(step.card)) &&
            (step.state === "done" ||
              step.state === "now" ||
              step.state === "next"),
        )
      );
    default:
      return false;
  }
};

/** A message from another session or the system that started or reached a turn; the page folds it under the turn. */
export type Received = {
  id: string;
  at: string;
  kind: "message" | "notice" | "scheduled";
  name: string;
  text: string;
};

/** A card a message points at; task is the card's task, which the message can refer to. */
export type CardReference = { card: string; title: string; task?: string };

export type ChatItem = {
  id: string;
  at: string;
  sender: string;
  role: "user" | "front-desk";
  text: string;
  files?: ChatFile[];
  ref?: CardReference;
  // what Front desk sent in this reply, shown under its text
  media?: ChatMedia[];
  linked?: ReplyFile[];
  // the tables, charts, lists and cards this reply carries
  views?: ChatView[];
  // sent with ⌘↵ and still waiting for Front desk's turn to end; it can be edited or deleted until it goes
  queued?: boolean;
  /** On a person's message: said in a voice call (the page labels it Spoken). */
  spoken?: boolean;
  area?: string;
  worked_ms?: number;
  steps?: Step[];
  received?: Received[];
  // the turn's first reply line: stable while the turn runs, unlike id
  turn?: string;
  // the turn is in progress, so text may be empty and more steps may follow
  running?: boolean;
  quiet?: boolean;
  /** On a Front desk reply: the tasks whose workers its turn started, which the page lists under it. */
  started?: string[];
  // the task it belongs to: picking the task in the sidebar shows only its lines
  task?: string;
  /** On a Front desk reply: the id of the person's message its turn answered. */
  answers?: string;
  /** A reply its desk tidied away, and the words a replaced reply had before (oldest first): the thread folds both
   * into "Earlier (N)". */
  hidden?: boolean;
  earlier?: string[];
  /** A desk reply marked [notify]: it is for the person (the page drops the line). */
  /** A line of an automatic event, set by the service (Item.Auto): it folds into a run with the events next to it. */
  auto?: boolean;
  edited_at?: string;
};

const TASK_ID = /^[a-z0-9][a-z0-9._-]{0,63}$/;

/**
 * "Thinking" shows from the start of a turn (his message sent, or Front desk busy with a worker's or Codex's message, or a
 * turn already running when the page loads) until that turn's first step or text is in the chat, and never again in it.
 * head is the newest item; a finished reply there means the turn is over, though Front desk stays busy a few seconds.
 */
export function thinking(
  sending: boolean,
  sent: boolean,
  busy: boolean,
  head?: ChatItem,
) {
  const started =
    head?.role === "front-desk" &&
    (!head.running || !!head.text || !!head.steps?.length);
  return sending || (!started && (sent || busy));
}

/** One page of the conversation, newest first. */
export type Conversation = {
  // Front desk is busy, whether or not its turn has shown anything yet
  running: boolean;
  total: number;
  offset: number;
  page_size: number;
  items: ChatItem[];
  /** Task states supplied by the service, where available. */
  threads?: Record<string, string>;
};

// dashboard-go passes the service's answers through as they are, so the page drops what it cannot show here: a
// malformed row is left out and a malformed envelope fails the whole read.
type Raw = Record<string, unknown>;
const isRaw = (v: unknown): v is Raw =>
  typeof v === "object" && v !== null && !Array.isArray(v);
const validTime = (v: unknown) =>
  typeof v === "string" && !Number.isNaN(Date.parse(v));
const text = (v: unknown) => typeof v === "string" && v !== "";
const oneOf = (v: unknown, set: readonly string[]) =>
  typeof v === "string" && set.includes(v);

function rows<T>(body: unknown, key: string, show: (r: Raw) => T | null) {
  if (!isRaw(body) || !validTime(body.as_of) || !Array.isArray(body[key]))
    throw new Error(`Front desk answer lacks as_of or ${key}`);
  return (body[key] as unknown[]).flatMap((r) =>
    isRaw(r) ? (show(r) ?? []) : [],
  );
}

export function normalizeStatus(body: unknown): FrontDeskStatus {
  return {
    as_of: (body as Raw).as_of as string,
    rows: rows(body, "rows", (r) =>
      text(r.area) &&
      oneOf(r.health, ["working", "idle", "needs_person", "broken"]) &&
      validTime(r.updated)
        ? ({
            ...r,
            item: typeof r.item === "string" ? r.item : "",
          } as AreaStatus)
        : null,
    ),
  };
}

export function normalizeTasks(body: unknown): FrontDeskTasks {
  const done = (body as Raw).done;
  return {
    as_of: (body as Raw).as_of as string,
    tasks: taskRows(body).sort(byPriorityThenNewest),
    ...(Array.isArray(done)
      ? {
          done: done
            .filter(
              (d) => isRaw(d) && Number.isInteger(d.n) && (d.n as number) > 0,
            )
            .map((d) => ({
              asker: text(d.asker) ? d.asker : undefined,
              loop: text(d.loop) ? d.loop : undefined,
              n: d.n as number,
            })),
        }
      : {}),
  };
}

/** An open list once `task` finished: the task leaves it and its desk's count of finished tasks goes up by one. A task
 * not in the list (already finished, or reopened and finished again) changes nothing; one reopened is merged as any
 * task is, and its count stays until the stream's next snapshot. */
export function finishOpenTask(
  current: FrontDeskTasks | undefined,
  task: Task,
): FrontDeskTasks | undefined {
  if (!current?.tasks.some((t) => t.id === task.id)) return current;
  const tasks = current.tasks.filter((t) => t.id !== task.id);
  // a list from a service that doesn't count finished tasks keeps none
  if (!current.done) return { ...current, tasks };
  const done = [...current.done];
  const i = done.findIndex(
    (d) =>
      (d.asker ?? "") === (task.asker ?? "") &&
      (d.loop ?? "") === (task.loop ?? ""),
  );
  if (i >= 0) done[i] = { ...done[i], n: done[i].n + 1 };
  else done.push({ asker: task.asker, loop: task.loop, n: 1 });
  return { ...current, tasks, done };
}

/** The well-formed tasks of a body, in the service's order. */
export function taskRows(body: unknown): Task[] {
  return rows(body, "tasks", (r) =>
    text(r.id) &&
    text(r.title) &&
    oneOf(
      r.step,
      STAGES.map((s) => s.step),
    ) &&
    oneOf(r.state, ["running", "done", "blocked", "cancelled", "stopped"]) &&
    validTime(r.updated) &&
    Array.isArray(r.events) &&
    r.events.every((e) => isRaw(e) && validTime(e.at) && text(e.text))
      ? ({
          ...r,
          status_line: text(r.status_line) ? r.status_line : undefined,
          about: text(r.about) ? r.about : undefined,
          thread: text(r.thread) ? r.thread : undefined,
          priority: /^P[1-5]$/.test(String(r.priority))
            ? (r.priority as string)
            : undefined,
          timing:
            isRaw(r.timing) && text(r.timing.text)
              ? {
                  text: r.timing.text,
                  asked_at: validTime(r.timing.asked_at)
                    ? (r.timing.asked_at as string)
                    : undefined,
                  done_at: validTime(r.timing.done_at)
                    ? (r.timing.done_at as string)
                    : undefined,
                }
              : undefined,
          images: Array.isArray(r.images)
            ? normalizeTaskImages(r.images)
            : undefined,
          versions: Array.isArray(r.versions)
            ? r.versions.flatMap((v: unknown) => normalizeVersion(v) ?? [])
            : undefined,
          events: r.events.map((e: Raw) => ({
            ...e,
            url: typeof e.url === "string" ? e.url : "",
          })),
        } as Task)
      : null,
  );
}

/** When the task was asked for: its ask time, else its first event, else its last update. */
function askedAt(t: Task) {
  if (t.timing?.asked_at) return Date.parse(t.timing.asked_at);
  const oldest = Math.min(...t.events.map((e) => Date.parse(e.at)));
  return Number.isFinite(oldest) ? oldest : Date.parse(t.updated);
}

/** Highest priority first, tasks without one last, then newest ask first; never by last update, so rows hold still. */
const byPriorityThenNewest = (a: Task, b: Task) =>
  (a.priority ?? "P9").localeCompare(b.priority ?? "P9") ||
  askedAt(b) - askedAt(a);

/** A task the stream announced replaces its copy in the list, or joins it; the list stays in priority order. */
export function mergeTask(
  current: FrontDeskTasks | undefined,
  task: Task,
): FrontDeskTasks {
  const others = (current?.tasks ?? []).filter((t) => t.id !== task.id);
  const tasks = [task, ...others].sort(byPriorityThenNewest);
  return { ...current, as_of: current?.as_of ?? task.updated, tasks };
}

const isTaskImage = (i: unknown): i is TaskImage =>
  isRaw(i) &&
  typeof i.id === "string" &&
  /^[\w.-]{1,64}$/.test(i.id) &&
  text(i.label) &&
  oneOf(i.kind, ["approval", "fyi"]) &&
  oneOf(i.media, FILE_KINDS) &&
  !String(i.label).endsWith(" first screen") && // older cards kept a page's picture as a file
  validTime(i.at);

export function withFileAbout<T extends { about?: unknown }>({
  about,
  ...file
}: T) {
  return { ...file, ...(typeof about === "string" ? { about } : {}) };
}

const normalizeTaskImages = (images: unknown[]) =>
  images.filter(isTaskImage).map((image) => withFileAbout(image));

const isReplyFile = (file: unknown): file is ReplyFile =>
  isRaw(file) &&
  typeof file.id === "string" &&
  /^[0-9a-f]{24}$/i.test(file.id) &&
  oneOf(file.media, FILE_KINDS) &&
  typeof file.label === "string";

const normalizeVersion = (v: unknown): TaskVersion | null =>
  isRaw(v) &&
  Number.isInteger(v.n) &&
  (v.n as number) >= 0 &&
  validTime(v.at) &&
  Array.isArray(v.images)
    ? {
        n: v.n as number,
        at: v.at as string,
        changes: text(v.changes) ? (v.changes as string) : undefined,
        images: normalizeTaskImages(v.images),
      }
    : null;

/** "v3" for a card that is the third of its task. */
export const versionTag = (a: Pick<Approval, "version">) =>
  a.version ? `v${a.version}` : null;

export function normalizeApprovals(body: unknown): FrontDeskApprovals {
  return {
    as_of: (body as Raw).as_of as string,
    approvals: rows(body, "approvals", (r) => {
      if (
        typeof r.id !== "string" ||
        !/^\d{1,12}\.\d{1,8}$/.test(r.id) ||
        !oneOf(r.kind, ["approval", "ask", "todo"]) ||
        !text(r.text) ||
        !validTime(r.at)
      )
        return null;
      const offered = Array.isArray(r.choices) ? r.choices : [];
      const choices = offered.filter(
        (c: unknown): c is { letter: string; label: string } =>
          isRaw(c) && text(c.letter) && typeof c.label === "string",
      );
      // a post that offers variants must not turn into a plain Approve because a choice was malformed
      if (choices.length !== offered.length) return null;
      const stepUp =
        typeof r.step_up === "string" &&
        /^https:\/\/exe\.dev(?:[/?#]|$)/.test(r.step_up)
          ? r.step_up
          : undefined;
      return {
        id: r.id,
        todo: !choices.length && (r.todo === true || r.kind === "todo"),
        drawn: r.drawn === true ? true : undefined,
        source: text(r.source) ? r.source : undefined,
        title: text(r.title) ? r.title : undefined,
        recommend: text(r.recommend) ? r.recommend : undefined,
        why: text(r.why) ? r.why : undefined,
        feature: typeof r.feature === "string" ? r.feature : "",
        task: text(r.task) ? r.task : undefined,
        loop: text(r.loop) ? r.loop : undefined,
        desk: text(r.desk) ? r.desk : undefined,
        waits_on_you: r.waits_on_you === true ? true : undefined,
        text: r.text,
        at: r.at,
        images: Array.isArray(r.images) ? normalizeTaskImages(r.images) : [],
        explainer: r.explainer === true ? true : undefined,
        version:
          Number.isInteger(r.version) && (r.version as number) > 0
            ? (r.version as number)
            : undefined,
        changes: text(r.changes) ? r.changes : undefined,
        choices: choices.length ? choices : undefined,
        approve_label: text(r.approve_label) ? r.approve_label : undefined,
        ...(r.passkey === true ? { passkey: true } : {}),
        ...(stepUp ? { step_up: stepUp } : {}),
        changes_requested: r.changes_requested === true,
        versions:
          Array.isArray(r.versions) && r.versions.length
            ? r.versions
                .filter((v) => text(v?.id))
                .map((v) => ({
                  ...v,
                  images: Array.isArray(v.images)
                    ? normalizeTaskImages(v.images)
                    : [],
                }))
            : undefined,
        chat_from:
          r.chat_from === "person" || r.chat_from === "worker"
            ? r.chat_from
            : undefined,
        chat_at: validTime(r.chat_at) ? r.chat_at : undefined,
        answer: oneOf(r.answer, Object.keys(CARD_ANSWERS))
          ? r.answer
          : undefined,
        answered_at: validTime(r.answered_at) ? r.answered_at : undefined,
        answered_by:
          typeof r.answered_by === "string" && r.answered_by.trim()
            ? r.answered_by.trim()
            : undefined,
        // a letter the card offered, never anything else
        choice: choices.some((c) => c.letter === r.choice)
          ? r.choice
          : undefined,
        replaced_by:
          typeof r.replaced_by === "string" &&
          /^\d{1,12}\.\d{1,8}$/.test(r.replaced_by)
            ? r.replaced_by
            : undefined,
        shared_with: Array.isArray(r.shared_with)
          ? r.shared_with.filter((t): t is string => text(t))
          : undefined,
        handed_by: text(r.handed_by) ? r.handed_by : undefined,
        hand_over_blocked: text(r.hand_over_blocked)
          ? r.hand_over_blocked
          : undefined,
      } as Approval;
    }),
  };
}

/** A card's title, else its ask's first line. */
export const cardTitle = (a: Pick<Approval, "title" | "text">) =>
  a.title ?? askLines(a.text).headline;

/** The ask as plain lines: Slack's bold marks and the "Needs you:" lead are dropped; the first line is the headline. */
export function askLines(t: string) {
  const [first, ...rest] = t
    .replace(/\*/g, "")
    .split("\n")
    .map((l) => l.trim())
    .filter(Boolean);
  return {
    headline: (first ?? "").replace(/^Needs you:\s*/i, ""),
    detail: rest.join(" "),
  };
}

/** One limit of an AI account; null remaining or reset, or a stale window, means the router doesn't know. */
export type AIWindow = {
  label: string;
  remaining_percent: number | null;
  reset_at: number | null; // Unix seconds
  stale: boolean;
};

/** How the router holds an account's sign-in: in use, needing a new sign-in, or turned off; null from an older service. */
export type AISignIn = "signed_in" | "reconnect" | "off";

export type AIAccount = {
  id: string | null; // the router's id, which ordering names; null from an older service
  name: string;
  provider: string;
  windows: AIWindow[];
  sign_in: AISignIn | null;
  checked_at: number | null; // Unix seconds: the router's last read of the account
  resets_left: number | null; // banked limit resets (Codex); null when unknown
  resets_expire_at: number | null; // Unix seconds: when the first of them expires
  priority: number | null; // the router's order, lowest used first; null when unknown
};

const SIGN_INS: AISignIn[] = ["signed_in", "reconnect", "off"];

/** One provider's accounts together: the average % left of the weekly limit and its next reset. */
export type AIPool = {
  provider: string;
  accounts: number | null;
  windows: { label: string; remaining_percent: number | null }[];
  next_reset_at: number | null; // Unix seconds
};

/** The AI accounts and any usage the account router last saw at `as_of`. */
export type AIUsage = { as_of: string; accounts: AIAccount[]; pools: AIPool[] };

const finite = (v: unknown) =>
  typeof v === "number" && Number.isFinite(v) ? v : null;

export function normalizeAIUsage(body: unknown): AIUsage {
  return {
    as_of: (body as Raw).as_of as string,
    // an older service sends no pools
    pools: Array.isArray((body as Raw).pools)
      ? rows(body, "pools", (r) =>
          text(r.provider)
            ? {
                provider: r.provider as string,
                accounts: finite(r.accounts),
                windows: (Array.isArray(r.windows) ? r.windows : []).flatMap(
                  (w) =>
                    isRaw(w) && text(w.label)
                      ? [
                          {
                            label: w.label as string,
                            remaining_percent: finite(w.remaining_percent),
                          },
                        ]
                      : [],
                ),
                next_reset_at: finite(r.next_reset_at),
              }
            : null,
        )
      : [],
    accounts: rows(body, "accounts", (r) =>
      text(r.name) && text(r.provider) && Array.isArray(r.windows)
        ? {
            id: text(r.id) ? (r.id as string) : null,
            name: r.name as string,
            provider: r.provider as string,
            priority: finite(r.priority),
            // an older service sends none of these: unknown, never a made-up state
            sign_in: SIGN_INS.includes(r.sign_in as AISignIn)
              ? (r.sign_in as AISignIn)
              : null,
            checked_at: finite(r.checked_at),
            resets_left: finite(r.resets_left),
            resets_expire_at: finite(r.resets_expire_at),
            windows: (r.windows as unknown[]).flatMap((w) =>
              isRaw(w) && text(w.label)
                ? [
                    {
                      label: w.label as string,
                      remaining_percent: finite(w.remaining_percent),
                      reset_at: finite(w.reset_at),
                      // anything but a plain false is not known to be fresh
                      stale: w.stale !== false,
                    },
                  ]
                : [],
            ),
          }
        : null,
    ),
  };
}

export type AccountProvider = "claude" | "codex" | "google";

/** A sign-in for a new account in the account router. Only the answer that starts it has the link to open
 * and, for Codex, the code to type there. pending waits for the person, processing and installing for the provider and
 * the router; install_unknown means the router could not tell whether the account was saved. */
export type AccountLogin = {
  id: string;
  provider: AccountProvider;
  status:
    | "pending"
    | "processing"
    | "installing"
    | "succeeded"
    | "failed"
    | "expired"
    | "install_unknown";
  url?: string;
  user_code?: string;
  expires_at?: number; // Unix seconds
};

export const accountLoginsPath = "/admin/factory/front-desk/account-logins";
/** Where the order the router uses one provider's accounts in is set; the user only. */
export const aiOrderPath = "/admin/factory/front-desk/ai-usage/order";
/** Where an account is removed from the router; the user only. */
export const aiRemovePath = "/admin/factory/front-desk/ai-usage/remove";
/** Which Claude account runs each desk: read, pick, and Restart now; the user only. */
export const deskAccountsPath = "/admin/factory/front-desk/desk-accounts";

/** One desk's account: `chosen` is the pick in Settings ("" the top of the list); `applied` is what the router prefers
 * for it since its last Restart now, once `own` (it runs on its own key). */
export type DeskAccount = {
  desk: string;
  name: string;
  owner: string;
  chosen: string;
  applied: string;
  own: boolean;
};

const str = (v: unknown) => (typeof v === "string" ? v : "");

export function normalizeDeskAccounts(raw: unknown): { desks: DeskAccount[] } {
  const list = (raw as { desks?: unknown } | null)?.desks;
  return {
    desks: (Array.isArray(list) ? list : [])
      .filter(
        (d): d is Record<string, unknown> =>
          typeof d === "object" && d !== null && str(d.desk) !== "",
      )
      .map((d) => ({
        desk: str(d.desk),
        name: str(d.name) || str(d.desk),
        owner: str(d.owner),
        chosen: str(d.chosen),
        applied: str(d.applied),
        own: d.own === true,
      })),
  };
}

// the only pages a sign-in link opens: Claude's and Google's authorize pages, and Codex's device page
const LOGIN_PAGES = {
  claude: { host: "claude.ai", path: "/oauth/authorize" },
  codex: { host: "auth.openai.com", path: "/codex/device" },
  google: { host: "accounts.google.com", path: "/o/oauth2/auth" },
} as const;
const LOGIN_STATUSES = [
  "pending",
  "processing",
  "installing",
  "succeeded",
  "failed",
  "expired",
  "install_unknown",
];

/** The sign-in the page asked for: a link only to that provider's own page, and an unknown status counts as failed. */
export function normalizeAccountLogin(
  body: unknown,
  provider: AccountProvider,
): AccountLogin {
  const b = (isRaw(body) ? body : {}) as Raw;
  let url: string | undefined;
  try {
    const u = new URL(b.url as string);
    const page = LOGIN_PAGES[provider];
    if (
      b.provider === provider &&
      u.protocol === "https:" &&
      u.host === page.host &&
      u.pathname === page.path
    )
      url = u.href;
  } catch {}
  return {
    id: text(b.id) ? (b.id as string) : "",
    provider,
    status:
      b.provider === provider && LOGIN_STATUSES.includes(b.status as string)
        ? (b.status as AccountLogin["status"])
        : "failed",
    url,
    user_code:
      provider === "codex" && text(b.user_code)
        ? (b.user_code as string)
        : undefined,
    expires_at: finite(b.expires_at) ?? undefined,
  };
}

/** "in 2d 4h", "in 3h 20m", "in 12m"; a reset already due says so. */
export function resetsIn(resetAt: number, now = Date.now()) {
  const m = Math.round((resetAt * 1000 - now) / 60_000);
  if (m <= 0) return "Resetting now";
  if (m < 60) return `Resets in ${m}m`;
  const h = Math.floor(m / 60);
  const [big, small] =
    h < 24 ? [`${h}h`, `${m % 60}m`] : [`${Math.floor(h / 24)}d`, `${h % 24}h`];
  return `Resets in ${big}${small.startsWith("0") ? "" : ` ${small}`}`;
}

/** The share left, or null when the router doesn't know it: never a made-up number. */
export const known = (w: AIWindow) =>
  w.stale || w.remaining_percent === null
    ? null
    : Math.min(100, Math.max(0, w.remaining_percent));

export function normalizeAlerts(body: unknown): FrontDeskAlerts {
  const alerts = rows(body, "alerts", (r) => {
    if (
      !text(r.id) ||
      !text(r.title) ||
      !text(r.source) ||
      !validTime(r.raised_at)
    )
      return null;
    // the page links these, so only web links pass; an alert raised before links had one url
    const web = (u: unknown): u is string => {
      if (typeof u !== "string") return false;
      try {
        const p = new URL(u);
        return (p.protocol === "https:" || p.protocol === "http:") && !!p.host;
      } catch {
        return false;
      }
    };
    const links = (Array.isArray(r.links) ? (r.links as Raw[]) : [])
      .filter((l) => text(l?.label) && web(l?.url))
      .map((l) => ({ label: l.label as string, url: l.url as string }));
    if (!links.length && web(r.url))
      links.push({ label: "Details", url: r.url });
    return {
      id: r.id,
      title: r.title,
      source: r.source,
      cause: typeof r.cause === "string" ? r.cause : "",
      links,
      log: typeof r.log === "string" ? r.log : "",
      raised_at: r.raised_at,
    } as FactoryAlert;
  });
  // a service from before groups: one row per alert, with no status
  const groups = !Array.isArray((body as Raw).groups)
    ? alerts.map(
        (a): FactoryAlertGroup => ({
          id: a.id,
          title: a.title,
          status: "",
          line: "",
          raised_at: a.raised_at,
          alerts: [{ id: a.id, label: a.title, detail: "" }],
        }),
      )
    : rows(body, "groups", (r) => {
        const alerts = (Array.isArray(r.alerts) ? (r.alerts as Raw[]) : [])
          .filter((a) => text(a?.id) && text(a?.label))
          .map((a) => ({
            id: a.id as string,
            label: a.label as string,
            detail: text(a.detail) ? (a.detail as string) : "",
          }));
        if (
          !text(r.id) ||
          !text(r.title) ||
          !validTime(r.raised_at) ||
          !alerts.length
        )
          return null;
        return {
          id: r.id,
          title: r.title,
          status: ["waiting", "investigating", "starting", "finished"].includes(
            r.status as string,
          )
            ? r.status
            : "",
          line: text(r.line) ? r.line : "",
          task: text(r.task) ? r.task : undefined,
          card: text(r.card) ? r.card : undefined,
          raised_at: r.raised_at,
          alerts,
        } as FactoryAlertGroup;
      });
  return { as_of: (body as Raw).as_of as string, alerts, groups };
}

const SEVERITIES = ["info", "live", "done", "needs", "critical", "late"];

export function normalizeNotifications(body: unknown): FrontDeskNotifications {
  return {
    as_of: (body as Raw).as_of as string,
    notifications: rows(body, "notifications", (r) => {
      // a tap opens the url within the page, so only Front desk's own pages pass
      if (
        !Number.isSafeInteger(r.id) ||
        !text(r.title) ||
        !validTime(r.at) ||
        !oneOf(r.severity, SEVERITIES) ||
        (r.task !== undefined && typeof r.task !== "string") ||
        typeof r.url !== "string" ||
        !/^\/factory(\?|$)/.test(r.url)
      )
        return null;
      const { id, at, severity, title, url } = r;
      const task = r.task ?? "";
      return { id, at, severity, title, task, url } as FrontDeskNotification;
    }),
  };
}

export function normalizeConversation(
  body: unknown,
  offset: number,
  size: number,
): Conversation {
  if (
    !isRaw(body) ||
    !Array.isArray(body.items) ||
    body.offset !== offset ||
    body.page_size !== size ||
    !Number.isInteger(body.total) ||
    (body.total as number) < 0 ||
    body.items.length > size
  )
    throw new Error("Front desk answered a different page");
  const items = body.items.flatMap((it: unknown) => {
    if (!isRaw(it)) return [];
    const files = it.files;
    const body = typeof it.text === "string" ? it.text : "";
    const ok =
      text(it.id) &&
      validTime(it.at) &&
      text(it.sender) &&
      oneOf(it.role, ["user", "front-desk"]) &&
      (it.queued === undefined || typeof it.queued === "boolean") &&
      (files === undefined ||
        files === null ||
        (Array.isArray(files) &&
          files.every(
            (f) =>
              isRaw(f) &&
              typeof f.name === "string" &&
              typeof f.type === "string" &&
              typeof f.size === "number",
          ))) &&
      (it.media === undefined ||
        it.media === null ||
        (Array.isArray(it.media) &&
          it.media.every(
            (f) =>
              isRaw(f) &&
              typeof f.id === "string" &&
              /^[\w-]{1,100}$/.test(f.id) &&
              Number.isInteger(f.n) &&
              typeof f.name === "string" &&
              typeof f.type === "string" &&
              typeof f.size === "number" &&
              (f.caption === undefined || typeof f.caption === "string"),
          ))) &&
      (it.linked === undefined ||
        it.linked === null ||
        (Array.isArray(it.linked) && it.linked.every(isReplyFile))) &&
      (it.views === undefined ||
        it.views === null ||
        (Array.isArray(it.views) && it.views.every(isChatView))) &&
      (it.steps === undefined ||
        it.steps === null ||
        (Array.isArray(it.steps) &&
          it.steps.every(
            (st) =>
              isRaw(st) &&
              (st.tool_calls == null ||
                (Array.isArray(st.tool_calls) && st.tool_calls.every(isRaw))),
          ))) &&
      (it.received === undefined ||
        it.received === null ||
        (Array.isArray(it.received) &&
          it.received.every(
            (r) =>
              isRaw(r) &&
              text(r.id) &&
              oneOf(r.kind, ["message", "notice", "scheduled"]) &&
              typeof r.name === "string" &&
              typeof r.text === "string",
          ))) &&
      (body.trim() !== "" ||
        (it.role === "front-desk" &&
          (it.quiet === true ||
            it.hidden === true ||
            it.said === true ||
            (Array.isArray(it.earlier) && it.earlier.length > 0) ||
            (Array.isArray(it.started) && it.started.length > 0))) ||
        (Array.isArray(it.received) && it.received.length > 0) ||
        (Array.isArray(files) && files.length > 0) ||
        (Array.isArray(it.media) && it.media.length > 0) ||
        (Array.isArray(it.linked) && it.linked.length > 0) ||
        (it.running === true && it.role === "front-desk"));
    return ok
      ? [
          {
            ...it,
            text: body,
            quiet: it.quiet === true && it.role === "front-desk",
            ...(Array.isArray(it.linked) && {
              linked: it.linked.map(withFileAbout),
            }),
            // only a desk's own reply can be tidied away; a person's message always shows
            hidden: it.hidden === true && it.role === "front-desk",
            auto: it.auto === true,
            spoken: it.role === "user" && it.spoken === true,
            earlier: Array.isArray(it.earlier)
              ? it.earlier.filter((e): e is string => typeof e === "string")
              : undefined,
            ref:
              isRaw(it.ref) &&
              typeof it.ref.card === "string" &&
              typeof it.ref.title === "string"
                ? {
                    card: it.ref.card,
                    title: it.ref.title,
                    ...(typeof it.ref.task === "string" &&
                    TASK_ID.test(it.ref.task)
                      ? { task: it.ref.task }
                      : {}),
                  }
                : undefined,
            task:
              typeof it.task === "string" && TASK_ID.test(it.task)
                ? it.task
                : undefined,
            answers:
              it.role === "front-desk" && text(it.answers)
                ? it.answers
                : undefined,
          } as ChatItem,
        ]
      : [];
  });
  // a task id and its state in words; anything else is left out
  const threads = isRaw(body.threads)
    ? Object.fromEntries(
        Object.entries(body.threads).filter(
          ([k, v]) => TASK_ID.test(k) && typeof v === "string",
        ),
      )
    : undefined;
  return {
    running: body.running === true,
    total: body.total,
    offset: body.offset,
    page_size: body.page_size,
    items,
    ...(threads ? { threads } : {}),
  } as Conversation;
}

/** Messages per chat page: the first view and each older page. 50 keeps a day or two of a busy desk on screen. */
export const PAGE_SIZE = 50;
/** How long a chat page read ahead stays fresh; the chat stream keeps it current after that. */
export const IDLE_POLL_MS = 15_000;
/** A sent message stops counting as unanswered after this long without Front desk picking it up. */
export const UNANSWERED_MS = 120_000;
/** dashboard-go's limit on one message, in UTF-8 bytes. */
export const MAX_TEXT_BYTES = 8 << 10;

/** dashboard-go's limits on attachments: files per message, bytes per file, bytes per message. */
export const MAX_FILES = 5;
export const MAX_FILE_BYTES = 10 << 20;
export const MAX_UPLOAD_BYTES = 25 << 20;

export const statusKey = ["front-desk-status", 1] as const;
export const tasksKey = ["front-desk-tasks", 1] as const;
/** The page's list: the open tasks only (the service's ?open=1), about 1% of the whole list; the whole one is read only
 * when the page shows a finished task it can't read otherwise (ios-safari-perf, web-desk-light). */
export const openTasksKey = ["front-desk-tasks", 1, "open"] as const;
export const doneTasksKey = ["front-desk-done-tasks", 1] as const;
/** One task read alone: one the page shows that the open list doesn't hold (a finished one opened by its link, or one
 * that finished while on screen). */
export const oneTaskKey = (id: string) =>
  ["front-desk-tasks", 1, "one", id] as const;
export const alertsKey = ["front-desk-alerts", 1] as const;
export const aiUsageKey = ["front-desk-ai-usage", 1] as const;
export const deskAccountsKey = ["front-desk-desk-accounts", 1] as const;
export const switchKey = ["front-desk-switch", 1] as const;

export type FactorySwitch = { state: "on" | "off"; by?: string; at?: string };

export function normalizeSwitch(body: unknown): FactorySwitch {
  const r = (body ?? {}) as Raw;
  if (r.state !== "on" && r.state !== "off")
    throw new Error("factory switch reply lacks a state");
  return {
    state: r.state,
    by: typeof r.by === "string" && r.by ? r.by : undefined,
    at: validTime(r.at) ? (r.at as string) : undefined,
  };
}
export const conversationKey = ["front-desk-conversation", 1] as const;
/** Main chat, newest first; live includes the running turn's steps. */
export const conversationParams = (offset: number) =>
  new URLSearchParams({
    offset: String(offset),
    page_size: String(PAGE_SIZE),
    live: "1",
    view: "all",
  });

/** The offset of the page after `last`, or undefined when the oldest message is loaded. A page can hold fewer
 * items than its size when the service leaves one out, so the next page starts a full page on. */
export const nextOffset = (last: Conversation) => {
  const next = last.offset + last.page_size;
  return next < last.total ? next : undefined;
};

/** The task's Now line without the "Now:" some lines start with; empty when it has none. */
export const nowLine = (task: Task) =>
  (task.status_line ?? "").replace(/^now:\s*/i, "").trim();

/** The person a desk belongs to: a loop desk's owner, otherwise the desk's own name. */
export const deskPerson = (d: Desk) =>
  d.owner && d.owner !== d.id ? d.owner : d.name;
/** The login of the person a desk belongs to (deskPerson): the user’s, or the teammate's email their desk is named for. */
export const deskOwner = (d: Desk) => {
  const who = deskPerson(d).toLowerCase();
  return who;
};
/** Whether a task is a person's own: asked for by one of their desks, or with an open card waiting on one of them (or
 * shown on the desk on screen, where a card no desk asked for waits on its owner). */
export function ownTasks(
  desks: Desk[],
  owner: string,
  cards: Approval[],
  shown: (a: Approval) => boolean,
) {
  const theirs = new Set(
    desks.filter((d) => deskOwner(d) === owner).map((d) => d.id),
  );
  const waiting = new Set(
    cards
      .filter((a) => theirs.has(a.desk ?? "") || shown(a))
      .map((a) => a.task),
  );
  return (t: Task) => theirs.has(t.asker ?? "") || waiting.has(t.id);
}
/** The tasks the task list holds: the own ones, where the layout lists only those, and with a search every desk's that
 * match. */
export const listedTasks = (
  tasks: Task[],
  search: string,
  own: (t: Task) => boolean = () => true,
) =>
  tasks.filter((t) =>
    search
      ? [t.title, nowLine(t), t.id].some((text) =>
          text.toLowerCase().includes(search),
        )
      : own(t),
  );
/** Whether a desk belongs to someone other than the viewer. */
export const isOtherDesk = (d: Desk, viewer: FrontDeskViewer) =>
  deskPerson(d).toLowerCase() !== senderName(viewer.login).toLowerCase();
export const capital = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);
/** A loop desk by its agent name, such as "Discord", and its owner ("the user") only for a viewer who doesn't own it. */
export const deskLabel = (d: Desk, viewer: string) => {
  if (!d.loop || !d.owner || d.owner === d.id)
    return { name: d.name, owner: "" };
  const owner =
    d.owner === senderName(viewer).toLowerCase() ? "" : capital(d.owner);
  return { name: d.loop, owner };
};
/** A desk as one line names it: "Discord" to its owner, "Discord (the user)" to everyone else; a person's desk by name. */
export const deskName = (d: Desk, viewer: string) => {
  const { name, owner } = deskLabel(d, viewer);
  return owner ? `${name} (${owner})` : name;
};
/** A desk's title: a loop desk by its agent name alone, a person's desk as "Front desk – <name>". */
export const deskTitle = (d: Desk, viewer: string) =>
  d.loop && d.owner && d.owner !== d.id
    ? deskName(d, viewer)
    : `Front desk – ${deskName(d, viewer)}`;
/** Whose desk an admin is looking at: "the user’s Discord desk", or "the user’s desk". */
export const deskWhose = (d: Desk) =>
  d.loop && d.owner && d.owner !== d.id
    ? `${capital(d.owner)}'s ${d.loop} desk`
    : `${d.name}'s desk`;

/** The sender as people know them: the user, or a teammate's login without the company domain. */
export const senderName = (sender: string) =>
  sender.includes("@") ? sender.slice(0, sender.lastIndexOf("@")) : sender;

export const workedFor = (ms: number) => {
  const s = Math.max(1, Math.round(ms / 1000));
  return s < 60 ? `${s}s` : `${Math.floor(s / 60)}m ${s % 60}s`;
};

const plural = (n: number, one: string, many: string) =>
  n === 1 ? one : `${n} ${many}`;

/** The folded line of a turn that began with received messages, naming who sent them: "Message from stats-instant". */
export const foldSummary = (received: Received[]) => {
  const messages = received.filter((r) => r.kind === "message");
  const notices = received.length - messages.length;
  // name the senders only when every message has one, so none is left out
  const named = messages.every((r) => r.name?.trim());
  const names = [...new Set(messages.map((r) => r.name))];
  const parts = [
    messages.length && named
      ? `${messages.length === 1 ? "Message" : "Messages"} from ${names.join(", ")}`
      : messages.length
        ? plural(messages.length, "a message", "messages")
        : "",
    notices ? plural(notices, "a notification", "notifications") : "",
  ].filter(Boolean);
  const line = parts.join(", ");
  return line.charAt(0).toUpperCase() + line.slice(1);
};

export const utf8Bytes = (s: string) => new TextEncoder().encode(s).length;

/** The characters of `text` to show: the whole text, or what a typing effect has revealed after `ms`. */
export const typedLength = (shown: number, total: number, dtMs: number) => {
  // finish within about a second however long the block is
  const perSecond = Math.max(60, total);
  return Math.min(
    total,
    shown + Math.max(1, Math.round((perSecond * dtMs) / 1000)),
  );
};

/** An attachment's bytes, through dashboard-go, which needs the signed-in session. */
export const fileUrl = (id: string, position: number) =>
  factoryFileUrl(
    `/admin/factory/front-desk/files/${encodeURIComponent(id)}/${position}`,
  );

/** A file Front desk sent, through dashboard-go, which needs the signed-in session. */
export const mediaUrl = (m: Pick<ChatMedia, "id" | "n">) =>
  factoryFileUrl(
    `/admin/factory/front-desk/media/${encodeURIComponent(m.id)}/${m.n}`,
  );

/** The types the file route displays inline as a picture. */
export const isInlineImage = (type: string) => KIND_OF_TYPE[type] === "image";

export function formatSize(bytes: number) {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(0)} KB`;
  if (bytes < 1024 ** 3) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  return `${(bytes / 1024 ** 3).toFixed(1)} GB`;
}

/** What is wrong with adding `incoming` to the files already chosen, or null when it fits. */
export function fileProblem(current: File[], incoming: File[]): string | null {
  if (current.length + incoming.length > MAX_FILES)
    return `At most ${MAX_FILES} files per message`;
  for (const f of incoming) {
    if (f.size === 0) return `${f.name} is empty`;
    if (f.size > MAX_FILE_BYTES)
      return `${f.name} is ${formatSize(f.size)}; the limit is ${MAX_FILE_BYTES >> 20} MB per file`;
  }
  const total = [...current, ...incoming].reduce((n, f) => n + f.size, 0);
  if (total > MAX_UPLOAD_BYTES)
    return `Files total ${formatSize(total)}; the limit is ${MAX_UPLOAD_BYTES >> 20} MB per message`;
  return null;
}
