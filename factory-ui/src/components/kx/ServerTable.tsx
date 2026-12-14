import {
  type CellContext,
  type ColumnDef,
  flexRender,
  functionalUpdate,
  getCoreRowModel,
  type OnChangeFn,
  type RowData,
  type RowSelectionState,
  type Table as TanTable,
  useReactTable,
} from "@tanstack/react-table";
import type { ReactNode } from "react";
import { EmptyLine } from "@/components/factory/Card";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { PAGE_SIZE, type Sort } from "@/lib/factory";

declare module "@tanstack/react-table" {
  interface ColumnMeta<TData extends RowData, TValue> {
    className?: string;
  }
  interface TableMeta<TData extends RowData> {
    loading: boolean;
  }
}

/** A column: its header, its cell and the cell's class. Its id, and its sort key when sortable, is the lowercased header. */
export type Col<T> = [string, (r: T) => ReactNode, string?];

/**
 * A table whose rows are one page the server has already filtered, sorted and paged: TanStack holds the
 * columns and the URL's sort, filter and page state, and changes go back to the URL.
 */
export function useServerTable<T>({
  rows,
  cols,
  rowKey,
  page,
  total,
  sort,
  sortable = [],
  onSort,
  filters = {},
  selection,
}: {
  rows: T[] | undefined;
  cols: Col<T>[];
  /** needed when rows hold state, so it stays with its row as rows come and go */
  rowKey?: (r: T) => string;
  page?: number;
  total?: number;
  sort?: Sort<string>;
  sortable?: readonly string[];
  onSort?: (s: Sort<string>) => void;
  /** the URL's filters, q included */
  filters?: Record<string, unknown>;
  /** TanStack's row selection, by row id, held by the caller */
  selection?: [RowSelectionState, OnChangeFn<RowSelectionState>];
}) {
  const sorting = sort?.sort
    ? [{ id: sort.sort, desc: sort.dir === "desc" }]
    : [];
  const columns: ColumnDef<T>[] = cols.map(([h, cell, className], i) => {
    // TanStack needs an id; an untitled column, such as one of row actions, goes by its place
    const id = h.toLowerCase() || String(i);
    return {
      id,
      header: h,
      // an accessor lets a column sort; the server does the sorting, so it reads nothing
      accessorFn: () => null,
      cell: ({ row }) => cell(row.original),
      enableSorting: sortable.includes(id),
      meta: { className },
    };
  });
  return useReactTable({
    data: rows ?? [],
    columns,
    getRowId: rowKey ? (r) => rowKey(r) : undefined,
    getCoreRowModel: getCoreRowModel(),
    manualPagination: true,
    manualSorting: true,
    manualFiltering: true,
    rowCount: total,
    // asc, desc, then the server's default order
    sortDescFirst: false,
    enableMultiSort: false,
    enableRowSelection: !!selection,
    onRowSelectionChange: selection?.[1],
    state: {
      pagination: { pageIndex: (page ?? 1) - 1, pageSize: PAGE_SIZE },
      sorting,
      columnFilters: Object.entries(filters)
        .filter(([, v]) => v !== undefined && v !== "")
        .map(([id, value]) => ({ id, value })),
      ...(selection ? { rowSelection: selection[0] } : {}),
    },
    onSortingChange: (u) => {
      const [s] = functionalUpdate(u, sorting);
      onSort?.(
        s
          ? { sort: s.id, dir: s.desc ? "desc" : "asc" }
          : { sort: undefined, dir: undefined },
      );
    },
    meta: { loading: rows === undefined },
  });
}

/** Renders a TanStack table: one header row, sortable headers as buttons, then optionally clickable rows. */
export function ServerTable<T>({
  table,
  rowClass,
  empty = "No data",
}: {
  table: TanTable<T>;
  rowClass?: (r: T) => string | undefined;
  empty?: string;
}) {
  if (table.options.meta?.loading)
    return <EmptyLine className="empty">Loading…</EmptyLine>;
  const rows = table.getRowModel().rows;
  if (!rows.length) return <EmptyLine className="empty">{empty}</EmptyLine>;
  return (
    <div className="tw">
      <Table className="t">
        <TableHeader>
          {table.getHeaderGroups().map((g) => (
            <TableRow key={g.id}>
              {g.headers.map((h) => {
                const c = h.column;
                const dir = c.getIsSorted();
                const label = flexRender(c.columnDef.header, h.getContext());
                return (
                  <TableHead
                    key={h.id}
                    className={c.columnDef.meta?.className}
                    aria-sort={
                      dir
                        ? dir === "asc"
                          ? "ascending"
                          : "descending"
                        : undefined
                    }
                  >
                    {c.getCanSort() ? (
                      <button
                        type="button"
                        className="sh"
                        onClick={c.getToggleSortingHandler()}
                      >
                        {label}
                        {dir ? (
                          <span className="si" aria-hidden>
                            {dir === "asc" ? "↑" : "↓"}
                          </span>
                        ) : null}
                      </button>
                    ) : (
                      label
                    )}
                  </TableHead>
                );
              })}
            </TableRow>
          ))}
        </TableHeader>
        <TableBody>
          {rows.map((row) => (
            <TableRow key={row.id} className={rowClass?.(row.original)}>
              {row.getVisibleCells().map((cell) => (
                <TableCell
                  key={cell.id}
                  className={cell.column.columnDef.meta?.className}
                >
                  {/* called, not mounted as a component the way flexRender would, so a cell keeps its state across renders */}
                  {(
                    cell.column.columnDef.cell as (
                      c: CellContext<T, unknown>,
                    ) => ReactNode
                  )(cell.getContext())}
                </TableCell>
              ))}
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </div>
  );
}
