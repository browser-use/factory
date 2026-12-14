import {
  ChevronRight,
  FileText,
  Film,
  Image as ImageIcon,
  Play,
} from "lucide-react";
import { type CSSProperties, type ReactNode, useState } from "react";
import {
  clock,
  shownTiles,
  type TileMedia,
  useMediaFacts,
  useImageFailed,
} from "@/lib/media-tiles";
import { cn } from "@/lib/utils";

/** What a file is, for a tile's second line and the label a screen reader hears. */
const WHAT: Record<TileMedia["kind"], string> = {
  image: "Picture",
  video: "Video",
  audio: "Voice clip",
  pdf: "PDF",
  html: "Page",
  markdown: "Markdown",
  text: "Text",
};

/** The frame every picture and video tile shares; a phone gets a smaller one, set by the caller's className. */
const FRAME =
  "fd-press relative block shrink-0 overflow-hidden rounded-[var(--fd-r-14)] border border-border bg-media-placeholder";
/**
 * A video tile keeps its video's shape: --ar is the
 * still's width over its height, and a tile is at most 220 px wide on a phone and 284 px wider, with a tall one capped in
 * height (260 px on a phone and 360 px wider, and about half the screen) so it fits. Until its still is read a tile takes
 * a wide video's shape, the size every video tile had before.
 */
const VIDEO_WIDTH =
  "w-[min(220px,calc(min(260px,50dvh)*var(--ar)))] sm:w-[min(284px,calc(min(360px,60dvh)*var(--ar)))]";
const WIDE = 284 / 160;
/** The shape of each still read, so a tile shown again starts in its shape. */
const ratios = new Map<string, number>();

/** A video still's width over its height: the one read, else WIDE; `onSize` takes the still's size when it loads. */
function useStillRatio(src?: string) {
  const [read, setRead] = useState<{ src: string; ratio: number }>();
  const ratio =
    (src && (read?.src === src ? read.ratio : ratios.get(src))) || WIDE;
  const onSize = (width: number, height: number) => {
    if (!src || !width || !height) return;
    const r = width / height;
    ratios.set(src, r);
    setRead((was) =>
      was?.src === src && was.ratio === r ? was : { src, ratio: r },
    );
  };
  return [ratio, onSize] as const;
}

export function VideoCaption({
  title,
  about,
}: {
  title: ReactNode;
  about?: string;
}) {
  if (!about && !title) return null;
  return (
    <span className="mt-1.5 block w-full min-w-0 text-sm">
      <span dir="auto" className="block truncate font-medium text-foreground">
        {title}
      </span>
      {about ? (
        <span
          dir="auto"
          className="line-clamp-2 break-words text-muted-foreground"
        >
          {about}
        </span>
      ) : null}
    </span>
  );
}

/**
 * One file in the chat as a tile; a click opens it (onOpen), never plays it in place. `more` puts "+N" over the tile for the files not shown. A picture or still that fails to load leaves the tile
 * with the kind's icon, the same size, so the chat never jumps.
 */
export function MediaTile({
  media,
  onOpen,
  more = 0,
  className,
  titleOverride,
}: {
  media: TileMedia;
  onOpen: () => void;
  more?: number;
  className?: string;
  titleOverride?: ReactNode;
}) {
  const [ratio, onSize] = useStillRatio(
    media.kind === "video" ? media.preview : undefined,
  );
  // the kind first: a report's files share its title, and each button must say which file it opens
  const label = `Open ${WHAT[media.kind].toLowerCase()}: ${media.name}${more ? `, and ${more} more` : ""}`;
  if (media.kind === "image" || media.kind === "video") {
    const captioned = media.kind === "video" && (media.about || titleOverride);
    const shape = { "--ar": ratio } as CSSProperties;
    const button = (
      <button
        type="button"
        onClick={onOpen}
        aria-label={label}
        title={media.name}
        style={media.kind === "video" ? shape : undefined}
        className={cn(
          FRAME,
          media.kind === "video"
            ? cn("aspect-[var(--ar)]", captioned ? "w-full" : VIDEO_WIDTH)
            : "size-[92px] sm:size-36",
          className,
        )}
      >
        <Still
          src={media.kind === "video" ? media.preview : media.url}
          kind={media.kind}
          onSize={media.kind === "video" ? onSize : undefined}
        />
        {media.kind === "video" ? <VideoMarks media={media} /> : null}
        {more ? (
          <span className="absolute inset-0 flex items-center justify-center bg-black/50 text-xl font-semibold text-white">
            +{more}
          </span>
        ) : null}
      </button>
    );
    if (!captioned) return button;
    return (
      <span
        style={shape}
        className={cn(
          "block min-w-0 shrink-0",
          className ? "w-full" : VIDEO_WIDTH,
        )}
      >
        {button}
        <VideoCaption title={titleOverride ?? media.name} about={media.about} />
      </span>
    );
  }
  if (media.kind === "audio")
    return (
      <button
        type="button"
        onClick={onOpen}
        aria-label={label}
        title={media.name}
        className={cn(
          "fd-press flex h-16 w-full max-w-[290px] shrink-0 items-center gap-2.5 rounded-[var(--fd-r-14)] border border-border bg-card px-3 text-left hover:bg-accent/40",
          className,
        )}
      >
        <span className="flex size-9 shrink-0 items-center justify-center rounded-full bg-primary text-primary-foreground">
          <Play className="ml-0.5 size-3.5 fill-current" aria-hidden="true" />
        </span>
        <AudioMarks media={media} />
      </button>
    );
  return (
    <button
      type="button"
      onClick={onOpen}
      aria-label={label}
      title={media.name}
      className={cn(
        "fd-press flex h-16 w-full max-w-[290px] min-w-0 shrink-0 items-center gap-2.5 rounded-[var(--fd-r-14)] border border-border bg-card py-2 pl-2 pr-3 text-left hover:bg-accent/40",
        className,
      )}
    >
      <span className="relative size-12 shrink-0 overflow-hidden rounded-[var(--fd-r-9)] bg-media-placeholder">
        <Still src={media.preview} kind={media.kind} cover />
      </span>
      <span className="flex min-w-0 flex-1 flex-col">
        <span dir="auto" className="truncate font-medium text-foreground">
          {media.name}
        </span>
        <span className="truncate text-sm text-muted-foreground">
          {WHAT[media.kind]}
        </span>
      </span>
      <ChevronRight
        strokeWidth={1.5}
        className="size-4 shrink-0 text-muted-foreground"
        aria-hidden="true"
      />
    </button>
  );
}

