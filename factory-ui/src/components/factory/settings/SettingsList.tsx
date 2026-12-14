// Settings' shared pieces, so every page is built the same way: a titled group of rows in one rounded box with a note
// under it, rows with the name on the left and the value or control on the right, and a pop-up for a choice of several.
import { CaretRight, CaretUpDown } from "@phosphor-icons/react";
import type { CSSProperties, ReactNode } from "react";
import { cn } from "@/lib/utils";

/** The grouped list's box: rounded and filled, with hairlines between rows that start at the text. */
export const GROUP_BOX = cn(
  "overflow-hidden rounded-[10px] bg-card shadow-[0_0_0_1px_var(--border)]",
  "[&>[data-row]]:relative [&>[data-row]+[data-row]]:before:absolute [&>[data-row]+[data-row]]:before:top-0 [&>[data-row]+[data-row]]:before:right-0 [&>[data-row]+[data-row]]:before:left-4 [&>[data-row]+[data-row]]:before:h-px [&>[data-row]+[data-row]]:before:bg-border [&>[data-row]+[data-row]]:before:content-['']",
);

const NOTE =
  "px-4 pt-1.5 text-[length:var(--fd-text-xs)] leading-snug text-muted-foreground max-md:text-[length:var(--phone-small)]";

/** A group's title, with an optional status on the right (e.g. an order being saved). */
export function GroupTitle({
  children,
  aside,
}: {
  children: ReactNode;
  aside?: ReactNode;
}) {
  return (
    <div className="flex items-baseline justify-between gap-3 px-4 pb-1.5">
      <h3 className="truncate text-[length:var(--fd-text-sm)] font-semibold text-muted-foreground max-md:text-[length:var(--phone-small)]">
        {children}
      </h3>
      {aside}
    </div>
  );
}

/** The one or two lines under a group that explain it. */
export function GroupNote({ children }: { children: ReactNode }) {
  return <p className={NOTE}>{children}</p>;
}

/** A titled group of rows; the note under it explains the group, so its rows need no lines of their own. */
export function SettingsGroup({
  title,
  aside,
  footer,
  children,
  className,
}: {
  title?: string;
  aside?: ReactNode;
  footer?: ReactNode;
  children: ReactNode;
  className?: string;
}) {
  return (
    <section aria-label={title} className={cn("flex flex-col", className)}>
      {title ? <GroupTitle aside={aside}>{title}</GroupTitle> : null}
      <div className={GROUP_BOX}>{children}</div>
      {footer ? <GroupNote>{footer}</GroupNote> : null}
    </section>
  );
}

/** One setting: its name on the left, its value or control on the right; with onSelect the whole row is a button. A
 * row's second line is its data (an account, a status); `hinted` keeps that line's space when another row of the
 * group has one, so the rows of a group keep one height. */
export function SettingsRow({
  title,
  hint,
  hinted,
  value,
  control,
  onSelect,
  below,
  tone,
  live,
  previewPanel,
}: {
  title: ReactNode;
  hint?: string;
  hinted?: boolean;
  value?: ReactNode;
  control?: ReactNode;
  onSelect?: () => void;
  /** A wide control on its own line under the name, e.g. the colour modes. */
  below?: ReactNode;
  /** An action row: its name is the action, in the accent colour or red, with no caret. */
  tone?: "action" | "destructive";
  /** The second line reports the result of the row's action, so screen readers announce it. */
  live?: boolean;
  previewPanel?: string;
}) {
  const head = (
    <>
      <div className="min-w-0 flex-1">
        <div
          title={typeof title === "string" ? title : undefined}
          className={cn(
            "truncate text-[length:var(--fd-t-15)] max-md:text-[length:var(--phone-ui)]",
            tone === "destructive"
              ? "text-red-500"
              : tone === "action"
                ? "text-primary"
                : "text-foreground",
          )}
        >
          {title}
        </div>
        {hint || hinted ? (
          // one line, kept when empty; an unusually long status grows the row instead of being cut, since a Settings
          // row has no open view to show the rest on a phone
          <div
            role={live ? "status" : undefined}
            title={hint}
            data-grows
            className="min-h-[1lh] break-words text-[length:var(--fd-text-sm)] leading-snug text-muted-foreground max-md:text-[length:var(--phone-small)]"
          >
            {hint || " "}
          </div>
        ) : null}
      </div>
      {value != null || control || (onSelect && !tone) ? (
        <div className="flex shrink-0 items-center gap-2 text-[length:var(--fd-text-sm)] text-muted-foreground max-md:text-[length:var(--phone-small)]">
          {value != null ? (
            <span
              title={typeof value === "string" ? value : undefined}
              className="max-w-[40ch] truncate max-md:max-w-[22ch]"
            >
              {value}
            </span>
          ) : null}
          {control}
          {onSelect && !tone ? (
            <CaretRight aria-hidden className="size-3.5 opacity-60" />
          ) : null}
        </div>
      ) : null}
    </>
  );
  const box = cn(
    "flex w-full items-center gap-3 px-4 py-2 text-left",
    hint || hinted ? "min-h-14" : "min-h-11",
  );
  return (
    <div data-row data-preview-row={previewPanel}>
      {onSelect ? (
        <button
          type="button"
          onClick={onSelect}
          className={cn(
            box,
            "[@media(hover:hover)]:hover:bg-muted/50 active:bg-muted",
          )}
        >
          {head}
        </button>
      ) : (
        <div className={box}>{head}</div>
      )}
      {below ? <div className="px-4 pb-3">{below}</div> : null}
    </div>
  );
}

/** A choice of several as a pop-up button: a native select, so phones show their own picker. */
export function PopUpSelect<K extends string>({
  label,
  value,
  options,
  onPick,
  disabled,
  className,
  style,
}: {
  label: string;
  value: K;
  options: readonly (readonly [K, string])[];
  onPick: (k: K) => void;
  disabled?: boolean;
  className?: string;
  /** Draws a choice in what it picks, e.g. a font in that font. */
  style?: (k: K) => CSSProperties | undefined;
}) {
  return (
    <span className={cn("relative inline-flex min-w-0", className)}>
      {/* 16 px on a phone, so Safari does not zoom in when it opens */}
      <select
        aria-label={label}
        value={value}
        disabled={disabled}
        onChange={(e) => onPick(e.target.value as K)}
        style={style?.(value)}
        className="h-8 w-full min-w-0 cursor-pointer appearance-none truncate rounded-md bg-muted py-0 pr-8 pl-3 text-[length:var(--fd-text-sm)] text-foreground outline-none hover:bg-muted/70 focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-default disabled:opacity-50 max-md:h-9 max-md:text-base"
      >
        {options.map(([k, name]) => (
          <option key={k} value={k} style={style?.(k)}>
            {name}
          </option>
        ))}
      </select>
      <CaretUpDown
        aria-hidden
        className="pointer-events-none absolute top-1/2 right-2.5 size-3.5 -translate-y-1/2 text-muted-foreground"
      />
    </span>
  );
}

/** A section's icon on a coloured tile, as System Settings shows them; the glyph stays white in both modes. */
export function IconTile({
  hue,
  children,
}: {
  hue: string;
  children: ReactNode;
}) {
  return (
    <span
      aria-hidden
      className="flex size-6 shrink-0 items-center justify-center rounded-[6px] text-white [&_svg]:size-4"
      style={{ background: hue }}
    >
      {children}
    </span>
  );
}
