// One Front desk message body as Markdown. Teammates post here, so raw HTML stays text and links keep the library's
// URL policy (no javascript: and similar); frontmatter extraction is off so a message starting with --- keeps its text.
import { autolinksExtension } from "@tanstack/markdown/extensions/autolinks";
import { streamingMarkdownExtension } from "@tanstack/markdown/extensions/streaming";
import { parseMarkdown } from "@tanstack/markdown";
import { Markdown, type MarkdownComponents } from "@tanstack/markdown/react";
import {
  type ComponentProps,
  createContext,
  isValidElement,
  memo,
  type ReactNode,
  useContext,
} from "react";
import { artifactIdOf, type ChatView } from "@/lib/front-desk";
import { factoryLinkedUrl } from "@/lib/factory-auth";
import { codeThemeCss, highlightCode } from "@/lib/highlight";
import { notePathOf } from "@/lib/notes";
import { cn } from "@/lib/utils";
import { ChatImage } from "./ChatImage";
import { ArtifactTile } from "./ReplyMedia";

const autolinks = autolinksExtension();
const extensions = [autolinks];
/** For text still being written: the streaming profile drops a half-written trailing block (an empty heading or list item). */
const streamingExtensions = [autolinks, streamingMarkdownExtension()];

/** The links a message's text gets when shown, by the same rule as its Markdown, for text that is not rendered (the chat box). */
export function findLinks(text: string) {
  const parser = autolinks.inlineParser;
  const found: { start: number; end: number; href: string }[] = [];
  if (!parser) return found;
  // what the sent message will link: a URL in `code` or an image's address is not one
  const linked = new Set<string>();
  const walk = (node: unknown) => {
    if (!node || typeof node !== "object") return;
    const n = node as { type?: string; href?: string; children?: unknown[] };
    if (n.type === "link" && n.href) linked.add(n.href);
    n.children?.forEach(walk);
  };
  walk(parseMarkdown(text, { extensions, frontmatter: false }));
  for (let i = 0; i < text.length; ) {
    const r = parser.markers.includes(text[i])
      ? parser.parse({
          source: text,
          index: i,
          options: {},
          inLink: false,
          parseInline: () => [],
        })
      : undefined;
    if (!r) {
      i++;
      continue;
    }
    if (r.node.type === "link" && linked.has(r.node.href))
      found.push({ start: i, end: i + r.length, href: r.node.href });
    i += r.length;
  }
  return found;
}

/** How a link to this site opens without a page load, where the page offers it. */
export const InPageLinks = createContext<((href: string) => void) | null>(null);

/** How a note in ~/factory-notes that a reply names opens in the notes viewer, where the page offers it (the user’s). */
export const OpenNote = createContext<((path: string) => void) | null>(null);

/** A link to this site as a path: written as one, or as a full link to this same origin (a reply naming
 * https://factory.example.com/factory?card=…); null for anything else. */
export function sitePath(href: string, origin: string): string | null {
  if (/^\/(?![/\\])/.test(href)) return href;
  try {
    const u = new URL(href);
    return u.origin === origin ? u.pathname + u.search + u.hash : null;
  } catch {
    return null;
  }
}

// a link to this site stays in the tab (a card or task opens in place); a note opens in the notes viewer; anything else
// opens a new tab
function MessageLink(props: ComponentProps<"a">) {
  // a link to a factory file shows the file itself (ReplyMedia.tsx), and stays a link until it loads
  const file = artifactIdOf(props.href);
  const words = file ? linkText(props.children) : "";
  return file ? (
    <ArtifactTile
      id={file}
      link={<SiteLink {...props} />}
      bare={words === props.href}
      words={words || undefined}
    />
  ) : (
    <SiteLink {...props} />
  );
}

/** A link's words without their formatting (`[**the demo**](…)` is "the demo"). */
function linkText(children: ReactNode): string {
  if (typeof children === "string" || typeof children === "number")
    return String(children);
  if (Array.isArray(children)) return children.map(linkText).join("");
  return isValidElement<{ children?: ReactNode }>(children)
    ? linkText(children.props.children)
    : "";
}