/** A tile's picture, or its kind's icon while there is none or it fails; `onSize` hears the picture's size once read. */
function Still({
  src,
  kind,
  cover,
  onSize,
}: {
  src?: string;
  kind: TileMedia["kind"];
  cover?: boolean;
  onSize?: (width: number, height: number) => void;
}) {
  const [failed, failureProps] = useImageFailed(src);
  const Icon =
    kind === "video" ? Film : kind === "image" ? ImageIcon : FileText;
  if (!src || failed)
    return (
      <span className="absolute inset-0 flex items-center justify-center text-muted-foreground">
        <Icon strokeWidth={1.5} className="size-5" aria-hidden="true" />
      </span>
    );
  return (
    <img
      src={src}
      alt=""
      loading="lazy"
      draggable={false}
      onError={failureProps.onError}
      // a still read from the cache may be complete before React listens for its load
      ref={(image) => {
        failureProps.ref(image);
        if (image?.complete && image.naturalWidth)
          onSize?.(image.naturalWidth, image.naturalHeight);
      }}
      onLoad={(e) =>
        onSize?.(e.currentTarget.naturalWidth, e.currentTarget.naturalHeight)
      }
      className={cn(
        "absolute inset-0 size-full object-cover",
        cover && "object-top",
      )}
    />
  );
}

/** The play button over a video's still and its length in the corner, once the facts are read. */
function VideoMarks({ media }: { media: TileMedia }) {
  const facts = useMediaFacts(media.facts).data;
  return (
    <>
      <span className="absolute left-1/2 top-1/2 flex size-11 -translate-x-1/2 -translate-y-1/2 items-center justify-center rounded-full bg-black/55 text-white shadow-[0_0_0_1px_rgb(255_255_255/0.18)] backdrop-blur-sm">
        <Play className="ml-0.5 size-4 fill-current" aria-hidden="true" />
      </span>
      {facts ? (
        <span className="absolute bottom-2 right-2 rounded-md bg-black/60 px-1.5 py-1 font-mono text-xs leading-none text-white tabular-nums">
          {clock(facts.duration_ms)}
        </span>
      ) : null}
    </>
  );
}

/** A clip's sound as bars and its length; flat bars of the same width while the facts load or when there are none. */
function AudioMarks({ media }: { media: TileMedia }) {
  const facts = useMediaFacts(media.facts).data;
  return (
    <>
      <Wave peaks={facts?.peaks} className="h-7 flex-1" />
      <span className="w-10 shrink-0 text-right font-mono text-xs text-muted-foreground tabular-nums">
        {facts ? clock(facts.duration_ms) : ""}
      </span>
    </>
  );
}

const FLAT = Array.from({ length: 48 }, () => 12);

/** Bars for a clip's peaks; `played` (0 to 1) colours the part already heard. */
export function Wave({
  peaks,
  played = 0,
  className,
}: {
  peaks?: number[];
  played?: number;
  className?: string;
}) {
  const bars = peaks?.length ? peaks : FLAT;
  return (
    <span
      aria-hidden="true"
      className={cn(
        "flex min-w-0 items-center gap-px overflow-hidden",
        className,
      )}
    >
      {bars.map((p, i) => (
        <span
          // the bars never move or change order
          // biome-ignore lint/suspicious/noArrayIndexKey: a bar is its place in the clip
          key={i}
          className={cn(
            "min-w-0 flex-1 rounded-full",
            i / bars.length < played ? "bg-primary" : "bg-muted-foreground/55",
          )}
          style={{ height: `${Math.max(12, p)}%` }}
        />
      ))}
    </span>
  );
}

/** A post's files as one row of tiles: pictures and videos first, up to three, the third carrying "+N"; voice clips and
 * other files below them, each on its own. A click opens the file clicked, with the others to page through. */
export function MediaTiles({
  items,
  onOpen,
  max = 3,
}: {
  items: TileMedia[];
  onOpen: (index: number) => void;
  max?: number;
}) {
  const visual = items
    .map((m, i) => ({ m, i }))
    .filter(({ m }) => m.kind === "image" || m.kind === "video");
  const rest = items
    .map((m, i) => ({ m, i }))
    .filter(({ m }) => m.kind !== "image" && m.kind !== "video");
  const { shown, more } = shownTiles(visual, max);
  return (
    <div className="flex flex-col gap-2">
      {shown.length ? (
        <div className="flex flex-wrap items-start gap-2 sm:gap-2.5">
          {shown.map(({ m, i }, at) => (
            <MediaTile
              key={m.url}
              media={m}
              onOpen={() => onOpen(i)}
              more={at === shown.length - 1 ? more : 0}
            />
          ))}
        </div>
      ) : null}
      {rest.map(({ m, i }) => (
        <MediaTile key={m.url} media={m} onOpen={() => onOpen(i)} />
      ))}
    </div>
  );
}
