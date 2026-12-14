import { Link, type LinkProps } from "@tanstack/react-router";
import { ListFilter, Plus } from "lucide-react";
import { type ReactNode, useState } from "react";
import { EmptyLine } from "@/components/factory/Card";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import { PHONE } from "@/lib/phone-media";
import { useMedia } from "@/lib/use-media";
import { useScrollEdges } from "@/lib/scroll-edges";

export type PhoneRow = {
  key: string;
  /** priority glyph and status icon, left of the title */
  lead: ReactNode;
  title: ReactNode;
  /** a muted second line under the title */
  sub?: ReactNode;
  /** a row with a link opens it; one with a detail expands in place */
  link?: LinkProps;
  detail?: ReactNode;
};
export type PhoneGroup = {
  label: string;
  rows: PhoneRow[];
  onAdd?: () => void;
  addLabel?: string;
};

/** The phone's list: rows under a small group label, no cards or borders, one hairline between groups. Every row of a list
 * has one height: a title line, and a second line in every row once any row has one (kept empty where a row has none). */
export function PhoneList({
  groups,
  empty,
}: {
  groups: PhoneGroup[];
  empty: string;
}) {
  const [open, setOpen] = useState<string | null>(null);
  const two = groups.some((g) => g.rows.some((r) => r.sub));
  if (!groups.length)
    return (
      <EmptyLine className="px-[var(--phone-gutter)] py-6 md:hidden">
        {empty}
      </EmptyLine>
    );
  return (
    <div className="-mx-[var(--phone-gutter)] md:hidden">
      {groups.map((g) => (
        <section
          key={g.label}
          className="border-t border-border first:border-0"
        >
          <div className="flex items-center justify-between px-[var(--phone-gutter)] pb-1.5 pt-3.5 text-[length:var(--phone-small)] text-muted-foreground">
            <h2 className="font-normal">{g.label}</h2>
            {g.onAdd ? (
              <button
                type="button"
                aria-label={g.addLabel ?? "Add"}
                className="fd-hit"
                onClick={g.onAdd}
              >
                <Plus className="size-4" />
              </button>
            ) : null}
          </div>
          {g.rows.map((r) => {
            const line = two ? (
              <>
                {r.lead}
                <span className="min-w-0 flex-1">
                  <span dir="auto" className="block truncate">
                    {r.title}
                  </span>
                  <span
                    dir="auto"
                    className="block truncate text-[length:var(--phone-small)] text-muted-foreground"
                  >
                    {r.sub || "\u00a0"}
                  </span>
                </span>
              </>
            ) : (
              <>
                {r.lead}
                <span dir="auto" className="min-w-0 flex-1 truncate">
                  {r.title}
                </span>
              </>
            );
            const cls = `fd-press flex w-full items-center gap-3 px-[var(--phone-gutter)] text-left text-[length:var(--phone-body)] active:bg-accent ${two ? "min-h-[var(--phone-list-row)] py-2.5" : "h-[var(--phone-list-row)]"}`;
            return r.link ? (
              <div key={r.key}>
                <Link {...r.link} className={cls}>
                  {line}
                </Link>
              </div>
            ) : r.detail ? (
              <Collapsible
                key={r.key}
                open={open === r.key}
                onOpenChange={(next) => setOpen(next ? r.key : null)}
              >
                <CollapsibleTrigger className={cls}>{line}</CollapsibleTrigger>
                <CollapsibleContent className="px-[var(--phone-gutter)] pb-3 text-[length:var(--phone-ui)] text-muted-foreground">
                  {r.detail}
                </CollapsibleContent>
              </Collapsible>
            ) : (
              <div key={r.key} className={cls}>
                {line}
              </div>
            );
          })}
        </section>
      ))}
    </div>
  );
}

/** The filter row: the repo tabs always show; on a phone the filter button reveals the other controls. */
export function PhoneBar({
  tabs,
  children,
}: {
  tabs: ReactNode;
  children: ReactNode;
}) {
  const [open, setOpen] = useState(false);
  const phone = useMedia(PHONE);
  const edges = useScrollEdges<HTMLDivElement>();
  return (
    <Collapsible
      className="bar"
      open={!phone || open}
      onOpenChange={setOpen}
      data-filters-open={open || undefined}
    >
      {/* on a phone the tabs scroll sideways beside the filter button, fading the edge that hides more */}
      <div ref={edges} className="fd-scroll-x bar-tabs">
        {tabs}
      </div>
      <CollapsibleTrigger className="fbtn" aria-label="Filters">
        <ListFilter className="size-4" />
      </CollapsibleTrigger>
      <CollapsibleContent
        keepMounted
        className="bar-filters data-open:contents"
      >
        {children}
      </CollapsibleContent>
    </Collapsible>
  );
}
