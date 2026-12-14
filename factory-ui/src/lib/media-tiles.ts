// One tile family for every file the Front desk chat shows: a picture's
// thumbnail, a video's still with its length, a voice clip's sound and length, and any other file's first page and name.
// A click opens it in the viewer. The service draws a video's still and its facts once, when the file is stored
// (frontdesk-service mediafacts.go); a tile only reads them.
import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { factoryFileUrl } from "@/lib/factory-auth";
import {
  type ChatMedia,
  type FileKind,
  kindOfFile,
  mediaUrl,
  type TaskImage,
  taskImagePreviewUrl,
  taskImageUrl,
} from "@/lib/front-desk";

export function useImageFailed(key?: string) {
  const [failed, setFailed] = useState<string>();
  const onError = () => setFailed(key);
  const ref = (image: HTMLImageElement | null) => {
    if (image?.complete && !image.naturalWidth) onError();
  };
  return [failed === key, { onError, ref }] as const;
}

/** What a tile shows of one file. */
export type TileMedia = {
  kind: FileKind;
  /** The file's bytes. */
  url: string;
  name: string;
  about?: string;
  /** A video's still or a PDF's or page's first screen, drawn by the service. */
  preview?: string;
  /** A video's or voice clip's length and a clip's peaks (MediaFacts), drawn by the service. */
  facts?: string;
};

/** A video's or voice clip's length and a clip's loudness in equal slices, 0 to 100 (frontdesk-service MediaFacts). */
export type MediaFacts = { duration_ms: number; peaks?: number[] };

const hasFacts = (kind: FileKind) => kind === "video" || kind === "audio";
const hasPreview = (kind: FileKind) =>
  kind === "video" || kind === "pdf" || kind === "html";

/** A file a task kept: posted by ask, or sent by Front desk when it has a url of its own. */
export function tileOfTaskImage(f: TaskImage): TileMedia {
  const details = {
    kind: f.media,
    name: f.label,
    ...(f.about !== undefined && { about: f.about }),
  };
  if (f.url) return { ...details, url: f.url };
  const url = taskImageUrl(f.id);
  return {
    ...details,
    url,
    preview: hasPreview(f.media) ? taskImagePreviewUrl(f.id) : undefined,
    facts: hasFacts(f.media) ? `${url}/facts` : undefined,
  };
}

/** A file Front desk sent with its reply; undefined for one no viewer shows, which stays a download. */
export function tileOfChatMedia(m: ChatMedia): TileMedia | undefined {
  const kind = kindOfFile(m);
  if (!kind) return undefined;
  // the still and facts are reads of the service's /chat-media routes; the bytes keep their own route
  const part = (p: string) =>
    factoryFileUrl(
      `/admin/factory/front-desk/chat-media/${encodeURIComponent(m.id)}/${m.n}/${p}`,
    );
  return {
    kind,
    url: mediaUrl(m),
    name: m.name,
    preview: kind === "video" ? part("preview") : undefined,
    facts: hasFacts(kind) ? part("facts") : undefined,
  };
}

/** A length as a player shows it: 0:27, 4:05, 1:02:03; a part second rounds up, so a clip is never 0:00. */
export function clock(ms: number) {
  const all = Math.max(1, Math.ceil(ms / 1000));
  const h = Math.floor(all / 3600);
  const m = Math.floor((all % 3600) / 60);
  const s = String(all % 60).padStart(2, "0");
  return h ? `${h}:${String(m).padStart(2, "0")}:${s}` : `${m}:${s}`;
}

/** A file's facts, read once: they never change under their url. */
export function useMediaFacts(url: string | undefined) {
  return useQuery({
    queryKey: ["media-facts", url],
    enabled: !!url,
    staleTime: Number.POSITIVE_INFINITY,
    gcTime: 30 * 60_000,
    retry: 1,
    queryFn: async ({ signal }) => {
      const r = await fetch(url as string, { signal, credentials: "include" });
      if (!r.ok) throw new Error(`facts ${r.status}`);
      return (await r.json()) as MediaFacts;
    },
  });
}

/** Up to `max` tiles, the last one carrying "+N" for the rest, so a post of many pictures stays one row. */
export function shownTiles<T>(items: T[], max: number) {
  const shown = items.slice(0, max);
  return { shown, more: items.length - shown.length };
}