function SiteLink(props: ComponentProps<"a">) {
  const open = useContext(InPageLinks);
  const openNote = useContext(OpenNote);
  const href = props.href && factoryLinkedUrl(props.href);
  const note = href ? notePathOf(href) : null;
  // a note with no viewer on this page (Issues, for one) reads as its words, not a link to a page that does not exist
  if (note && !openNote) return <span>{props.children}</span>;
  if (openNote && note)
    return (
      <a
        {...props}
        href={href}
        onClick={(e) => {
          e.preventDefault();
          openNote(note);
        }}
      />
    );
  if (!href)
    return <a {...props} target="_blank" rel="noopener noreferrer nofollow" />;
  if (!/^\/(?![/\\])/.test(href))
    return (
      <a
        {...props}
        href={href}
        target="_blank"
        rel="noopener noreferrer nofollow"
        // a full link to this same site opens in place, decided on the click so the server and the page render alike
        onClick={(e) => {
          const path = sitePath(href, window.location.origin);
          if (
            !open ||
            !path ||
            e.metaKey ||
            e.ctrlKey ||
            e.shiftKey ||
            e.altKey
          )
            return;
          e.preventDefault();
          open(path);
        }}
      />
    );
  return (
    <a
      {...props}
      href={href}
      onClick={(e) => {
        if (!open || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
        e.preventDefault();
        open(href);
      }}
    />
  );
}

// a note's path written as code, as replies usually name files, opens it too
function MessageCode(props: ComponentProps<"code">) {
  const openNote = useContext(OpenNote);
  const text = typeof props.children === "string" ? props.children : "";
  const note = openNote && text && !props.className ? notePathOf(text) : null;
  if (!openNote || !note) return <code {...props} />;
  return (
    <button
      type="button"
      onClick={() => openNote(note)}
      className="cursor-pointer underline decoration-muted-foreground/50 underline-offset-2 hover:decoration-foreground"
    >
      <code {...props} />
    </button>
  );
}

const entities: Record<string, string> = {
  "&amp;": "&",
  "&lt;": "<",
  "&gt;": ">",
  "&quot;": '"',
  "&#39;": "'",
  "&#x27;": "'",
};
const unescapeHtml = (html: string) =>
  html.replace(/&(?:amp|lt|gt|quot|#39|#x27);/g, (e) => entities[e]);

/** The views the service read from the reply being drawn (item.views); none outside a Front desk reply. */
export const ReadViews = createContext<ChatView[]>([]);

/** A value with its object keys sorted and empty fields left out, as the service writes a view back (omitempty). */
const canonical = (v: unknown): unknown =>
  Array.isArray(v)
    ? v.map(canonical)
    : typeof v === "object" && v !== null
      ? Object.fromEntries(
          Object.entries(v)
            .filter(([, x]) => x !== undefined && x !== null && x !== "")
            .sort(([a], [b]) => (a < b ? -1 : 1))
            .map(([k, x]) => [k, canonical(x)]),
        )
      : v;

/** A factory-view code block (Front desk views.go) that is one of the views the service read from this reply (the same
 * JSON) is not shown: the reply draws its read views under its words (FactoryViews), as the call and the iPhone do. Any
 * other block, unfinished, invalid or past the limit, shows as the code it is, so nothing disappears unshown. */
function ViewlessPre(props: ComponentProps<"pre">) {
  const read = useContext(ReadViews);
  if ((props as { "data-lang"?: string })["data-lang"] !== "factory-view")
    return <pre {...props} />;
  // the library hands the block's text over as escaped HTML; a highlighted block (with tags) is never a view
  const html = isValidElement<{
    dangerouslySetInnerHTML?: { __html?: unknown };
  }>(props.children)
    ? props.children.props.dangerouslySetInnerHTML?.__html
    : undefined;
  let view: unknown;
  try {
    view =
      typeof html === "string" && !html.includes("<")
        ? JSON.parse(unescapeHtml(html))
        : undefined;
  } catch {
    view = undefined;
  }
  const key = JSON.stringify(canonical(view));
  const match =
    view === undefined
      ? undefined
      : read.find((r) => JSON.stringify(canonical(r)) === key);
  return match ? null : <pre {...props} />;
}

const components = {
  a: MessageLink,
  code: MessageCode,
  img: ChatImage,
  // a view block is drawn from the reply's views (FactoryViews), never shown as its JSON
  pre: ViewlessPre,
  // wide tables scroll inside the message instead of widening the page
  table: (props) => (
    <div className="my-3 max-w-full overflow-x-auto overscroll-x-contain">
      <table {...props} className="my-0 w-max min-w-full" />
    </div>
  ),
} satisfies MarkdownComponents;

// A message's text is parsed again only when it or how it shows changes, not each time the chat around it draws.
export const MessageMarkdown = memo(function MessageMarkdown({
  text,
  className,
  components: extra,
  anchors = false,
  plainCode = false,
  streaming = false,
}: {
  text: string;
  className?: string;
  /** Headings get ids and a # link, for a long document such as a doc. */
  anchors?: boolean;
  /** Code blocks as plain text, without syntax colours, for a calm long read. */
  plainCode?: boolean;
  /** The text is still being written. */
  streaming?: boolean;
  /** Added to or replacing the message's own, such as how images load. */
  components?: MarkdownComponents;
}) {
  return (
    <div
      className={cn(
        "fd-md fd-prose fd-prose-sm min-w-0 max-w-none [&_li]:[overflow-wrap:anywhere] [&_p]:[overflow-wrap:anywhere]",
        className,
      )}
    >
      {/* React 19 hoists this to <head> once, however many messages render */}
      <style href="fd-code-theme" precedence="default">
        {codeThemeCss}
      </style>
      <Markdown
        frontmatter={false}
        headingIds={anchors}
        headingAnchors={
          anchors
            ? { content: "#", className: "doc-anchor", ariaHidden: true }
            : false
        }
        extensions={streaming ? streamingExtensions : extensions}
        highlighter={plainCode ? undefined : highlightCode}
        components={{
          ...components,
          ...extra,
        }}
      >
        {text}
      </Markdown>
    </div>
  );
});
