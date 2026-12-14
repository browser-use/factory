import { apiService } from "./api";
import type { LeadSegment } from "./front-desk";
import { pageParams, parsePage, parseText } from "./paging";

export type Severity = "critical" | "high" | "medium" | "low" | "info";

/** A legacy staff label, still read from older issue responses. */
type Outcome = {
  label: string;
  ref: string | null;
  note: string | null;
  by: string | null;
  at: string | null;
};

/** A kept review finding ("f:<finding id>") or a manual issue ("m:<n>"). */
export type Issue = {
  id: string;
  source: "review" | "manual";
  title: string;
  summary: string | null;
  abuse: string | null;
  severity: Severity;
  lane: string | null;
  category: string | null;
  area: string | null;
  notes: string | null;
  repo: string | null;
  pr: number | null;
  pr_title: string | null;
  pr_url: string | null;
  file: string | null;
  line: number | null;
  file_url: string | null;
  review_id: string | null;
  finding_id: number | null;
  status: "open" | "closed";
  // absent until the backend that sends statuses is live; see stateOf
  state?: IssueState;
  state_ref?: string | null;
  state_note?: string | null;
  linked_pr?: string | null;
  reported_severity?: Severity;
  // absent until the backend that sends types is live
  type?: IssueType | null;
  outcome: Outcome | null;
  closing_pr: string | null;
  opened_at: string | null;
  closed_at: string | null;
  by: string | null;
  created_by?: string | null;
};

/** A manual issue as staff write it; an edit replaces every field, so category and pr ride along unchanged. */
export type IssueBody = {
  repo: string | null;
  severity: Severity;
  title: string;
  summary: string | null;
  abuse: string | null;
  area: string | null;
  category: string | null;
  pr: number | null;
  file: string | null;
  line: number | null;
  notes: string | null;
};

/** One page of issues; total counts every match of the status, counts every match of the other filters. */
export type IssueList = {
  issues: Issue[];
  total: number;
  counts: Partial<Record<IssueStatus, number>>;
};

export const manualId = (i: Issue) => i.id.replace(/^m:/, "");

// the frontend deploys before the backend; an older response maps grades to statuses as the migration does
const FROM_GRADE: Record<string, IssueState> = {
  fixed: "done",
  "will-fix": "todo",
  "by-design": "canceled",
  "wont-fix": "canceled",
  wrong: "canceled",
};
export const stateOf = (i: Issue): IssueState => {
  const g = i.outcome?.label;
  if (i.state) return i.state;
  // a manual issue closed under any grade is done
  if (i.source === "manual" && g) return g === "will-fix" ? "todo" : "done";
  return FROM_GRADE[g ?? ""] ?? "todo";
};

export const PAGE_SIZE = 50;
// The API rejects offsets past 1,000,000.
const MAX_PAGE = 1_000_000 / PAGE_SIZE + 1;

/** A list's sort column, by its lowercased header, as the API takes it; none is the API's default order. */
export type Sort<K extends string> = { sort?: K; dir?: "asc" | "desc" };

// dir stays out of the URL for asc and without a sort
const parseSort = <K extends string>(
  s: Record<string, unknown>,
  keys: readonly K[],
): Sort<K> => {
  const sort = keys.find((k) => k === s.sort);
  return { sort, dir: sort && s.dir === "desc" ? "desc" : undefined };
};

const setSort = (p: URLSearchParams, s: Sort<string>) => {
  if (!s.sort) return;
  p.set("sort", s.sort);
  p.set("dir", s.dir ?? "asc");
};

// Linear-style statuses with their picker key; the last three are closed. Review grades stay separate.
// Backlog is only on older issues: no one sets it any more (a filed issue starts its worker), so the picker leaves it out.
export const ISSUE_STATES = [
  ["backlog", "Backlog", ""],
  ["todo", "Todo", "t"],
  ["in_progress", "In progress", "i"],
  ["in_review", "In review", "r"],
  ["done", "Done", "d"],
  ["canceled", "Canceled", "c"],
  ["duplicate", "Duplicate", "u"],
] as const;
export type IssueState = (typeof ISSUE_STATES)[number][0];
export const PICK_STATES = ISSUE_STATES.filter(([s]) => s !== "backlog");
export const ISSUE_STATUSES = [
  ["open", "Open"],
  ["closed", "Closed"],
  ["all", "All"],
  ...ISSUE_STATES.map(([v, l]) => [v, l] as const),
] as const;
export type IssueStatus = (typeof ISSUE_STATUSES)[number][0];
// what kind of work an issue is; an issue may have none yet
export const ISSUE_TYPES = [
  ["bug", "Bug"],
  ["improvement", "Improvement"],
  ["feature", "Feature"],
  ["investigation", "Investigation"],
] as const;
export type IssueType = (typeof ISSUE_TYPES)[number][0];
/** The type filter: every issue (""), one type, or none for issues without one. */
export type IssueTypeFilter = "" | IssueType | "none";
export const typeName = (t: IssueType | null | undefined) =>
  ISSUE_TYPES.find(([v]) => v === t)?.[1] ?? null;
