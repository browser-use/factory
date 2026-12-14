import { IconCheck, IconCopy } from "@tabler/icons-react";
import { FileText } from "lucide-react";
import { type ReactNode, useRef, useState } from "react";
import { useMediaViewer } from "@/components/factory/MediaViewer";
import { Bubble, BubbleContent } from "@/components/ui/bubble";
import { Button } from "@/components/ui/button";
import {
  type ChatFile,
  fileUrl,
  formatSize,
  isInlineImage,
} from "@/lib/front-desk";
import { cn } from "@/lib/utils";
import { ChatImage } from "./ChatImage";

export function UserBubble({ children }: { children: ReactNode }) {
  return (
    <Bubble variant={null} align="end">
      <BubbleContent className="rounded-[var(--fd-r-20)] bg-muted px-4 py-2.5 whitespace-pre-wrap break-words text-foreground md:rounded-[var(--fd-radius-lg)] md:bg-[var(--fd-bubble)] md:py-3 max-md:text-[length:var(--phone-body)]">
        {children}
      </BubbleContent>
    </Bubble>
  );
}

/** Under a reply: a small copy button for the reply's Markdown, and on a phone the time beside it. */
export function ReplyFooter({ text, at }: { text: string; at: string }) {
  const [copied, setCopied] = useState(false);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  return (
    <div className="mt-2 flex items-center gap-3 text-muted-foreground max-md:text-[length:var(--phone-small)]">
      <Button
        type="button"
        variant="ghost"
        size="icon"
        title="Copy"
        aria-label="Copy reply"
        className="fd-hit -ml-2 size-8 rounded-full text-muted-foreground hover:bg-transparent hover:text-foreground"
        onClick={() => {
          void navigator.clipboard?.writeText(text).then(() => {
            setCopied(true);
            clearTimeout(timer.current);
            timer.current = setTimeout(() => setCopied(false), 1500);
          });
        }}
      >
        {copied ? (
          <IconCheck stroke={1.5} className="size-4" />
        ) : (
          <IconCopy stroke={1.5} className="size-4" />
        )}
      </Button>
      <span className="md:hidden">{at}</span>
    </div>
  );
}

/** Grey text with a light band sweeping across it (globals.css, .fd-shimmer); static grey when motion is reduced. The
 * band is a hidden copy of the text, so screen readers read it once. */
export function Shimmer({
  children,
  className,
}: {
  children: ReactNode;
  className?: string;
}) {
  return (
    <p className={cn("fd-shimmer w-fit", className)}>
      {children}
      <span aria-hidden="true" className="fd-shimmer-band">
        <span>{children}</span>
      </span>
    </p>
  );
}

/** "Thinking", shimmering. */
export function ThinkingText({ className }: { className?: string }) {
  return <Shimmer className={className}>Thinking</Shimmer>;
}

/** A file sent in a chat: an image shows (and opens large), anything else downloads. `id` names the message on the file route. */
export function Attachment({
  id,
  position,
  file,
}: {
  id: string;
  position: number;
  file: ChatFile;
}) {
  // an image that fails to load is still a file the reader can open
  const [broken, setBroken] = useState(false);
  const view = useMediaViewer();
  if (id === "sending")
    return (
      <span className="flex max-w-full items-center gap-2 rounded-xl border border-border bg-card px-3 py-2 text-sm text-muted-foreground">
        <FileText
          strokeWidth={1.5}
          className="h-4 w-4 shrink-0"
          aria-hidden="true"
        />
        <span className="min-w-0 truncate">{file.name}</span>
        <span className="shrink-0 text-xs">{formatSize(file.size)}</span>
      </span>
    );
  const url = fileUrl(id, position);
  if (isInlineImage(file.type) && !broken)
    return (
      <button
        type="button"
        onClick={() => view([{ url, name: file.name, kind: "image" }], 0)}
        title={file.name}
      >
        <ChatImage
          src={url}
          alt={file.name}
          loading="lazy"
          onError={() => setBroken(true)}
          className="max-h-48 max-w-full rounded-xl border border-border object-cover"
        />
      </button>
    );
  return (
    <a
      href={url}
      download={file.name}
      className="flex max-w-full items-center gap-2 rounded-xl border border-border bg-card px-3 py-2 text-sm hover:bg-accent"
    >
      <FileText
        className="h-4 w-4 shrink-0 text-muted-foreground"
        aria-hidden="true"
      />
      <span className="min-w-0 truncate">{file.name}</span>
      <span className="shrink-0 text-xs text-muted-foreground">
        {formatSize(file.size)}
      </span>
    </a>
  );
}
