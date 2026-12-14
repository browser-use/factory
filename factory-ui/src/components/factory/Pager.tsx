import { Link } from "@tanstack/react-router";
import { PAGE_SIZE } from "@/lib/factory";
import { int } from "@/lib/kpi/format";

/** Earlier and later pages of a Factory list; hidden when every row fits on the first. */
export function Pager({
  to,
  page,
  total,
  prev,
  next,
  size = PAGE_SIZE,
}: {
  to:
    | "/factory"
    | "/factory/stats"
    | "/factory/issues"
    | "/factory/artifacts"
    | "/factory/slack";
  page: number;
  total: number;
  size?: number;
  prev: string;
  next: string;
}) {
  const pages = Math.ceil(total / size);
  if (pages <= 1 && page === 1) return null;
  const at = (p: number) => (s: { page?: number }) => ({
    ...s,
    page: p > 1 ? p : undefined,
  });
  return (
    <nav className="bar" aria-label="Pages">
      {page > 1 ? (
        <Link
          to={to}
          search={at(Math.min(page - 1, pages))}
          // page 1 leaves page out of the URL; without this, page 2 would mark the link to page 1 as the current page
          activeOptions={{ explicitUndefined: true }}
          className="btn"
        >
          {prev}
        </Link>
      ) : null}
      <span className="dim">
        Page {int(page)} of {int(Math.max(pages, 1))}
      </span>
      {page < pages ? (
        <Link to={to} search={at(page + 1)} className="btn">
          {next}
        </Link>
      ) : null}
    </nav>
  );
}
