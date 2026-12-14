import {
  FileAudio,
  FileImage,
  FileText,
  FileVideo,
  Globe,
  type LucideIcon,
  NotebookText,
} from "lucide-react";
import { Age } from "@/components/factory/Age";
import type { ViewKind } from "@/lib/front-desk";
import { noteName } from "@/lib/notes";
import { type RecentFile, recentKey } from "@/lib/recent-files";

const ICON: Record<"note" | ViewKind, LucideIcon> = {
  note: NotebookText,
  image: FileImage,
  video: FileVideo,
  audio: FileAudio,
  pdf: FileText,
  html: Globe,
  markdown: FileText,
  text: FileText,
};

const name = (f: RecentFile) => (f.kind === "note" ? noteName(f.path) : f.name);
/** A note's folder, or what a file is. */
const where = (f: RecentFile) =>
  f.kind === "file"
    ? "Card file"
    : f.path.includes("/")
      ? f.path.slice(0, f.path.lastIndexOf("/"))
      : "factory-notes";

/** The File preview tab while no card waits: the files opened lately in this browser, newest first; a click opens one
 * again. With none yet it keeps the old line. */
export function RecentFiles({
  files,
  onOpen,
}: {
  files: RecentFile[];
  onOpen: (f: RecentFile) => void;
}) {
  if (!files.length)
    return (
      <p className="p-5 text-[length:var(--fd-text-base)] text-muted-foreground">
        No file waiting on you.
      </p>
    );
  return (
    <div className="p-2">
      <h3 className="px-3 pb-1 pt-1 text-[length:var(--fd-text-xs)] font-medium text-muted-foreground">
        Recently opened
      </h3>
      <ul className="flex flex-col">
        {files.map((f) => {
          const Icon = ICON[f.kind === "note" ? "note" : f.media];
          return (
            <li key={recentKey(f)}>
              <button
                type="button"
                onClick={() => onOpen(f)}
                className="fd-press flex w-full min-w-0 items-center gap-3 rounded-[var(--fd-radius-md)] px-3 py-2 text-left hover:bg-sidebar-accent/60 active:bg-sidebar-accent"
              >
                <span className="flex size-8 shrink-0 items-center justify-center rounded-[var(--fd-radius-sm,0.5rem)] bg-media-placeholder text-muted-foreground">
                  <Icon className="size-4" strokeWidth={1.5} aria-hidden />
                </span>
                <span className="flex min-w-0 flex-1 flex-col">
                  <span
                    dir="auto"
                    className="truncate text-[length:var(--fd-text-sm)] font-medium text-foreground"
                  >
                    {name(f)}
                  </span>
                  <span className="truncate text-[length:var(--fd-text-xs)] text-muted-foreground">
                    {where(f)}
                  </span>
                </span>
                <span className="shrink-0 pl-2 text-[length:var(--fd-text-xs)] tabular-nums text-muted-foreground">
                  <Age at={f.at} />
                </span>
              </button>
            </li>
          );
        })}
      </ul>
    </div>
  );
}
