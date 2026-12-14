import {
  ISSUE_TYPES,
  type IssueType,
  type IssueTypeFilter,
  typeName,
} from "@/lib/factory";

/** An issue's type by name; one without a type shows a dash. */
export function IssueTypeLabel({ t }: { t: IssueType | null | undefined }) {
  return <>{typeName(t) ?? "–"}</>;
}

/** The type filter beside the status filter: every type, one type, or issues with none. */
export function TypeFilter({
  cur,
  onPick,
}: {
  cur: IssueTypeFilter;
  onPick: (t: IssueTypeFilter) => void;
}) {
  return (
    <select
      className="input"
      style={{ width: "auto" }}
      aria-label="Type"
      value={cur}
      onChange={(e) => onPick(e.target.value as IssueTypeFilter)}
    >
      <option value="">All types</option>
      {ISSUE_TYPES.map(([v, l]) => (
        <option key={v} value={v}>
          {l}
        </option>
      ))}
      <option value="none">No type</option>
    </select>
  );
}
