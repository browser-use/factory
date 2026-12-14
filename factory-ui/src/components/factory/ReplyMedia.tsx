import { type ReactNode, useContext } from "react";
import { MediaTile } from "@/components/factory/MediaTile";
import {
  useMediaViewer,
  viewerItems,
  viewerVersions,
} from "@/components/factory/MediaViewer";
import { apiService } from "@/lib/api";
import { useDashboardRead } from "@/lib/dashboard-query";
import type { TaskImage } from "@/lib/front-desk";
import { tileOfTaskImage } from "@/lib/media-tiles";
import { OpenFiles } from "@/lib/posted-files";

// A link in a Front desk reply to a factory file (/factory/artifacts?a=<id>, as Share copies it) shows that file inline,
// as a task thread shows its files: a video's still and length, a picture, a voice clip, a page's first screen. A click opens it in File
// preview beside the chat, or the viewer.

/** The file a reply links to, as its tile; the link itself while the file loads or when it can't be read. A link written
 * with words of its own ("[the proposal](…)") keeps them above the tile, or uses them as a video's caption title. */
export function ArtifactTile({
  id,
  link,
  bare,
  words,
}: {
  id: string;
  link: ReactNode;
  bare: boolean;
  words?: string;
}) {
  const files = useContext(OpenFiles);
  const view = useMediaViewer();
  const res = useDashboardRead(
    ["factory-artifact", id] as const,
    (signal) => apiService.getFrontDeskArtifact(id, signal),
    true,
  );
  // a read that failed again (the file deleted, or another desk's) shows the link, not what was read before
  const a = res.isError ? undefined : res.data;
  const file: TaskImage | undefined = a
    ? (a.versions.flatMap((v) => v.files).find((f) => f.id === id) ?? a)
    : undefined;
  if (!file) return link;
  const videoTitle = file.media === "video" && !bare ? words : undefined;
  const openedFile = videoTitle ? { ...file, label: videoTitle } : file;
  const open = () =>
    files && a
      ? files.open({
          key: `artifact:${id}`,
          task: a.task,
          title: a.title,
          at: file.at,
          files: [openedFile],
        })
      : view(
          [
            {
              ...viewerItems([openedFile])[0],
              versions: a ? viewerVersions(a.versions) : undefined,
            },
          ],
          0,
        );
  return (
    <>
      {bare || file.media === "video" ? null : link}
      <span className="my-2 block">
        <MediaTile
          media={tileOfTaskImage(file)}
          onOpen={open}
          titleOverride={videoTitle}
        />
      </span>
    </>
  );
}
