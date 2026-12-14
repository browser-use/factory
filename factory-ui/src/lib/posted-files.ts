import { createContext } from "react";
import { FILE_KINDS, type TaskImage } from "@/lib/front-desk";
import type { RecentFile } from "@/lib/recent-files";

export type PostedFiles = {
  /** The chat line's id: which row File preview shows. */
  key: string;
  task: string;
  title: string;
  at: string;
  files: TaskImage[];
  body?: string;
};

const MEDIA = new Set<string>(FILE_KINDS);
// a posted file's id, as the service names it; never "." or ".."
const FILE = /^([\w-][\w.-]{0,63})\/(\w+)$/;

/** A task report, or a files line from before reports included their text. */
export function postedFiles(
  key: string,
  text: string,
  at: string,
): PostedFiles | null {
  const [header] = text.split("\n", 1);
  const [what, task = "", title = "", list = ""] = header.split(" · ");
  const report = what === "report posted";
  if ((!report && what !== "files posted") || !task) return null;
  const files = list.split(" ").flatMap((f): TaskImage[] => {
    const m = f.match(FILE);
    return m && MEDIA.has(m[2] as TaskImage["media"])
      ? [
          {
            id: m[1],
            label: title || task,
            kind: "fyi",
            at,
            media: m[2] as TaskImage["media"],
          },
        ]
      : [];
  });
  if (!report && !files.length) return null;
  const body = text
    .slice(header.length)
    .replace(/^\r?\n/, "")
    .trimEnd(); // only the separator: a leading indent is Markdown
  return {
    key,
    task,
    title: title || task,
    at,
    files,
    ...(report && { body }),
  };
}

/** Opens a post's files: in File preview beside the chat, or full screen on a phone; shown is the row File preview shows. */
export const OpenFiles = createContext<{
  open: (f: PostedFiles) => void;
  shown?: string;
} | null>(null);

/** Where a recently opened file opens again: a note in the Note tab; a card file in File preview while the File viewer
 * setting holds on a wide screen, else in the media viewer as before. */
export function openRecent(
  f: RecentFile,
  inViewer: boolean,
  to: {
    note: (path: string) => void;
    files: (posted: PostedFiles) => void;
    viewer: (f: Extract<RecentFile, { kind: "file" }>) => void;
  },
) {
  if (f.kind === "note") return to.note(f.path);
  if (!inViewer) return to.viewer(f);
  to.files({
    key: `recent:${f.id}`,
    task: f.name,
    title: f.name,
    at: f.at,
    files: [{ id: f.id, label: f.name, kind: "fyi", at: f.at, media: f.media }],
  });
}
