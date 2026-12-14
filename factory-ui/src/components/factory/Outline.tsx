import { ArrowUp, CaretDown, TextAlignLeft } from "@phosphor-icons/react";
import { type ReactNode, useState } from "react";
import { HtmlPage, type PageOutline } from "@/components/factory/HtmlPage";
import type { Zoom, ZoomInput } from "@/components/factory/ZoomBox";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import { cn } from "@/lib/utils";

export type Heading = { id: string; text: string; level: number };

/** The sections of a doc or page, the one being read marked. `anchors` makes each a link to its heading (a doc's own
 * address), so it opens in a new tab with ⌘; a page in a frame has no address for its headings. */
export function OutlineLinks({
  headings,
  current,
  onPick,
  anchors = true,
}: {
  headings: Heading[];
  current: string;
  onPick: (id: string) => void;
  anchors?: boolean;
}) {
  return (
    <ul className="doc-toc-list">
      {headings.map((h) => {
        const className = cn("doc-toc-link", h.level === 3 && "doc-toc-sub");
        const at = h.id === current ? "location" : undefined;
        return (
          <li key={h.id}>
            {anchors ? (
              <a
                href={`#${h.id}`}
                className={className}
                aria-current={at}
                onClick={(e) => {
                  if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
                  e.preventDefault();
                  onPick(h.id);
                }}
              >
                {h.text}
              </a>
            ) : (
              <button
                type="button"
                className={className}
                aria-current={at}
                onClick={() => onPick(h.id)}
              >
                {h.text}
              </button>
            )}
          </li>
        );
      })}
    </ul>
  );
}

/** A page with fewer sections than this needs no outline. */
const MIN_SECTIONS = 3;

/** A card's HTML page with an outline of its sections (its h2 headings): one compact row above the page that folds open,
 * at every width, so the page keeps the full width. The page reports its headings and the one in view (HtmlPage); a
 * pick scrolls the page there. */
export function OutlinedPage({
  url,
  title,
  zoom,
  onZoomInput,
  fit,
  fallback,
}: {
  url: string;
  title: string;
  zoom?: Zoom;
  onZoomInput?: (input: ZoomInput) => void;
  fit?: boolean;
  fallback?: ReactNode;
}) {
  const [outline, setOutline] = useState<PageOutline>({
    headings: [],
    at: 0,
  });
  // each pick is a new value, so picking the same section twice scrolls twice
  const [jump, setJump] = useState<{ to: number }>();
  const [fold, setFold] = useState(false);
  const headings: Heading[] = outline.headings.map((text, i) => ({
    id: String(i),
    text,
    level: 2,
  }));
  const shown = headings.length >= MIN_SECTIONS;
  const current = String(outline.at);
  const pick = (id: string) => {
    setFold(false);
    setJump({ to: Number(id) });
  };
  const toTop = (
    <div className="doc-actions">
      <button
        type="button"
        onClick={() => {
          setFold(false);
          setJump({ to: -1 });
        }}
      >
        <ArrowUp aria-hidden="true" />
        Scroll to top
      </button>
    </div>
  );
  return (
    <div className="page-toc-root">
      {shown ? (
        <Collapsible
          open={fold}
          onOpenChange={setFold}
          className="doc-fold page-fold"
        >
          <CollapsibleTrigger className="doc-fold-bar">
            <TextAlignLeft aria-hidden="true" />
            On this page
            <span className="doc-fold-at">{headings[outline.at]?.text}</span>
            <CaretDown aria-hidden="true" className="doc-fold-caret" />
          </CollapsibleTrigger>
          <CollapsibleContent className="doc-fold-body">
            <OutlineLinks
              headings={headings}
              current={current}
              onPick={pick}
              anchors={false}
            />
            <div className="doc-toc-sep" />
            {toTop}
          </CollapsibleContent>
        </Collapsible>
      ) : null}
      <div className="page-toc-main">
        <HtmlPage
          url={url}
          title={title}
          className="block size-full min-w-0 flex-1"
          zoom={zoom}
          onZoomInput={onZoomInput}
          fit={fit}
          onOutline={setOutline}
          jump={jump}
          fallback={fallback}
        />
      </div>
    </div>
  );
}
