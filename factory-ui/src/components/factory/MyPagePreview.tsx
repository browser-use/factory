import {
  Bell,
  Inbox,
  LayoutGrid,
  Lock,
  Menu,
  Search,
  Send,
} from "lucide-react";
import type { ReactNode } from "react";
import {
  type Layout,
  optionIn,
  type PanelId,
  TOKEN_METER,
} from "@/lib/front-desk-layout";
import { cn } from "@/lib/utils";
import { hasPanel } from "./panels/registry";

function PreviewPart({
  id,
  visible = true,
  active,
  className,
  children,
}: {
  id: PanelId;
  visible?: boolean;
  active?: PanelId;
  className?: string;
  children: ReactNode;
}) {
  return (
    <div
      data-preview-panel={id}
      data-visible={visible}
      aria-hidden={!visible || undefined}
      className={cn(
        "data-[visible=false]:hidden motion-safe:transition-[display,opacity,scale] motion-safe:transition-discrete motion-safe:duration-150 motion-safe:data-[visible=false]:scale-95 motion-safe:data-[visible=false]:opacity-0 motion-safe:starting:scale-95 motion-safe:starting:opacity-0",
        className,
        id === active && "relative z-10 ring-1 ring-primary ring-inset",
      )}
    >
      {children}
    </div>
  );
}

