import {
  Menu,
  MenuCheckboxItem,
  MenuContent,
  MenuTrigger,
} from "@/components/ui/menu";
import { ChevronDown } from "lucide-react";
import { instant } from "@/lib/instant";
import { instantly } from "@/lib/keyboard-instant";
import {
  keepPreviousData,
  useMutation,
  useQueryClient,
} from "@tanstack/react-query";
import { useNavigate, useSearch } from "@tanstack/react-router";
import type {
  RowSelectionState,
  Table as TanTable,
} from "@tanstack/react-table";
import { useEffect, useRef, useState } from "react";
import { ErrorLine, ReadState } from "@/components/factory/Card";
import { ServerTable, useServerTable } from "@/components/kx/ServerTable";
import { Shell } from "@/components/kx/Shell";
import {
  Collapsible,
  CollapsibleContent,
  type CollapsibleController,
  CollapsibleTrigger,
  createCollapsibleController,
} from "@/components/ui/collapsible";
import { useDashboardRead, useDashboardScope } from "@/lib/dashboard-query";
import {
  DEFAULT_SEVERITY,
  ISSUE_SORTS,
  type Issue,
  type IssueList,
  type IssueBody,
  type IssueSearch,
  issueKey,
  issueQuery,
  ISSUE_STATES,
  PICK_STATES,
  type IssueState,
  issues,
  laneName,
  manualId,
  ORDER,
  SEVERITIES,
  stateOf,
  type Severity,
} from "@/lib/factory";
import { ignoreKey } from "@/lib/keys";
import { int } from "@/lib/kpi/format";
import { useUrlSearchBox } from "@/hooks/use-url-search-box";
import {
  type Ask,
  AskForm,
  StatusFilter,
  StatusNote,
  statusLead,
  StatusPicker,
} from "./IssueStatus";
import { Age } from "./Age";
import { MessageMarkdown } from "./MessageMarkdown";
import { Pager } from "./Pager";
import { PRIORITY_NAME, PriorityIcon, StatusIcon } from "./Icons";
import { type PhoneGroup, PhoneBar, PhoneList } from "./PhoneList";
import { SeverityPicker } from "./Severity";
import { IssueTypeLabel, TypeFilter } from "./IssueType";

const KEYS: [string, [string, string][]][] = [
  [
    "Issues",
    [
      ["j k", "next / previous issue"],
      ["enter", "open or close the issue"],
      ["x", "select the issue; keys then act on every selected one"],
      ["shift p", "set the priority"],
      ["p 1-5", "urgent, high, medium, low, no priority"],
      ["s", "set the status"],
      [
        "t i r d c u",
        "todo, in progress, in review, done, canceled, duplicate",
      ],
      ["d", "mark done"],
      ["shift d", "mark done with a link or note"],
      ["esc", "close the picker, then clear the selection"],
    ],
  ],
];

/** A priority or status change to some issues. */
type IssueChange = { ids: string[] } & (
  | { severity: Severity }
  | { state: IssueState; ref?: string; note?: string }
);

/** The issue as it will be once the service has made the change. */
/** A form field picked from a short list, in the app's own menu instead of the browser's select. */
function FormPick({
  label,
  value,
  choices,
  onPick,
}: {
  label: string;
  value: string;
  choices: (readonly [string, string])[];
  onPick: (v: string) => void;
}) {
  const name = choices.find(([v]) => v === value)?.[1] ?? value;
  return (
    // biome-ignore lint/a11y/noLabelWithoutControl: MenuTrigger renders the label's button.
    <label>
      {label}
      <Menu>
        <MenuTrigger
          render={
            <button
              type="button"
              className="input sf"
              aria-label={`${label}: ${name}`}
            />
          }
        >
          {name}
          <ChevronDown size={14} aria-hidden />
        </MenuTrigger>
        <MenuContent align="start">
          {choices.map(([v, l]) => (
            <MenuCheckboxItem
              key={v || "none"}
              value={v || "none"}
              checked={v === value}
              closeOnSelect
              onCheckedChange={() => onPick(v)}
            >
              {l}
            </MenuCheckboxItem>
          ))}
        </MenuContent>
      </Menu>
    </label>
  );
}

