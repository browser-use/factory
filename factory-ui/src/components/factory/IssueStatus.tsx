import { ChevronDown } from "lucide-react";
import { type ReactNode, useState } from "react";
import {
  Menu,
  MenuCheckboxItem,
  MenuContent,
  MenuGroup,
  MenuItem,
  MenuGroupLabel,
  MenuSeparator,
  MenuTrigger,
} from "@/components/ui/menu";
import {
  ISSUE_STATES,
  ISSUE_STATUSES,
  PICK_STATES,
  type Issue,
  type IssueState,
  type IssueStatus,
  stateOf,
} from "@/lib/factory";
import { int } from "@/lib/kpi/format";
import { StatusIcon } from "./Icons";

export const stateName = (s: IssueState) =>
  ISSUE_STATES.find(([v]) => v === s)?.[1] ?? s;

/** Which inline field is open: done's optional link or note, or the issue a duplicate repeats. */
export type Ask = "done" | "duplicate";

const prNumber = (u: string) =>
  u.match(/^https:\/\/github\.com\/[^/]+\/[^/]+\/pull\/(\d+)/)?.[1];

/** A link as #n for a PR, its host and path otherwise; an issue id as it is. */
function refLabel(v: string) {
  if (!/^https:\/\//.test(v)) return v;
  const n = prNumber(v);
  return n ? `#${n}` : v.replace(/^https:\/\//, "");
}

function Ref({ v }: { v: string }) {
  if (!/^https:\/\//.test(v)) return <span>{v}</span>;
  return (
    <a className="ul" href={v} target="_blank" rel="noreferrer" title={v}>
      {refLabel(v)}
    </a>
  );
}

/** The status icon, opening a picker that saves at once; label adds the name beside it, as phones show it. */
export function StatusPicker({
  i,
  open,
  onOpen,
  onAsk,
  onPick,
  label = false,
}: {
  i: Issue;
  open: boolean;
  onOpen: (open: boolean) => void;
  onAsk: (a: Ask) => void;
  onPick: (s: IssueState) => void;
  label?: boolean;
}) {
  const state = stateOf(i);
  return (
    <Menu open={open} onOpenChange={onOpen}>
      <MenuTrigger
        render={
          <button
            type="button"
            className="ib"
            title={`${stateName(state)} (s)`}
            aria-label={`Status: ${stateName(state)}`}
          />
        }
      >
        <StatusIcon s={state} />
        {label ? stateName(state) : null}
      </MenuTrigger>
      <MenuContent
        align="start"
        className="z-70"
        // focus left on the trigger would take the next Enter from the row keys
        finalFocus="none"
      >
        {PICK_STATES.map(([s, name, key]) => (
          <MenuCheckboxItem
            key={s}
            value={s}
            checked={s === state}
            closeOnSelect
            onCheckedChange={() => (s === "duplicate" ? onAsk(s) : onPick(s))}
          >
            <span className="mi">
              <StatusIcon s={s} />
              {name}
              {s === "duplicate" ? "…" : ""}
            </span>
            <kbd className="ml-auto pl-4 dim">{key}</kbd>
          </MenuCheckboxItem>
        ))}
        <MenuSeparator />
        <MenuItem onSelect={() => onAsk("done")}>
          <span className="mi">
            <StatusIcon s="done" />
            Done with a link or note…
          </span>
          <kbd className="ml-auto pl-4 dim">D</kbd>
        </MenuItem>
      </MenuContent>
    </Menu>
  );
}

/** The link the status points at: a stored link is kept across reopening, so only done and duplicate show it; an older
 * backend sends none, and done then shows the grade's PR. */
export function statusRef(i: Issue) {
  const state = stateOf(i);
  return state === "in_review"
    ? (i.linked_pr ?? i.state_ref)
    : state === "done"
      ? (i.state_ref ?? i.closing_pr)
      : state === "duplicate"
        ? i.state_ref
        : null;
}

/** The words StatusNote shows before its note, as text: the link (after "duplicate of" on a duplicate) and "auto". */
export function statusLead(i: Issue) {
  const state = stateOf(i);
  const ref = statusRef(i);
  const out: string[] = [];
  if (ref)
    out.push(`${state === "duplicate" ? "duplicate of " : ""}${refLabel(ref)}`);
  if (state === "in_review" && i.linked_pr) out.push("auto");
  return out;
}

/** What the status points at, beside the title: done's PR or note, the original of a duplicate, an open PR in review.
 * between goes after the link and before the note (the Issues row puts its abuse line there, so the link stays in view). */
export function StatusNote({ i, between }: { i: Issue; between?: ReactNode }) {
  const state = stateOf(i);
  const ref = statusRef(i);
  const note = i.state_note ?? null;
  if (!ref && !note && !between) return null;
  return (
    <span className="ocb-meta dim">
      {state === "duplicate" && ref ? "duplicate of " : null}
      {ref ? <Ref v={ref} /> : null}
      {state === "in_review" && i.linked_pr ? (
        <span title="An open PR description names this issue">auto</span>
      ) : null}
      {between}
      {note ? <span>{note}</span> : null}
    </span>
  );
}

/** Done's optional link or note, or the issue a duplicate repeats; one field, a link goes in ref and text in the note. */
export function AskForm({
  kind,
  onCancel,
  onPick,
}: {
  kind: Ask;
  onCancel: () => void;
  onPick: (s: IssueState, ref?: string, note?: string) => void;
}) {
  const [text, setText] = useState("");
  return (
    <form
      className="ocf"
      onSubmit={(e) => {
        e.preventDefault();
        const v = text.trim();
        if (kind === "duplicate") return onPick("duplicate", v);
        const link = /^https:\/\/\S+$/.test(v);
        onPick("done", link ? v : undefined, link ? undefined : v || undefined);
      }}
    >
      <input
        className="input lbl"
        aria-label={kind === "done" ? "Done link or note" : "Duplicate of"}
        placeholder={
          kind === "done"
            ? "PR link or note, e.g. keys rotated"
            : "Duplicate of (m:12, f:345 or a link)"
        }
        pattern={
          kind === "duplicate" ? "[mf]:[1-9][0-9]*|https://\\S+" : undefined
        }
        required={kind === "duplicate"}
        autoCapitalize="none"
        autoCorrect="off"
        spellCheck={false}
        enterKeyHint="done"
        // biome-ignore lint/a11y/noAutofocus: the field opens on an explicit pick
        autoFocus
        value={text}
        onChange={(e) => setText(e.target.value)}
        onKeyDown={(e) => e.key === "Escape" && onCancel()}
      />
      <button type="submit" className="ob">
        Save
      </button>
    </form>
  );
}

/** The status filter; a single status shows its icon, and an older backend's missing counts hide the statuses it rejects. */
export function StatusFilter({
  cur,
  counts,
  onPick,
}: {
  cur: IssueStatus;
  counts: Partial<Record<IssueStatus, number>> | undefined;
  onPick: (s: IssueStatus) => void;
}) {
  const icon = (v: IssueStatus) =>
    ISSUE_STATES.some(([s]) => s === v) ? (
      <StatusIcon s={v as IssueState} />
    ) : null;
  const text = (v: IssueStatus, l: string) =>
    `${l}${counts && v !== "all" ? ` (${int(counts[v] ?? 0)})` : ""}`;
  const name = ISSUE_STATUSES.find(([v]) => v === cur)?.[1] ?? cur;
  return (
    <Menu>
      <MenuTrigger
        render={
          <button
            type="button"
            className="input sf"
            style={{ width: "auto" }}
            aria-label={`Issue status: ${text(cur, name)}`}
          />
        }
      >
        {icon(cur)}
        {text(cur, name)}
        <ChevronDown size={14} aria-hidden />
      </MenuTrigger>
      <MenuContent align="start">
        {[
          ["Show", ISSUE_STATUSES.filter(([v]) => !icon(v))],
          ["Status", ISSUE_STATUSES.filter(([v]) => icon(v))],
        ].map(([title, rows], i) => (
          <MenuGroup key={title as string}>
            {i ? <MenuSeparator /> : null}
            <MenuGroupLabel>{title as string}</MenuGroupLabel>
            {(rows as (typeof ISSUE_STATUSES)[number][])
              .filter(
                ([v]) => v === "all" || !counts || counts[v] !== undefined,
              )
              .map(([v, l]) => (
                <MenuCheckboxItem
                  key={v}
                  value={v}
                  checked={v === cur}
                  closeOnSelect
                  onCheckedChange={() => onPick(v)}
                >
                  <span className="mi">
                    {icon(v)}
                    {text(v, l)}
                  </span>
                </MenuCheckboxItem>
              ))}
          </MenuGroup>
        ))}
      </MenuContent>
    </Menu>
  );
}
