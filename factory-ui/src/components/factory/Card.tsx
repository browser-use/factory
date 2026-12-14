import type { ComponentProps, ReactNode } from "react";
import { cn } from "@/lib/utils";

/** A card's title row: the title, a grey note after it, then anything on the right. */
export function CardHead(p: {
  title: ReactNode;
  sub?: ReactNode;
  children?: ReactNode;
}) {
  return (
    <div className="head">
      <h2>
        {p.title}
        {p.sub ? <span className="hs">{p.sub}</span> : null}
      </h2>
      {p.children}
    </div>
  );
}

export function EmptyLine({ className, ...props }: ComponentProps<"div">) {
  const classes = cn(
    "text-[length:var(--fd-text-sm)] text-muted-foreground max-md:text-[length:var(--phone-body)]",
    className,
  );
  return <div className={classes} {...props} />;
}

/** A server reason fit for one line: trailing punctuation off, at most 120 characters. */
const shortReason = (r?: string) => {
  const t = (r ?? "").trim().replace(/[.!?:;,\s]+$/, "");
  return t.length > 120 ? `${t.slice(0, 119)}…` : t;
};

export function ErrorLine(p: {
  what?: string;
  /** The server's reason, shown after "could not be read". */
  reason?: string;
  children?: ReactNode;
  onRetry?: () => void;
  className?: string;
}) {
  const { what, onRetry } = p;
  const reason = shortReason(p.reason);
  return (
    <EmptyLine role="alert" className={cn("text-destructive", p.className)}>
      {what
        ? `${what} could not be read${reason ? `: ${reason}` : ""}.`
        : p.children}
      {(what || onRetry) && " "}
      {onRetry ? (
        <button type="button" onClick={() => onRetry()} className="underline">
          Try again
        </button>
      ) : (
        what && "Try again"
      )}
      {what && "."}
    </EmptyLine>
  );
}

export function ReadState(p: {
  q?: { isError: boolean; error?: Error | null; refetch?: () => void };
  card?: string;
  className?: string;
  error?: string;
  what?: string;
  reading?: string;
  onRetry?: () => void;
}) {
  const line = !p.q?.isError ? (
    <EmptyLine className={cn("empty", p.className)}>{p.reading}</EmptyLine>
  ) : (
    <ErrorLine
      what={p.error == null ? p.what : undefined}
      reason={p.q.error?.message}
      className={cn("empty err", p.className)}
      onRetry={p.onRetry ?? p.q.refetch}
    >
      {p.error ?? p.q.error?.message}
    </ErrorLine>
  );
  return p.card ? <section className={p.card}>{line}</section> : line;
}