function changed(i: Issue, c: IssueChange): Issue {
  if (!c.ids.includes(i.id)) return i;
  return "severity" in c
    ? { ...i, severity: c.severity }
    : {
        ...i,
        state: c.state,
        state_ref: c.ref ?? null,
        state_note: c.note ?? null,
      };
}

/** Runs one write per issue, four at a time to stay within the backend's connection pool, and waits for all of them
 * so the refetch after it sees every one; then fails with the first error. */
async function settled(ids: string[], write: (id: string) => Promise<unknown>) {
  let failed: unknown;
  for (let n = 0; n < ids.length; n += 4) {
    for (const r of await Promise.allSettled(ids.slice(n, n + 4).map(write)))
      if (r.status === "rejected") failed ??= r.reason;
  }
  if (failed) throw failed;
}

/** An issue saved with an empty title still gets a word in its row, so the row does not read as blank. */
const UNTITLED = <span className="text-muted-foreground">Untitled</span>;

/** The title and the line under it, opening to the summary, notes and links. */
function Title({
  i,
  onEdit,
  controllers,
}: {
  i: Issue;
  onEdit: (i: Issue) => void;
  controllers: Map<string, CollapsibleController>;
}) {
  const [controller] = useState(createCollapsibleController);
  useEffect(() => {
    controllers.set(i.id, controller);
    return () => {
      controllers.delete(i.id);
    };
  }, [controllers, i.id, controller]);
  return (
    <>
      <Collapsible className="iss" controller={controller}>
        <CollapsibleTrigger title={i.summary ?? undefined}>
          <span dir="auto" className="min-w-0 truncate" title={i.title}>
            {i.title || UNTITLED}
          </span>
        </CollapsibleTrigger>
        <CollapsibleContent hiddenUntilFound>
          {i.summary ? (
            <MessageMarkdown text={i.summary} className="iss-sum" />
          ) : null}
          {i.notes ? (
            <MessageMarkdown text={i.notes} className="iss-sum" />
          ) : null}
          <File i={i} />
          <IssuePR i={i} className="ul dim" />
          {i.source === "manual" ? (
            <button type="button" className="ul dim" onClick={() => onEdit(i)}>
              Edit issue
            </button>
          ) : null}
        </CollapsibleContent>
      </Collapsible>
      <IssueLine i={i} />
    </>
  );
}

/** The line under the title: the status link, the abuse line (set on security issues, the reason to act, so shown
 * without opening the row) and the status note. It is one line, kept when empty, so every row has one height; hover
 * shows it whole. */
function IssueLine({ i }: { i: Issue }) {
  // the same words as the line, in its order, so a cut line reads whole on hover
  const full = [...statusLead(i), i.abuse, i.state_note]
    .filter(Boolean)
    .join("\n");
  return (
    <span className="iss-line" title={full || undefined}>
      <StatusNote
        i={i}
        between={
          i.abuse ? <span className="iss-abuse">{i.abuse}</span> : undefined
        }
      />
    </span>
  );
}

function IssuePR({ i, className }: { i: Issue; className: string }) {
  if (!i.review_id) return null;
  const url =
    i.pr_url ??
    (i.repo && i.pr ? `https://github.com/${i.repo}/pull/${i.pr}` : null);
  return url ? (
    <a href={url} className={className} target="_blank" rel="noreferrer">
      Open PR on GitHub
    </a>
  ) : null;
}

function File({ i }: { i: Issue }) {
  if (!i.file) return null;
  const text = `${i.file}${i.line ? `:${i.line}` : ""}`;
  return i.file_url ? (
    <a
      className="ul file"
      href={i.file_url}
      target="_blank"
      rel="noreferrer"
      title={text}
    >
      {text}
    </a>
  ) : (
    <span className="file" title={text}>
      {text}
    </span>
  );
}

const area = (i: Issue) => (i.lane ? laneName(i.lane) : (i.area ?? ""));

const blank = (repo: string): IssueBody => ({
  repo: repo === "all" ? null : repo,
  severity: "medium",
  title: "",
  summary: null,
  abuse: null,
  area: null,
  category: null,
  pr: null,
  file: null,
  line: null,
  notes: null,
});

