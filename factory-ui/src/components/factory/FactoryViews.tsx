// The views a Front desk reply carries (jobs/frontdesk-service views.go): a table, a chart, a list, progress, or a card named by its ts. They are data only, drawn as plain text: no
// Markdown, links or markup; a card or list item opens the card as a link in the chat does, and answering stays on the
// card itself.
import { MessageMarkdown } from "@/components/factory/MessageMarkdown";
import { Badge } from "@/components/ui/badge";
import type { ChatView } from "@/lib/front-desk";

/** A fixed list with each place as its key: a reply's views, rows and cells never move once read. */
const placed = <T,>(xs: T[]) =>
  xs.map((value, n) => ({ value, key: String(n) }));

export function FactoryViews({ views }: { views?: ChatView[] }) {
  if (!views?.length) return null;
  return (
    <div className="mt-3 flex max-w-2xl flex-col gap-3">
      {placed(views).map(({ value: view, key }) => (
        <section
          key={key}
          className="rounded-2xl border border-border bg-card px-4 py-3"
          aria-label={view.title ?? view.kind}
        >
          <header className="mb-2 flex items-center gap-2">
            {view.title ? (
              <h4 className="min-w-0 truncate text-sm font-semibold">
                {view.title}
              </h4>
            ) : null}
            <Badge
              variant="pill"
              className="ml-auto border-transparent bg-accent"
            >
              {view.kind}
            </Badge>
          </header>
          <ViewBody view={view} />
        </section>
      ))}
    </div>
  );
}

function ViewBody({ view }: { view: ChatView }) {
  switch (view.kind) {
    case "table":
      return (
        <div className="max-w-full overflow-x-auto overscroll-x-contain">
          <table className="w-full text-sm">
            <thead>
              <tr>
                {placed(view.columns ?? []).map(({ value: c, key }) => (
                  <th
                    key={key}
                    className="border-b border-border pb-1 pr-3 text-left text-xs font-medium text-muted-foreground"
                  >
                    {c}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {placed(view.rows ?? []).map(({ value: row, key }) => (
                <tr key={key} className="border-b border-border last:border-0">
                  {placed(row).map(({ value: cell, key: k }) => (
                    <td
                      key={k}
                      className="py-1.5 pr-3 align-top [overflow-wrap:anywhere]"
                    >
                      {cell}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      );
    case "chart":
      return <ViewChart view={view} />;
    case "list":
      return (
        <ul className="flex flex-col gap-1.5 text-sm">
          {placed(view.items ?? []).map(({ value: item, key }) => (
            <li key={key} className="flex items-baseline gap-3">
              <span className="min-w-0 [overflow-wrap:anywhere]">
                {item.text}
              </span>
              {item.detail ? (
                <span className="ml-auto min-w-0 max-w-[50%] text-right text-xs text-muted-foreground [overflow-wrap:anywhere]">
                  {item.detail}
                </span>
              ) : null}
              {item.card ? <CardLink ts={item.card} label="Open" /> : null}
            </li>
          ))}
        </ul>
      );
    case "card":
      return view.card ? <CardLink ts={view.card} /> : null;
    case "progress":
      return <ViewProgress steps={view.steps ?? []} />;
  }
}

const progressColors = {
  done: "bg-green-500",
  now: "bg-primary",
  next: "bg-muted",
};

function ViewProgress({ steps }: { steps: NonNullable<ChatView["steps"]> }) {
  const entries = placed(steps);
  return (
    <>
      <div className="mb-3 flex gap-1" aria-hidden="true">
        {entries.map(({ value: step, key }) => (
          <span
            key={key}
            className={`h-1.5 flex-1 rounded-full ${progressColors[step.state]}`}
          />
        ))}
      </div>
      <ol className="flex flex-col gap-1.5 text-sm">
        {entries.map(({ value: step, key }) => (
          <li
            key={key}
            className="flex items-baseline gap-3"
            aria-current={step.state === "now" ? "step" : undefined}
          >
            <span className="sr-only">{step.state}: </span>
            <span className="min-w-0 [overflow-wrap:anywhere]">
              {step.text}
            </span>
            {step.detail ? (
              <span className="ml-auto min-w-0 max-w-[50%] text-right text-xs text-muted-foreground [overflow-wrap:anywhere]">
                {step.detail}
              </span>
            ) : null}
            {step.card ? <CardLink ts={step.card} /> : null}
          </li>
        ))}
      </ol>
    </>
  );
}

/** Opens a card the way a card link in a reply does, in place; the ts is checked by the service and here. */
function CardLink({
  ts,
  label = "Open the card",
}: {
  ts: string;
  label?: string;
}) {
  if (!/^[0-9]{1,12}\.[0-9]{1,6}$/.test(ts)) return null;
  return (
    <MessageMarkdown
      text={`[${label}](/factory?card=${ts})`}
      className="shrink-0 text-sm"
    />
  );
}

/** Bars or a line. Bars stand for each value's size (a negative one in a muted colour); a line runs between the lowest and
 * highest value. Every value and the unit are written under its label, so the numbers read without the shape. */
function ViewChart({ view }: { view: ChatView }) {
  const values = view.values ?? [];
  const labels = view.labels ?? [];
  const unit = view.unit ? ` ${view.unit}` : "";
  const label = `${view.title ?? "Chart"}: ${labels.map((l, i) => `${l} ${values[i]}${unit}`).join(", ")}`;
  const shape =
    view.chart === "line" ? (
      <LineShape values={values} />
    ) : (
      <div className="flex h-24 items-end gap-2 border-b border-border">
        {placed(values).map(({ value: v, key }) => (
          <div
            key={key}
            className={
              v < 0
                ? "flex-1 rounded-t-md bg-muted-foreground/40"
                : "flex-1 rounded-t-md bg-primary/60"
            }
            style={{
              height: `${(Math.abs(v) / Math.max(...values.map(Math.abs), 1)) * 100}%`,
            }}
          />
        ))}
      </div>
    );
  return (
    <figure aria-label={label}>
      <div aria-hidden="true">{shape}</div>
      <div className="flex gap-2 pt-1" aria-hidden="true">
        {placed(labels).map(({ value: l, key }, i) => (
          <span key={key} className="min-w-0 flex-1 text-center text-xs">
            <span className="block text-muted-foreground [overflow-wrap:anywhere]">
              {l}
            </span>
            <span className="block font-semibold tabular-nums [overflow-wrap:anywhere]">
              {values[i]}
              {unit}
            </span>
          </span>
        ))}
      </div>
    </figure>
  );
}

function LineShape({ values }: { values: number[] }) {
  const low = Math.min(...values);
  const span = Math.max(...values) - low || 1;
  const step = 100 / Math.max(values.length - 1, 1);
  const points = values
    .map((v, i) => `${i * step},${38 - ((v - low) / span) * 34}`)
    .join(" ");
  return (
    <svg
      viewBox="0 0 100 42"
      preserveAspectRatio="none"
      className="h-24 w-full text-primary"
      aria-hidden="true"
    >
      <polyline
        points={points}
        fill="none"
        stroke="currentColor"
        strokeWidth="1.5"
        vectorEffect="non-scaling-stroke"
      />
    </svg>
  );
}