export function MyPagePreview({
  layout,
  phone,
  disabled,
  active,
}: {
  layout: Layout;
  phone: boolean;
  disabled?: boolean;
  active?: PanelId;
}) {
  const tasks = hasPanel(layout, "tasks");
  const cards = hasPanel(layout, "cards");
  const desks = (
    <PreviewPart
      id="loops"
      visible={hasPanel(layout, "loops")}
      active={active}
      className="flex flex-wrap gap-0.5 rounded-sm p-1"
    >
      {["Tech", "Discord", "Emil"].map((desk) => (
        <span
          key={desk}
          className="rounded-full border border-border bg-muted px-1"
        >
          {desk}
        </span>
      ))}
    </PreviewPart>
  );

  return (
    <figure
      aria-label="Front desk preview"
      aria-disabled={disabled || undefined}
      className="rounded-xl border border-border bg-card p-3 aria-disabled:opacity-50"
    >
      <h3 className="mb-2 text-[13px] font-medium">Preview</h3>
      <div
        className={cn(
          "flex min-h-32 flex-col overflow-hidden rounded-lg border border-border bg-background text-[9px] leading-tight text-muted-foreground",
          phone ? "h-[220px] max-h-[48dvh]" : "h-[250px]",
        )}
      >
        <PreviewPart
          id="top-bar"
          active={active}
          className="flex h-7 shrink-0 items-center gap-1.5 border-b border-border bg-muted/60 px-2"
        >
          {phone && hasPanel(layout, "loops") ? (
            <div className="mr-auto min-w-0">{desks}</div>
          ) : (
            <span className="mr-auto truncate font-semibold text-foreground">
              Front desk
            </span>
          )}
          {optionIn(layout, "top-bar", TOKEN_METER) ? (
            <span className="font-semibold text-foreground">12.5 pts</span>
          ) : null}
          {phone ? (
            <PreviewPart
              id="tasks"
              visible={tasks}
              active={active}
              className="rounded-full border border-border px-1.5 py-0.5"
            >
              Tasks
            </PreviewPart>
          ) : null}
          <PreviewPart
            id="cards"
            visible={cards}
            active={active}
            className="flex items-center gap-1 rounded-full bg-primary/15 px-1.5 py-0.5 text-foreground"
          >
            {phone ? (
              <Inbox className="size-3" aria-hidden />
            ) : (
              <LayoutGrid className="size-3" aria-hidden />
            )}
            {phone ? "Inbox 1" : "1"}
          </PreviewPart>
          <Bell className="size-3" aria-hidden />
          <Menu className="size-3" aria-hidden />
        </PreviewPart>
        <div className="flex min-h-0 flex-1">
          {!phone ? (
            <PreviewPart
              id="tasks"
              visible={tasks}
              active={active}
              className="w-[34%] min-w-20 max-w-48 shrink-0 border-r border-border bg-card p-1.5"
            >
              <div className="px-1 py-1 font-semibold text-foreground">
                Front desk
              </div>
              {tasks ? desks : null}
              <PreviewPart
                id="filters"
                visible={tasks && hasPanel(layout, "filters")}
                active={active}
                className="space-y-0.5 rounded-sm px-1 py-1"
              >
                {["Waiting for me", "Working"].map((filter) => (
                  <div key={filter} className="truncate">
                    ✓ {filter}
                  </div>
                ))}
              </PreviewPart>
              <div className="mx-0.5 mb-1 mt-1 flex items-center gap-1 rounded-full bg-muted px-1.5 py-1">
                <Search className="size-2.5" aria-hidden /> Search
              </div>
              {["w-4/5", "w-3/5", "w-full"].map((width) => (
                <div
                  key={width}
                  className="space-y-1 border-b border-border px-1 py-2"
                >
                  <div
                    className={cn(
                      "h-1.5 rounded-full bg-muted-foreground/40",
                      width,
                    )}
                  />
                  <div className="h-1 w-1/2 rounded-full bg-muted-foreground/20" />
                </div>
              ))}
            </PreviewPart>
          ) : null}
          <div className="flex min-w-0 flex-1 flex-col gap-1 p-1.5">
            <PreviewPart
              id="desk-note"
              visible={hasPanel(layout, "desk-note")}
              active={active}
              className="flex items-center gap-1 rounded-sm border-b border-border px-1 py-0.5"
            >
              <Lock className="size-2.5 shrink-0" aria-hidden /> Private line
            </PreviewPart>
            <PreviewPart
              id="desk-progress"
              visible={hasPanel(layout, "desk-progress")}
              active={active}
              className="space-y-0.5 rounded-sm bg-muted px-1.5 py-1"
            >
              <div className="flex justify-between gap-1">
                <span>Tech</span>
                <span className="truncate">Last run · Done</span>
              </div>
              <div className="flex justify-between gap-1">
                <span>Discord</span>
                <span className="truncate">Next run · 10:30</span>
              </div>
            </PreviewPart>
            <PreviewPart
              id="chat"
              active={active}
              className="flex min-h-0 flex-1 flex-col gap-1 overflow-hidden rounded-sm p-1"
            >
              <div className="ml-auto max-w-full rounded-lg bg-primary/15 px-2 py-1 text-right text-foreground">
                What’s moving today?
              </div>
              <div className="px-0.5 py-1 text-foreground">
                Here’s what’s in progress.
              </div>
              <div className="mt-auto flex items-center justify-between gap-1 rounded-lg border border-border bg-muted px-2 py-1.5">
                <span className="truncate">Message Front desk</span>
                <Send className="size-2.5 shrink-0" aria-hidden />
              </div>
            </PreviewPart>
          </div>
          {!phone ? (
            <PreviewPart
              id="cards"
              visible={cards}
              active={active}
              className="w-[24%] max-w-36 shrink-0 border-l border-border bg-card p-1.5"
            >
              <div className="mb-2 font-semibold text-foreground">Cards</div>
              <div className="space-y-1 rounded-md border border-border bg-muted p-1.5">
                <div className="truncate text-foreground">Review</div>
                <div className="h-1 w-3/4 rounded-full bg-muted-foreground/40" />
                <div className="h-1 w-1/2 rounded-full bg-muted-foreground/20" />
              </div>
            </PreviewPart>
          ) : null}
        </div>
      </div>
      <figcaption className="mt-2 text-[length:var(--fd-t-10)] leading-snug tracking-tight text-muted-foreground">
        Your page, as you set it. Changes apply only to your Front desk.
      </figcaption>
    </figure>
  );
}