const bodyOf = (i: Issue): IssueBody => ({
  repo: i.repo,
  severity: i.severity,
  title: i.title,
  summary: i.summary,
  abuse: i.abuse,
  area: i.area,
  category: i.category,
  pr: i.pr,
  file: i.file,
  line: i.line,
  notes: i.notes,
});

/** Adds a manual issue, or replaces one when editing. */
function IssueForm({
  editing,
  init,
  onDone,
}: {
  editing: Issue | null;
  init: IssueBody;
  onDone: () => void;
}) {
  const qc = useQueryClient();
  const scope = useDashboardScope();
  const [b, setB] = useState(init);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const set = (k: keyof IssueBody, v: string) =>
    setB({
      ...b,
      [k]: k === "line" ? (v ? Number(v) : null) : v.trim() ? v : null,
    });
  const save = async () => {
    setBusy(true);
    setErr(null);
    try {
      const body = { ...b, title: b.title.trim() };
      await (editing
        ? issues.update(manualId(editing), body)
        : issues.create(body));
      await qc.invalidateQueries({
        queryKey: [...scope.key, "factory-issues"],
      });
      onDone();
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  const text = (k: keyof IssueBody, label: string, area = false) => {
    const v = b[k] == null ? "" : String(b[k]);
    return area ? (
      <label className="wide2">
        {label}
        <textarea
          className="input"
          rows={2}
          value={v}
          onChange={(e) => set(k, e.target.value)}
        />
      </label>
    ) : (
      <label>
        {label}
        <input
          className="input"
          value={v}
          onChange={(e) => set(k, e.target.value)}
        />
      </label>
    );
  };
  return (
    <section className="card">
      <form
        className="iss-form"
        aria-label={editing ? "Edit issue" : "Add issue"}
        onSubmit={(e) => {
          e.preventDefault();
          save();
        }}
      >
        <label className="wide2">
          Title
          <input
            className="input"
            required
            pattern=".*\S.*"
            value={b.title}
            onChange={(e) => setB({ ...b, title: e.target.value })}
          />
        </label>
        <FormPick
          label="Severity"
          value={b.severity}
          choices={SEVERITIES.map((s) => [s, s] as const)}
          onPick={(v) => setB({ ...b, severity: v as Severity })}
        />
        <label>
          Repository
          <input
            className="input"
            value={b.repo ?? ""}
            placeholder="your-org/your-repo"
            onChange={(event) =>
              setB({ ...b, repo: event.target.value || null })
            }
          />
        </label>
        {text("area", "Area")}
        {text("file", "File")}
        <label>
          Line
          <input
            className="input"
            type="number"
            min={1}
            value={b.line ?? ""}
            onChange={(e) => set("line", e.target.value)}
          />
        </label>
        {text("summary", "Summary", true)}
        {text("abuse", "How it can be abused", true)}
        {text("notes", "Notes", true)}
        <span className="acts">
          <button type="submit" className="btn" disabled={busy}>
            {editing ? "Save issue" : "Add issue"}
          </button>
          <button type="button" className="btn ghost" onClick={onDone}>
            Cancel
          </button>
          {err ? <span className="err">{err}</span> : null}
        </span>
      </form>
    </section>
  );
}

export default function Issues() {
  const navigate = useNavigate();
  const search = useSearch({ from: "/factory/issues" });
  const query = issueQuery(search);
  const [form, setForm] = useState<{ editing: Issue | null } | null>(null);
  // a filter change starts over at page 1; defaults stay out of the URL
  const pick = (next: Partial<IssueSearch>, replace = false) =>
    navigate({
      to: "/factory/issues",
      replace,
      search: (s: IssueSearch) => {
        const r = { ...s, ...next, page: undefined };
        return {
          ...r,
          repo: r.repo === "all" ? undefined : r.repo,
          status: r.status === "open" ? undefined : r.status,
          type: r.type || undefined,
          lane: r.lane || undefined,
          q: r.q || undefined,
          dir: r.sort && r.dir === "desc" ? r.dir : undefined,
        };
      },
    });
  const [typed, setTyped] = useUrlSearchBox(query.q, (q, replace) =>
    pick({ q }, replace),
  );
  const res = useDashboardRead(
    issueKey(query),
    (signal) => issues.list(query, signal),
    true,
    { ...instant, placeholderData: keepPreviousData },
  );
  const rows = res.data?.issues;
  // a filtered view that finds nothing offers the way back, not a dead end
  const narrowed =
    query.q !== "" ||
    query.lane !== "" ||
    query.repo !== "all" ||
    query.status !== "open" ||
    query.type !== "" ||
    query.severity !== DEFAULT_SEVERITY;
  const reset = () => {
    // the box too, or a search still waiting to be written would come back
    setTyped("");
    pick({
      q: "",
      lane: "",
      repo: "all",
      status: "open",
      type: undefined,
      severity: undefined,
    });
  };
  const counts = res.data?.counts;
  const edit = (i: Issue) => setForm({ editing: i });
  const qc = useQueryClient();
  const scope = useDashboardScope();
  // focus follows its issue as saves re-sort the list; if the issue left, it stays at the old position
  const [focus, setFocus] = useState<{ id: string; i: number } | null>(null);
  const found = focus ? (rows?.findIndex((r) => r.id === focus.id) ?? -1) : -1;
  const cur = !focus
    ? -1
    : found >= 0
      ? found
      : Math.min(focus.i, (rows?.length ?? 0) - 1);
  // TanStack's row selection, by issue id
  const [selection, setSelection] = useState<RowSelectionState>({});
  const picked = new Set(Object.keys(selection));
  const tableRef = useRef<TanTable<Issue>>(null);
  const [picking, setPicking] = useState<string | null>(null);
  const [stating, setStating] = useState<string | null>(null);
  // the row whose inline field is open, and for which statuses, so a bulk done applies to the selection
  const [ask, setAsk] = useState<{
    at: string;
    /** when it was asked, so asking again starts an empty field */
    at0: number;
    kind: Ask;
    ids: string[];
  } | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const body = useRef<HTMLElement>(null);
  const [detailsControllers] = useState(
    () => new Map<string, CollapsibleController>(),
  );
  // a new page or filter starts with nothing focused or selected
  useEffect(() => {
    setFocus(null);
    setSelection({});
  }, [issueKey(query).join("|")]);
  // a change shows at once in every list read so far; a failed one puts them back and says why
  const lists = [...scope.key, "factory-issues"];
  const change = useMutation({
    onMutate: async (c: IssueChange) => {
      await qc.cancelQueries({ queryKey: lists });
      // what the changed rows had, so a failure puts back only this change's fields
      const before = new Map<string, Issue>();
      for (const [, d] of qc.getQueriesData<IssueList>({ queryKey: lists }))
        for (const i of d?.issues ?? [])
          if (c.ids.includes(i.id) && !before.has(i.id)) before.set(i.id, i);
      qc.setQueriesData<IssueList>(
        { queryKey: lists },
        (d) => d && { ...d, issues: d.issues.map((i) => changed(i, c)) },
      );
      return before;
    },
    mutationFn: (c: IssueChange) =>
      settled(c.ids, (id) =>
        "severity" in c
          ? issues.setSeverity(id, c.severity)
          : issues.setStatus(id, c.state, c.ref, c.note),
      ),
    onError: (e, c, before) => {
      qc.setQueriesData<IssueList>(
        { queryKey: lists },
        (d) =>
          d && {
            ...d,
            issues: d.issues.map((i) => {
              const was = before?.get(i.id);
              if (!was || !c.ids.includes(i.id)) return i;
              return "severity" in c
                ? { ...i, severity: was.severity }
                : {
                    ...i,
                    state: was.state,
                    state_ref: was.state_ref,
                    state_note: was.state_note,
                  };
            }),
          },
      );
      setErr(e.message);
    },
    onSettled: () => void qc.invalidateQueries({ queryKey: lists }),
  });
  const setSeverity = async (ids: string[], s: Severity) => {
    setPicking(null);
    setErr(null);
    change.mutate({ ids, severity: s });
  };
  const setStatus = async (
    ids: string[],
    s: IssueState,
    ref?: string,
    note?: string,
  ) => {
    setStating(null);
    setAsk(null);
    setErr(null);
    change.mutate({ ids, state: s, ref, note });
  };
  const keys = useRef({
    rows,
    cur,
    picked,
    picking,
    stating,
    setSeverity,
    setStatus,
  });
  keys.current = {
    rows,
    cur,
    picked,
    picking,
    stating,
    setSeverity,
    setStatus,
  };
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (
        ignoreKey(e) ||
        document.querySelector(
          '.kx-help, [data-slot="drawer-content"][data-open]',
        )
      )
        return;
      // the table is hidden on a phone, so its rows are not what the keys would act on
      if (!body.current?.offsetParent) return;
      // another open menu, such as the status filter, owns the keys while it is open
      if (
        !keys.current.stating &&
        !keys.current.picking &&
        document.querySelector("[role=menu]:not([data-closed])")
      )
        return;
      const k = keys.current;
      const R = k.rows ?? [];
      const row = R[k.cur];
      const n = "12345".indexOf(e.key);
      const many = k.picked.size ? [...k.picked] : row ? [row.id] : [];
      // an open menu acts on its own row, or on the selection when that row is in it
      const of = (at: string) => {
        const id = at.replace(/^(phone|list):/, "");
        return k.picked.has(id) ? [...k.picked] : [id];
      };
      if (k.stating) {
        const at = k.stating;
        const s = PICK_STATES.find(([, , key]) => key === e.key)?.[0];
        if (e.key === "Escape") instantly(() => setStating(null));
        else if (s === "duplicate" || e.key === "D") {
          e.preventDefault();
          instantly(() => setStating(null));
          setAsk(
            e.key === "D"
              ? { at0: Date.now(), at, kind: "done", ids: of(at) }
              : {
                  at0: Date.now(),
                  at,
                  kind: "duplicate",
                  ids: [at.replace(/^(phone|list):/, "")],
                },
          );
        } else if (s) {
          e.preventDefault();
          instantly(() => void k.setStatus(of(at), s));
        }
      } else if (k.picking) {
        if (e.key === "Escape") instantly(() => setPicking(null));
        else if (n >= 0) {
          e.preventDefault();
          const at = k.picking;
          instantly(() => void k.setSeverity(of(at), SEVERITIES[n]));
        }
      } else if (e.key === "s" && many.length) {
        e.preventDefault();
        // a picker the keyboard opens or closes does so at once (lib/keyboard-instant)
        instantly(() => setStating(row?.id ?? many[0]));
      } else if ((e.key === "p" || e.key === "P") && many.length) {
        e.preventDefault();
        instantly(() => setPicking(row?.id ?? many[0]));
      } else if (e.key === "d" && many.length) {
        e.preventDefault();
        void k.setStatus(many, "done");
      } else if (e.key === "D" && many.length) {
        e.preventDefault();
        setAsk({
          at0: Date.now(),
          at: row?.id ?? many[0],
          kind: "done",
          ids: many,
        });
      } else if (e.key === "j" || e.key === "k") {
        e.preventDefault();
        const c = Math.max(
          0,
          Math.min(R.length - 1, k.cur + (e.key === "j" ? 1 : -1)),
        );
        setFocus(R[c] ? { id: R[c].id, i: c } : null);
        body.current
          ?.querySelectorAll("tbody tr")
          [c]?.scrollIntoView({ block: "nearest" });
      } else if (
        e.key === "Enter" &&
        row &&
        !(e.target as Element | null)?.closest?.("a,button,summary")
      ) {
        e.preventDefault();
        detailsControllers.get(row.id)?.toggle();
      } else if (e.key === "x" && row) {
        e.preventDefault();
        tableRef.current?.getRow(row.id).toggleSelected();
      } else if (e.key === "Escape") setSelection({});
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [detailsControllers]);
  // the phone line repeats the status with its name; its own key keeps s on the wide column's picker
  const status = (i: Issue, at = "") => {
    // the phone list has no selection, so a hidden desktop selection must not widen its change
    const ids = at !== "list:" && picked.has(i.id) ? [...picked] : [i.id];
    return (
      <StatusPicker
        i={i}
        label={at !== ""}
        open={stating === at + i.id}
        onOpen={(o) => setStating(o ? at + i.id : null)}
        onAsk={(kind) =>
          setAsk({
            at0: Date.now(),
            at: at + i.id,
            kind,
            ids: kind === "done" ? ids : [i.id],
          })
        }
        onPick={(s) => void setStatus(ids, s)}
      />
    );
  };
  // the field for done's link or note, or a duplicate's original, opens under the title of the row it was asked on
  const asking = (i: Issue) =>
    ask && ask.at.replace(/^(phone|list):/, "") === i.id ? (
      <AskForm
        key={ask.at0}
        kind={ask.kind}
        onCancel={() => setAsk(null)}
        onPick={(s, ref, note) => void setStatus(ask.ids, s, ref, note)}
      />
    ) : null;
  const table = useServerTable({
    rows,
    rowKey: (i) => i.id,
    page: query.page,
    total: res.data?.total,
    sort: query,
    sortable: ISSUE_SORTS,
    onSort: pick,
    filters: {
      repo: query.repo,
      status: query.status,
      severity: query.severity,
      type: query.type,
      lane: query.lane,
      q: query.q,
    },
    selection: [selection, setSelection],
    cols: [
      [
        "priority",
        (i) => (
          <SeverityPicker
            cur={i.severity}
            reported={i.reported_severity}
            open={picking === i.id}
            onOpen={(o) => setPicking(o ? i.id : null)}
            onPick={(s) =>
              void setSeverity(picked.has(i.id) ? [...picked] : [i.id], s)
            }
          />
        ),
      ],
      ["status", (i) => status(i)],
      [
        "issue",
        (i) => (
          <div className="prt">
            <Title i={i} onEdit={edit} controllers={detailsControllers} />
            {asking(i)}
          </div>
        ),
        "wrapc",
      ],
      ["area", area, "dim"],
      ["type", (i) => <IssueTypeLabel t={i.type} />, "dim"],
      ["age", (i) => <Age at={i.opened_at} />, "dim"],
    ],
  });
  tableRef.current = table;
  // The backlog reads by priority, every other view by status; the "+" on the first group starts a new issue (as Add issue does).
  const phoneGroups = (): PhoneGroup[] => {
    const add = () => setForm({ editing: null });
    const row = (i: Issue) => ({
      key: i.id,
      lead: (
        <>
          <PriorityIcon p={i.severity} size={16} />
          <StatusIcon s={stateOf(i)} size={18} />
        </>
      ),
      title: i.title || UNTITLED,
      sub: (
        <>
          {area(i)} ·{" "}
          {i.type ? (
            <>
              <IssueTypeLabel t={i.type} /> ·{" "}
            </>
          ) : null}
          <Age at={i.opened_at} />
        </>
      ),
      detail: (
        <div className="flex flex-col gap-2">
          {/* the row shows the title on one line */}
          <p dir="auto" className="break-words text-foreground">
            {i.title || UNTITLED}
          </p>
          {i.summary ? <MessageMarkdown text={i.summary} /> : null}
          {i.notes ? <MessageMarkdown text={i.notes} /> : null}
          {i.abuse ? <p className="iss-abuse">{i.abuse}</p> : null}
          <File i={i} />
          <StatusNote i={i} />
          <div className="flex flex-wrap items-center gap-2">
            {status(i, "list:")}
            <SeverityPicker
              cur={i.severity}
              reported={i.reported_severity}
              open={picking === `list:${i.id}`}
              onOpen={(o) => setPicking(o ? `list:${i.id}` : null)}
              onPick={(s) => void setSeverity([i.id], s)}
            />
            <span className="dim">
              <IssueTypeLabel t={i.type} />
            </span>
          </div>
          {asking(i)}
          <IssuePR i={i} className="ul" />
          {i.source === "manual" ? (
            <button
              type="button"
              className="ul self-start"
              onClick={() => edit(i)}
            >
              Edit issue
            </button>
          ) : null}
        </div>
      ),
    });
    const by = query.status === "backlog";
    const keys: (readonly [string, string])[] = by
      ? SEVERITIES.map((v) => [v, PRIORITY_NAME[v]] as const)
      : ISSUE_STATES.map(([v, l]) => [v, l] as const);
    return keys
      .map(([k, label]) => ({
        label,
        rows: (rows ?? [])
          .filter((i) => (by ? i.severity === k : stateOf(i) === k))
          .map(row),
      }))
      .filter((g) => g.rows.length)
      .map((g, n) =>
        n === 0 ? { ...g, onAdd: add, addLabel: "Add issue" } : g,
      );
  };
  return (
    <Shell
      title="Issues"
      sub="Review findings, Slack and manual issues"
      keys={KEYS}
    >
      <PhoneBar
        tabs={
          <select
            className="input"
            aria-label="Repository"
            value={query.repo}
            onChange={(event) => pick({ repo: event.target.value })}
          >
            <option value="all">All repositories</option>
            {[
              ...new Set([
                query.repo,
                ...(rows ?? []).map((issue) => issue.repo ?? "all"),
              ]),
            ]
              .filter((repo) => repo !== "all")
              .sort()
              .map((repo) => (
                <option key={repo} value={repo}>
                  {repo}
                </option>
              ))}
          </select>
        }
      >
        <StatusFilter
          cur={query.status}
          counts={counts}
          onPick={(status) => pick({ status })}
        />
        <TypeFilter
          cur={query.type}
          onPick={(t) => pick({ type: t || undefined })}
        />
        <select
          className="input"
          style={{ width: "auto" }}
          aria-label="Severity"
          value={query.severity}
          onChange={(e) => {
            const v = e.target.value;
            pick({
              severity:
                v === DEFAULT_SEVERITY ? undefined : ((v || "all") as Severity),
            });
          }}
        >
          <option value={DEFAULT_SEVERITY}>Medium and above</option>
          <option value="">All severities</option>
          {SEVERITIES.map((s) => (
            <option key={s} value={s}>
              {s}
            </option>
          ))}
        </select>
        <select
          className="input"
          style={{ width: "auto" }}
          aria-label="Area"
          value={query.lane}
          onChange={(e) => pick({ lane: e.target.value })}
        >
          <option value="">All areas</option>
          {ORDER.map((l) => (
            <option key={l} value={l}>
              {laneName(l)}
            </option>
          ))}
        </select>
        <input
          className="input"
          type="search"
          enterKeyHint="search"
          aria-label="Search issues"
          placeholder="Search title, summary or file"
          value={typed}
          onChange={(e) => setTyped(e.target.value)}
        />
        <span className="sp" />
        {res.data ? (
          <span className="dim">
            {int(res.data.total)} {res.data.total === 1 ? "issue" : "issues"}
          </span>
        ) : null}
        {form ? null : (
          <button
            type="button"
            className="btn"
            onClick={() => setForm({ editing: null })}
          >
            Add issue
          </button>
        )}
      </PhoneBar>
      {form ? (
        <IssueForm
          key={form.editing?.id ?? "new"}
          editing={form.editing}
          init={form.editing ? bodyOf(form.editing) : blank(query.repo)}
          onDone={() => setForm(null)}
        />
      ) : null}
      {err ? <ErrorLine className="empty err">{err}</ErrorLine> : null}
      {res.isError ? (
        <ReadState q={res} what="Issues" className="md:hidden" />
      ) : (
        <PhoneList empty="No issues match" groups={phoneGroups()} />
      )}
      <section className="card rv max-md:hidden" ref={body}>
        {res.isError ? (
          <ReadState q={res} what="Issues" />
        ) : (
          <ServerTable
            table={table}
            rowClass={(i) =>
              [
                rows?.[cur]?.id === i.id ? "cur" : "",
                picked.has(i.id) ? "picked" : "",
              ]
                .join(" ")
                .trim() || undefined
            }
            empty="No issues match"
          />
        )}
      </section>
      {/* under the empty line on both sizes: the way back to the default view */}
      {res.data && !rows?.length && narrowed ? (
        <div className="flex justify-center py-4">
          <button type="button" className="btn" onClick={reset}>
            Clear search and filters
          </button>
        </div>
      ) : null}
      {res.data ? (
        <Pager
          to="/factory/issues"
          page={query.page}
          total={res.data.total}
          prev="Previous"
          next="Next"
        />
      ) : null}
    </Shell>
  );
}
