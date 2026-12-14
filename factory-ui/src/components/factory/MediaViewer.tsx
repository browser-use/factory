import {
  createContext,
  type ReactNode,
  Suspense,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import type { Shown } from "@/components/factory/MediaViewerDialog";
import { useAddRecent } from "@/lib/recent-files";
import { fileUrlOf, type TaskImage, type ViewKind } from "@/lib/front-desk";
import { tileOfTaskImage } from "@/lib/media-tiles";
import { openerNow } from "@/lib/opener";
import { openLink } from "@/lib/external-links";
import { lazyPart } from "@/lib/stale-deploy";

// the viewer loads when a file first opens (web-desk-light)
const Viewer = lazyPart(() =>
  import("@/components/factory/MediaViewerDialog").then((m) => ({
    default: m.Viewer,
  })),
);
/** One file the page can show in the viewer: an image, video, voice clip, PDF or page. A posted file has an id, which
 * the Share button links to; an artifact also carries its versions to pick from. */
export type ViewerItem = {
  url: string;
  name: string;
  kind: ViewKind;
  id?: string;
  about?: string;
  /** A video's or voice clip's length and a clip's peaks, drawn by the service (lib/media-tiles.ts). */
  facts?: string;
  versions?: ViewerVersion[];
};

/** One file of one version of an artifact, newest version first; a version with several files has a row for each. */
export type ViewerVersion = {
  n: number;
  at: string;
  changes?: string;
  item: ViewerItem;
};

const viewerItem = (i: TaskImage): ViewerItem => ({
  url: fileUrlOf(i),
  name: i.label,
  kind: i.media,
  id: i.url ? undefined : i.id,
  about: i.about,
  facts: tileOfTaskImage(i).facts,
});

/** A task's files as the viewer shows them, videos and voice clips included. */
export const viewerItems = (images: TaskImage[]): ViewerItem[] =>
  images.map(viewerItem);

/** An artifact's versions as the viewer lists them: every shown file of every version, newest version first. */
export const viewerVersions = (
  versions: { n: number; at: string; changes?: string; files: TaskImage[] }[],
): ViewerVersion[] =>
  versions.flatMap((v) =>
    viewerItems(v.files).map((item) => ({
      n: v.n,
      at: v.at,
      changes: v.changes,
      item,
    })),
  );

/** `footer` sits under the file, outside its scroll: a card's feedback box. */
type Open = (items: ViewerItem[], index: number, footer?: ReactNode) => void;

const ViewerContext = createContext<Open | null>(null);

/** Opens images and PDFs in a dialog over the page; outside a provider a link just opens the file in a new tab. */
export function useMediaViewer(): Open {
  const open = useContext(ViewerContext);
  return useCallback<Open>(
    (items, index, footer) => {
      if (open) open(items, index, footer);
      else if (items[index]) openLink(items[index].url);
    },
    [open],
  );
}

export function MediaViewerProvider({ children }: { children: ReactNode }) {
  const opener = useRef<HTMLElement | null>(null);
  // what was last shown stays after closing (open false), so the viewer closes with it on screen
  const [shown, setShown] = useState<Shown | null>(null);
  const open = useMemo<Open>(
    () => (items, index, footer) => {
      opener.current = openerNow();
      setShown({ items, index, footer, open: true });
    },
    [],
  );
  // the posted file on screen goes to the top of File preview's recent files, also after an arrow or a version pick, and
  // again when the same file opens again
  const current = shown?.open ? shown.items[shown.index] : undefined;
  const addRecent = useAddRecent();
  useEffect(() => {
    if (current?.id)
      addRecent({
        kind: "file",
        id: current.id,
        name: current.name,
        media: current.kind,
        at: new Date().toISOString(),
      });
  }, [current, addRecent]);
  return (
    <ViewerContext.Provider value={open}>
      {children}
      {shown ? (
        <Suspense fallback={null}>
          <Viewer
            shown={shown}
            onIndex={(index) => setShown((s) => (s ? { ...s, index } : s))}
            onPick={(item) =>
              setShown((s) =>
                s
                  ? {
                      ...s,
                      items: s.items.map((it, i) =>
                        i === s.index ? item : it,
                      ),
                    }
                  : s,
              )
            }
            onClose={() => setShown((s) => (s ? { ...s, open: false } : s))}
            returnFocus={() => opener.current}
          />
        </Suspense>
      ) : null}
    </ViewerContext.Provider>
  );
}