// low and info stay hidden until "All severities" or one of them is picked
export const DEFAULT_SEVERITY = "critical,high,medium";

// the columns the API can sort the Issues list by
export const ISSUE_SORTS = [
  "priority",
  "status",
  "issue",
  "area",
  "age",
] as const;

// severity "all" in the URL is every severity; no severity is DEFAULT_SEVERITY
export type IssueSearch = {
  repo?: string;
  status?: IssueStatus;
  severity?: Severity | "all";
  type?: IssueType | "none";
  lane?: string;
  q?: string;
  page?: number;
} & Sort<string>;
export type IssueQuery = {
  repo: string;
  status: IssueStatus;
  severity: string;
  type: IssueTypeFilter;
  lane: string;
  q: string;
  page: number;
} & Sort<string>;

export const parseIssueSearch = (s: Record<string, unknown>): IssueSearch => {
  const q = parseText(s.q).slice(0, 200);
  return {
    repo: parseText(s.repo).slice(0, 200) || undefined,
    status: ISSUE_STATUSES.find(([v]) => v === s.status)?.[0],
    severity:
      s.severity === "all" ? "all" : SEVERITIES.find((v) => v === s.severity),
    type:
      s.type === "none" ? "none" : ISSUE_TYPES.find(([v]) => v === s.type)?.[0],
    lane: ORDER.find((v) => v === s.lane),
    q: q || undefined,
    page: parsePage(s.page, MAX_PAGE),
    ...parseSort(s, ISSUE_SORTS),
  };
};

export const issueQuery = (s: IssueSearch): IssueQuery => ({
  repo: s.repo ?? "all",
  status: s.status ?? "open",
  severity: s.severity === "all" ? "" : (s.severity ?? DEFAULT_SEVERITY),
  type: s.type ?? "",
  lane: s.lane ?? "",
  q: s.q ?? "",
  page: s.page ?? 1,
  sort: s.sort,
  dir: s.dir,
});

export const issueKey = (q: IssueQuery) =>
  [
    "factory-issues",
    q.repo,
    q.status,
    q.severity,
    q.type,
    q.lane,
    q.q,
    q.page,
    q.sort,
    q.dir,
  ] as const;

export const issueParams = (q: IssueQuery) => {
  const p = new URLSearchParams({
    status: q.status,
    ...pageParams(q.page, PAGE_SIZE),
  });
  // the API reads repo=all as a repository name, so every repo means no filter
  if (q.repo !== "all") p.set("repo", q.repo);
  if (q.severity) p.set("severity", q.severity);
  if (q.type) p.set("type", q.type);
  if (q.lane) p.set("lane", q.lane);
  if (q.q) p.set("q", q.q);
  setSort(p, q);
  return p;
};

export const issues = {
  list: (q: IssueQuery, signal?: AbortSignal) =>
    apiService.getIssues(issueParams(q), signal),
  create: (b: IssueBody) => apiService.createIssue(b),
  update: (n: string, b: IssueBody) => apiService.updateIssue(n, b),
  setSeverity: (id: string, s: Severity) => apiService.setIssueSeverity(id, s),
  setStatus: (id: string, status: IssueState, ref?: string, note?: string) =>
    apiService.setIssueStatus(id, status, ref, note),
};

export const ORDER = ["security", "infra", "performance"];

const NAMES: Record<string, string> = {
  security: "Security",
  infra: "Infra",
  performance: "Performance",
};
export const laneName = (l: string) => NAMES[l] ?? l;

export const SEVERITIES: Severity[] = [
  "critical",
  "high",
  "medium",
  "low",
  "info",
];
export type OverviewTile = { n: number; prev: number; spark: number[] };

/** A customer ranked by its live fixes over the weekly trend. */
export type TopCustomer = {
  name: string;
  fixes: number;
  reported: number;
};

/** The open issues of one type someone is on: building (in progress) or in review. */
export type NowCount = { building: number; review: number };

