import { ChevronDown, Play, X } from "lucide-react";
import { type ReactNode, useState } from "react";
import { Button } from "@/components/ui/button";
import type { VoiceCatchup } from "@/lib/api";
import { isPostSummary } from "@/lib/chat-rows";
import type { ChatItem } from "@/lib/front-desk";
import { cn } from "@/lib/utils";
import { AGENTS, AgentFace, type AgentKind } from "./Agent";

/** Front desk's catch-up after hours away: the update as text, and Hear it, which
 * starts a voice call that opens with it; browsers play no sound before a click. */
export function CatchupRow({
  agent,
  update,
  ready,
  onHear,
  onDismiss,
}: {
  agent: AgentKind;
  update: VoiceCatchup;
  ready: boolean;
  onHear: () => void;
  onDismiss: () => void;
}) {
  return (
    <div className="rounded-[10px] bg-muted/50 px-3 py-2 text-sm max-md:text-[length:var(--phone-ui)]">
      <div className="flex min-h-7 min-w-0 flex-wrap items-center gap-2">
        <AgentFace kind={agent} size={16} still decorative />
        <span className="font-medium text-foreground/90">Front desk</span>
        <span className="mr-auto tabular-nums text-muted-foreground">
          {update.away_hours} h away
        </span>
        <Button type="button" size="sm" disabled={!ready} onClick={onHear}>
          <Play aria-hidden="true" />
          Hear it
        </Button>
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className="size-7"
          aria-label="Dismiss catch-up"
          onClick={onDismiss}
        >
          <X aria-hidden="true" />
        </Button>
      </div>
      <p className="mt-2 whitespace-pre-wrap" dir="auto">
        {update.text}
      </p>
    </div>
  );
}

/**
 * An update group: the automatic events between the person's messages, told in Front desk's own words. Open, it shows Front desk's
 * summaries, each opening to its whole reply from its time; the lines that started them (GitHub, his local Codex, card lines,
 * quiet check-ins) wait behind "Details · N" in its corner and open as a quiet list below. The newest group is always
 * open; an older one is one line with Front desk's latest summary until tapped. Every line is drawn once.
 */
export function ChatRun({
  items,
  span,
  open,
  onOpenChange,
  newest = false,
  agent,
  keyOf,
  time,
  summary,
  full,
  detail,
}: {
  items: ChatItem[];
  /** The time the group spans (runSpan). */
  span: string;
  /** Kept by the chat, by line, so a group stays open as lines join it from either end. */
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** The chat's newest group: always open, with nothing to fold it. */
  newest?: boolean;
  agent: AgentKind;
  /** A line's React key in the chat. */
  keyOf: (it: ChatItem) => string;
  /** A line's local time. */
  time: (it: ChatItem) => string;
  /** Draws one of Front desk's summaries: its words and what it carries. */
  summary: (it: ChatItem) => ReactNode;
  /** Draws a summary's whole reply: what reached it, its steps and its words. */
  full: (it: ChatItem) => ReactNode;
  /** Draws one line behind Details. */
  detail: (it: ChatItem) => ReactNode;
}) {
  const [details, setDetails] = useState(false);
  const said = items.filter(isPostSummary);
  const raw = items.filter((it) => !isPostSummary(it));
  const shown = newest || open;
  const name = AGENTS[agent].name;
  const latest = said.at(-1);
  const head = (
    <>
      <AgentFace kind={agent} size={16} still decorative />
      <span className="shrink-0 font-medium text-foreground/90">{name}</span>
      {shown ? null : (
        <span
          dir="auto"
          className={cn(
            "min-w-0 flex-1 truncate text-left",
            latest ? "text-foreground/80" : "text-muted-foreground",
          )}
        >
          {latest
            ? firstLine(latest.text) ||
              (latest.running
                ? "Working…"
                : `Started ${latest.started?.join(", ")}`)
            : `${items.length} ${items.length === 1 ? "update" : "updates"}`}
        </span>
      )}
      <span className="shrink-0 tabular-nums text-muted-foreground">
        {span}
      </span>
    </>
  );
  return (
    <div
      data-update-group={newest ? "newest" : shown ? "open" : "closed"}
      className="rounded-[10px] bg-muted/50 px-3 py-2 text-sm max-md:text-[length:var(--phone-ui)]"
    >
      <div className="flex min-h-7 min-w-0 items-center gap-2">
        {newest ? (
          <span className="flex min-w-0 flex-1 items-center gap-2">{head}</span>
        ) : (
          <button
            type="button"
            aria-expanded={open}
            title={open ? "Fold this update" : "Show this update"}
            onClick={() => onOpenChange(!open)}
            className="flex min-w-0 flex-1 items-center gap-2 rounded-md text-left outline-hidden focus-visible:ring-2 focus-visible:ring-ring/50"
          >
            {head}
            <ChevronDown
              aria-hidden="true"
              className={cn(
                "size-3.5 shrink-0 text-muted-foreground transition-transform",
                open && "rotate-180",
              )}
            />
          </button>
        )}
        {shown && raw.length ? (
          <button
            type="button"
            aria-expanded={details}
            onClick={() => setDetails(!details)}
            className="shrink-0 rounded-md px-1 text-xs text-muted-foreground outline-hidden hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/50 max-md:text-[length:var(--phone-small)]"
          >
            Details · {raw.length}
          </button>
        ) : null}
      </div>
      {shown && said.length ? (
        <div className="mt-1 flex flex-col gap-2 pl-6">
          {said.map((it) => (
            <Summary key={keyOf(it)} item={it} time={time(it)} full={full}>
              {summary(it)}
            </Summary>
          ))}
        </div>
      ) : null}
      {shown && details && raw.length ? (
        <div className="mt-2 flex flex-col gap-2 border-t border-border/60 pt-2 text-muted-foreground">
          {raw.map((it) => (
            <div key={keyOf(it)} data-message-id={it.id}>
              {detail(it)}
            </div>
          ))}
        </div>
      ) : null}
    </div>
  );
}

/** One of Front desk's summaries; its time opens the whole reply in its place, and folds it back. */
function Summary({
  item,
  time,
  full,
  children,
}: {
  item: ChatItem;
  time: string;
  full: (it: ChatItem) => ReactNode;
  children: ReactNode;
}) {
  const [whole, setWhole] = useState(false);
  return (
    <div data-message-id={item.id}>
      {whole ? full(item) : children}
      <button
        type="button"
        aria-expanded={whole}
        aria-label={`${whole ? "Collapse reply" : "Expand reply inline"}, ${time}`}
        onClick={() => setWhole(!whole)}
        className="mt-0.5 rounded-md text-xs tabular-nums text-muted-foreground outline-hidden hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/50 max-md:text-[length:var(--phone-small)]"
      >
        {whole ? "Less" : time}
      </button>
    </div>
  );
}

const firstLine = (text: string) => text.trim().split("\n")[0];
