// shadcn/ui Code Block for plain text (no highlighting), adapted to this dashboard's theme.
import type * as React from "react";

import { cn } from "@/lib/utils";

function CodeBlock({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="code-block"
      className={cn(
        "flex min-w-0 flex-col overflow-hidden rounded-md border border-border bg-muted/40",
        className,
      )}
      {...props}
    />
  );
}

function CodeBlockHeader({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="code-block-header"
      className={cn(
        "flex items-center gap-2 border-b border-border px-3 py-1.5 text-xs text-muted-foreground",
        className,
      )}
      {...props}
    />
  );
}

// Long lines wrap inside the block so it stays readable on a phone.
function CodeBlockContent({
  className,
  ...props
}: React.ComponentProps<"pre">) {
  return (
    <pre
      data-slot="code-block-content"
      className={cn(
        "max-h-80 min-w-0 overflow-auto whitespace-pre-wrap px-3 py-2 font-mono text-xs leading-relaxed text-foreground/90 [overflow-wrap:anywhere]",
        className,
      )}
      {...props}
    />
  );
}

export { CodeBlock, CodeBlockContent, CodeBlockHeader };
