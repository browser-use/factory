import { FileText, ImageIcon } from "lucide-react";
import { MediaTile } from "@/components/factory/MediaTile";
import { tileOfTaskImage, useImageFailed } from "@/lib/media-tiles";
import { useContext } from "react";
import { HtmlPreview } from "@/components/factory/HtmlPage";
import { OpenFiles } from "@/lib/posted-files";
import {
  useMediaViewer,
  type ViewerItem,
  viewerItems,
} from "@/components/factory/MediaViewer";
import {
  type Task,
  type TaskImage,
  taskImagePreviewUrl,
  taskImageUrl,
} from "@/lib/front-desk";

const FRAME =
  "aspect-video w-full rounded-lg border border-border bg-muted object-cover object-top";

/** A file's first screen: a still opens full size in the viewer, a PDF shows its first page and an HTML page its top, and both
 * open in the viewer; a recording plays in place, muted, once opened. */
export function FilePreview({
  image,
  peers,
  items: given,
  className = FRAME,
}: {
  image: TaskImage;
  /** The files shown beside it, so the viewer can step through them. */
  peers: TaskImage[];
  /** What the viewer steps through instead, such as artifacts with their versions. */
  items?: ViewerItem[];
  className?: string;
}) {
  const view = useMediaViewer();
  const files = useContext(OpenFiles);
  const [broken, failureProps] = useImageFailed(image.id);
  const url = taskImageUrl(image.id);
  const open = () => {
    // a report's file opens in File preview beside the task, where the chat's file rows open theirs
    if (files && image.kind === "fyi")
      return files.open({
        key: `file:${image.id}`,
        task: "",
        title: image.label,
        at: image.at,
        files: [image],
      });
    const items = given ?? viewerItems(peers);
    view(
      items,
      items.findIndex((v) => v.url === url),
    );
  };
  // a recording opens where every other file does, and plays there with sound
  if (image.media === "video" || image.media === "audio")
    return (
      <MediaTile
        media={tileOfTaskImage(image)}
        onOpen={open}
        className={`${className} h-auto w-full max-w-none sm:h-auto sm:w-full`}
      />
    );
  if (image.media === "html")
    return (
      <HtmlPreview
        url={url}
        title={image.label}
        className={`${className} transition-opacity hover:opacity-90`}
        onOpen={open}
      />
    );
  return (
    <button
      type="button"
      onClick={open}
      aria-label={`Open ${image.label}`}
      className="group block w-full overflow-hidden rounded-lg"
    >
      {image.media === "markdown" || image.media === "text" ? (
        <span
          className={`${className} flex flex-col items-center justify-center gap-1.5 text-xs text-muted-foreground`}
        >
          <FileText className="size-5" strokeWidth={1.5} aria-hidden="true" />
          {image.label}
        </span>
      ) : broken ? (
        <span
          className={`${className} flex flex-col items-center justify-center gap-1.5 text-xs text-muted-foreground`}
        >
          <ImageIcon className="size-5" strokeWidth={1.5} aria-hidden="true" />
          Can't show this file
        </span>
      ) : (
        <img
          src={image.media === "pdf" ? taskImagePreviewUrl(image.id) : url}
          alt={image.label}
          loading="lazy"
          {...failureProps}
          className={`${className} transition-opacity group-hover:opacity-90`}
        />
      )}
    </button>
  );
}

/** How many of a task's PRs merged, each counted once however many events name it; nothing while none has. Whether
 * they are live is the row's own step line. */
function prSummary(task: Task) {
  const merged = new Set(
    task.events
      .filter((e) => e.text.startsWith("PR merged"))
      .map(
        (e) =>
          /^https:\/\/github\.com\/[^/]+\/[^/]+\/pull\/\d+(?=[/?#]|$)/.exec(
            e.url,
          )?.[0],
      )
      .filter(Boolean),
  ).size;
  if (!merged) return "";
  return merged === 1 ? "1 PR merged" : `${merged} PRs merged`;
}

/** A task's results under its row: up to three pictures, one pill for the other files and one line for its PRs; the
 * task's events themselves stay in the chat. */
export function TaskResults({ task }: { task: Task }) {
  const view = useMediaViewer();
  const all = task.images ?? [];
  // the newest three pictures or recordings; +N opens every file of the task, PDFs and pages included, in the viewer
  const images = all
    .filter((i) => i.media === "image" || i.media === "video")
    .slice(0, 3);
  const more = all.filter((i) => !images.includes(i));
  const prs = prSummary(task);
  if (!all.length && !prs) return null;
  return (
    <div className="mx-3 flex flex-col items-start gap-1 py-1 pl-[1.625rem]">
      {images.length ? (
        <div className="flex flex-wrap gap-1">
          {images.map((image) => (
            <div
              key={image.id}
              className="h-[60px] w-24 overflow-hidden rounded-lg"
            >
              <FilePreview
                image={image}
                peers={all}
                className="h-[60px] w-full rounded-lg border border-border bg-muted object-cover object-top"
              />
            </div>
          ))}
        </div>
      ) : null}
      {more.length || prs ? (
        <div className="flex max-w-full items-center gap-2 text-[length:var(--fd-text-xs)]">
          {more.length ? (
            <button
              type="button"
              aria-label={`Open all ${all.length} files of ${task.title}`}
              onClick={() => view(viewerItems(all), all.indexOf(more[0]))}
              className="shrink-0 rounded-md bg-accent/40 px-2 py-1 hover:bg-accent"
            >
              {images.length ? `+${more.length}` : more.length}{" "}
              {more.length === 1 ? "file" : "files"}
            </button>
          ) : null}
          {prs ? (
            <span className="min-w-0 truncate text-muted-foreground">
              {prs}
            </span>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
