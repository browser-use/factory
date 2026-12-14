import { useQuery } from "@tanstack/react-query";
import type { ComponentProps } from "react";
import { htmlFileQuery } from "@/components/factory/HtmlPage";
import { MessageMarkdown } from "@/components/factory/MessageMarkdown";
import { Skeleton } from "@/components/ui/skeleton";

/** A file's pictures load from nowhere, as in a page's frame: only a data: image shows, any other is its alt text. */
const OFFLINE = {
  img: ({ src, alt }: ComponentProps<"img">) =>
    typeof src === "string" && src.startsWith("data:image/") ? (
      <img src={src} alt={alt ?? ""} className="max-w-full" />
    ) : (
      <span>{alt}</span>
    ),
};

/** A Markdown or plain-text file, read once: Markdown as the chat shows a message, plain text as it was written. */
export function TextFile({
  url,
  markdown,
}: {
  url: string;
  markdown: boolean;
}) {
  const { data, isPending } = useQuery(htmlFileQuery(url));
  if (isPending) return <Skeleton className="h-40 w-full rounded-none" />;
  if (data === undefined)
    return (
      <p className="p-6 text-sm text-muted-foreground">
        This file couldn't load.
      </p>
    );
  return (
    <div className="mx-auto max-w-3xl p-6">
      {markdown ? (
        <MessageMarkdown text={data} components={OFFLINE} />
      ) : (
        <pre className="whitespace-pre-wrap break-words font-mono text-sm">
          {data}
        </pre>
      )}
    </div>
  );
}