/** The counts of the live strip at the top of Stats: GET /admin/factory/now. What went live comes from the shipped
 * changes. */
export type IssuesNow = {
  fixing: NowCount;
  adding: NowCount;
  /** missing from a backend before the Stats top */
  open?: OpenIssues;
};

/** Every open issue by what is happening to it, the last 7 days' flow, and the parked ones with their reasons. */
export type OpenIssues = {
  total: number;
  fixing: number;
  building: number;
  not_started: number;
  opened_7d: number;
  closed_7d: number;
  parked: { id: string; title: string; reason: string | null }[];
};

/** One merged pull request and how it went live: GET /admin/factory/shipped. */
export type ShippedChange = {
  repo: string;
  pr: number;
  title: string;
  url: string;
  segment: LeadSegment;
  /** its issue's type; other with no issue or no type */
  type: IssueType | "other";
  /** the parts it changed, from its area labels or its repo; missing from a backend before them */
  areas?: string[];
  /** labelled impact:customer */
  customer?: boolean;
  issue: {
    id: string;
    type: IssueType | null;
    title: string;
    opened_at: string;
  } | null;
  task: string | null;
  merged_at: string;
  /** null while merged but not deployed */
  live_at: string | null;
};

/** An earlier IST month (2026-10) with how many pull requests merged in it on each side. */
export type ShippedMonth = { month: string; product: number; factory: number };

/** The changes merged since a day, or in one month, newest first; months are the earlier months to jump to. */
export type Shipped = {
  as_of: string;
  since: string;
  changes: ShippedChange[];
  months?: ShippedMonth[];
};

/** How far back the strip reads the shipped changes: its week, and fixes that went live long after merging. */
export const shippedSince = (now = new Date()) =>
  new Date(now.getTime() - 30 * 86_400_000).toISOString().slice(0, 10);
export const shippedKey = (since: string) =>
  ["factory", "shipped", since] as const;
/** One earlier month's changes, read when Jump to picks it. */
export const shippedMonthKey = (month: string) =>
  ["factory", "shipped", "month", month] as const;

export type FactoryOverview = {
  segment: LeadSegment;
  /** false while Front desk can't sort the pull requests: everything then counts as product */
  sorted: boolean;
  days: number;
  deploys: OverviewTile;
  prs_per_deploy: number;
  shipped: OverviewTile;
  /** shipped pull requests grouped by the service's labels */
  parts: Record<string, number>;
  /** shipped pull requests labelled impact:customer; the rest are the side's other work */
  customer: number;
  weeks: {
    week: string;
    reported: number;
    found: number;
    // null in weeks without a timed fix; older backends omit them
    median_hours?: number | null;
    slowest_hours?: number | null;
  }[];
  // customers with the most live fixes over the weekly trend; older backends omit it
  top_customers?: TopCustomer[];
};

/** The overview's URL search: the side shown (Product is the bare URL). */
export type OverviewSearch = { view?: "internal" };

export const parseOverviewSearch = (
  s: Record<string, unknown>,
): OverviewSearch => ({
  view: s.view === "internal" ? "internal" : undefined,
});

/** The service's name for a side: the factory is what the page calls Internal. */
export const segmentOf = (view: OverviewSearch["view"]): LeadSegment =>
  view === "internal" ? "factory" : "product";

// v5: without the fixes list; the version keeps browsers from reading a cached older shape
export const overviewKey = (segment: LeadSegment) =>
  ["factory-overview", 5, segment] as const;

export const overviewParams = (segment: LeadSegment) =>
  new URLSearchParams({ segment });

/** The Issue flow section of Stats (GET /admin/factory/issue-flow): issues in progress or in review, oldest change first,
 * and the last weeks (IST Monday to Sunday) oldest first. */
export type IssueFlow = {
  /** The oldest recorded change; before it only each issue's latest state is known. Null while nothing is recorded. */
  history_from: string | null;
  active: {
    id: string;
    title: string;
    state: string;
    opened_at: string;
    /** When it moved to its state; null when an open PR only shows it in review. */
    state_at: string | null;
  }[];
  weeks: {
    start: string;
    opened: number;
    closed: number;
    done: number;
    median_done_hours: number | null;
  }[];
};

/** What an open issue waits on (GET /admin/factory/front-desk/live/issue-waits), by the tasks that work on it. */
export type IssueWait = {
  on: "you" | "teammate" | "wait" | "release" | "pr" | "worker" | "nobody";
  task?: string;
  detail?: string;
};
export type IssueWaits = Record<string, IssueWait>;
