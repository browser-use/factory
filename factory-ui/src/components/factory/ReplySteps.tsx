import { Terminal } from "lucide-react";
import { type ReactNode, useEffect, useState } from "react";
import { MessageMarkdown } from "@/components/factory/MessageMarkdown";
import { Badge } from "@/components/ui/badge";
import {
  CodeBlock,
  CodeBlockContent,
  CodeBlockHeader,
} from "@/components/ui/code-block";
import {
  Trace,
  TraceCollapsible,
  TraceCollapsibleContent,
  TraceCollapsibleTrigger,
  TraceDescription,
  TraceIcon,
  TraceLine,
  TraceTitle,
} from "@/components/ui/trace";
import type { Step, ToolCall } from "@/lib/front-desk";
import { cn } from "@/lib/utils";

const took = (ms?: number) =>
  !ms
    ? ""
    : ms < 1000
      ? `${Math.round(ms)} ms`
      : ms < 100_000
        ? `${(ms / 1000).toFixed(1)} s`
        : `${Math.round(ms / 1000)} s`;

export function ToolCallRow({ call }: { call: ToolCall }) {
  const title = call.summary || call.name;
  return <ToolTrace {...call} icon={<Terminal />} title={title} />;
}

export function ToolTrace(p: {
  icon: ReactNode;
  title: string;
  name: string;
  status?: string;
  duration?: number;
  input?: string;
  output?: string;
  truncated?: boolean;
  defaultOpen?: boolean;
  agent?: boolean;
}) {
  const { agent, name, input, output, status } = p;
  const bad = status === "failed" || status === "declined";
  const red = bad && "text-red-600 dark:text-red-400";
  const shell = agent && name === "shell";
  return (
    <TraceCollapsible defaultOpen={p.defaultOpen ?? bad}>
      <TraceCollapsibleTrigger
        className={agent ? "w-full max-md:min-h-9" : undefined}
      >
        <TraceLine
          className={cn(
            agent && "min-w-0 flex-1 max-md:text-[length:var(--phone-ui)]",
            red,
          )}
        >
          <TraceIcon>{p.icon}</TraceIcon>
          <TraceTitle
            className={cn(
              shell && "font-mono text-[13px]",
              agent && !bad && "text-foreground/80",
            )}
          >
            {p.title}
          </TraceTitle>
          {agent ? (
            <TraceDescription className={cn("ml-auto pl-2 text-xs", red)}>
              {[status === "completed" ? "" : status, took(p.duration)]
                .filter(Boolean)
                .join(" · ")}
            </TraceDescription>
          ) : null}
        </TraceLine>
      </TraceCollapsibleTrigger>
      <TraceCollapsibleContent>
        <CodeBlock>
          {shell ? null : (
            <CodeBlockHeader>
              {name}
              {p.truncated ? (
                <Badge variant="outline" className="ml-auto font-normal">
                  truncated
                </Badge>
              ) : null}
            </CodeBlockHeader>
          )}
          {input ? <CodeBlockContent>{input}</CodeBlockContent> : null}
          {output ? (
            <CodeBlockContent
              className={!agent || input ? "border-t border-border" : undefined}
            >
              {output}
            </CodeBlockContent>
          ) : null}
          {agent && !input && !output ? (
            <CodeBlockContent className="text-muted-foreground">
              Nothing to show
            </CodeBlockContent>
          ) : null}
        </CodeBlock>
      </TraceCollapsibleContent>
    </TraceCollapsible>
  );
}

/** A turn's work as one line, Working… while it runs, that opens to `children`: open while the turn runs, folded once it
 * finishes, and in between up to the reader; `rule` draws a line under it and `aside` fills the rest of the line. */
export function TurnTrace({
  running,
  title,
  at,
  rule,
  aside,
  runningTitle = "Working…",
  children,
}: {
  running: boolean;
  title: ReactNode;
  /** What the line says while the turn runs. */
  runningTitle?: ReactNode;
  at?: string;
  rule?: boolean;
  aside?: ReactNode;
  children: ReactNode;
}) {
  const [open, setOpen] = useState(running);
  useEffect(() => setOpen(running), [running]);
  return (
    <Trace>
      <TraceCollapsible open={open} onOpenChange={setOpen}>
        <div className="flex min-w-0 items-center gap-1">
          <TraceCollapsibleTrigger className="text-sm">
            <TraceLine
              status={running ? "running" : undefined}
              className={
                running ? "animate-pulse motion-reduce:animate-none" : undefined
              }
            >
              <TraceTitle>{running ? runningTitle : title}</TraceTitle>
              {at ? <TraceDescription>{at}</TraceDescription> : null}
            </TraceLine>
          </TraceCollapsibleTrigger>
          {aside}
        </div>
        {rule ? <div className="mt-2 h-px bg-border" /> : null}
        <TraceCollapsibleContent className="ml-0 border-l-0 pl-0">
          {children}
        </TraceCollapsibleContent>
      </TraceCollapsible>
    </Trace>
  );
}

/** What a reply did on its way: its earlier text and tool calls, as the main chat and the side chat show them. */
export function ReplySteps({ steps }: { steps: Step[] }) {
  return steps.map((s, i) => {
    const calls = s.tool_calls ?? [];
    return (
      // biome-ignore lint/suspicious/noArrayIndexKey: steps only grow
      <div key={i} className="flex flex-col gap-2">
        {s.text ? (
          <MessageMarkdown
            text={s.text}
            className="[--tw-prose-body:var(--muted-foreground)]"
          />
        ) : null}
        {calls.length === 1 ? (
          <ToolCallRow call={calls[0]} />
        ) : calls.length ? (
          <TraceCollapsible>
            <TraceCollapsibleTrigger>
              <TraceLine>
                <TraceIcon>
                  <Terminal />
                </TraceIcon>
                <TraceTitle>
                  {calls[calls.length - 1].summary ||
                    calls[calls.length - 1].name}
                </TraceTitle>
                <TraceDescription>+{calls.length - 1}</TraceDescription>
              </TraceLine>
            </TraceCollapsibleTrigger>
            <TraceCollapsibleContent>
              {calls.map((c) => (
                <ToolCallRow key={c.id} call={c} />
              ))}
            </TraceCollapsibleContent>
          </TraceCollapsible>
        ) : null}
      </div>
    );
  });
}
