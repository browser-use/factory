import { useNavigate, useSearch } from "@tanstack/react-router";
import { Layers, LayoutGrid, List } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef } from "react";
import { EmptyLine, ReadState } from "@/components/factory/Card";
import { Badge } from "@/components/ui/badge";
import { Shell } from "@/components/kx/Shell";
import { PhoneBar } from "@/components/factory/PhoneList";
import {
  MediaViewerProvider,
  type ViewerItem,
  useMediaViewer,
  viewerItems,
  viewerVersions,
} from "@/components/factory/MediaViewer";
import { FilePreview } from "@/components/factory/TaskImages";
import { Tab, TabBar, TabCount, Tabs } from "./ViewPicker";
import { apiService } from "@/lib/api";
import {
  ARTIFACT_PAGE_SIZE,
  ARTIFACT_TABS,
  type Artifact,
  type ArtifactSearch,
  type ArtifactState,
  artifactKey,
  artifactQuery,
} from "@/lib/artifacts";
import { useDashboardRead } from "@/lib/dashboard-query";
import { instant } from "@/lib/instant";

import { useUrlSearchBox } from "@/hooks/use-url-search-box";
import { int } from "@/lib/kpi/format";
import { cn } from "@/lib/utils";
import { Pager } from "./Pager";
import { ArtifactsSkeleton } from "./Skeletons";
import { localTime } from "@/lib/time-zone";

const STATE: Record<ArtifactState, { word: string; className: string }> = {
  open: { word: "Open", className: "bg-primary text-primary-foreground" },
  approved: { word: "Approved", className: "bg-green-600/90 text-white" },
  changes: { word: "Changes", className: "bg-amber-600/90 text-white" },
  replaced: { word: "Replaced", className: "bg-neutral-700 text-neutral-100" },
  closed: { word: "Closed", className: "bg-neutral-700 text-neutral-100" },
  done: { word: "Done", className: "bg-neutral-700 text-neutral-100" },
  backlog: {
    word: "Filed as issue",
    className: "bg-neutral-700 text-neutral-100",
  },
};

const PREVIEW =
  "aspect-[16/10] w-full rounded-[var(--fd-radius-md,0.75rem)] border border-border bg-media-placeholder object-cover object-top";

function StateBadge({
  state,
  className,
}: {
  state?: ArtifactState;
  className?: string;
}) {
  if (!state) return null;
  const s = STATE[state];
  return (
    <Badge
      variant="pill"
      className={cn(
        "pointer-events-none border-transparent shadow-sm",
        s.className,
        className,
      )}
    >
      {s.word}
    </Badge>
  );
}

const newest = (a: Artifact) => a.versions[0]?.n ?? 1;

const meta = (a: Artifact) =>
  `${a.task} · ${localTime(a.at)}${newest(a) > 1 ? ` · ${newest(a)} versions` : ""}`;

/** "v7" on the preview of an artifact with more than one version. */
function VersionBadge({ a }: { a: Artifact }) {
  if (newest(a) < 2) return null;
  return (
    <Badge
      variant="pill"
      className="pointer-events-none absolute right-2.5 top-2.5 border-white/15 bg-black/75 font-semibold text-white shadow-sm"
    >
      <Layers className="h-3.5 w-3.5" strokeWidth={1.75} aria-hidden="true" />v
      {newest(a)}
    </Badge>
  );
}

/** What the viewer steps through: each artifact's newest file, with every version to pick from. */
const artifactItems = (items: Artifact[]): ViewerItem[] =>
  items.flatMap((a) =>
    viewerItems([a]).map((item) => ({
      ...item,
      versions: viewerVersions(a.versions),
    })),
  );

function GridItem({ a, viewer }: { a: Artifact; viewer: ViewerItem[] }) {
  return (
    <li className="flex min-w-0 flex-col gap-2">
      <div className="relative flex flex-col">
        <FilePreview image={a} peers={[]} items={viewer} className={PREVIEW} />
        <VersionBadge a={a} />
      </div>
      <div className="min-w-0 px-0.5">
        {/* the state badge's height, kept with or without one, so every card has one height */}
        <div className="flex min-h-6 min-w-0 items-center gap-2">
          <p
            className="min-w-0 flex-1 min-h-[1lh] truncate text-[length:var(--fd-t-15)] font-medium leading-5"
            title={a.title}
          >
            {a.title}
          </p>
          <StateBadge state={a.state} className="shrink-0 shadow-none" />
        </div>
        <p className="truncate text-[13px] leading-[18px] text-muted-foreground">
          {meta(a)}
        </p>
      </div>
    </li>
  );
}

function ListItem({ a, viewer }: { a: Artifact; viewer: ViewerItem[] }) {
  return (
    <li className="flex min-w-0 items-center gap-4 border-b border-border py-3 last:border-b-0">
      <div className="relative flex w-28 shrink-0 flex-col sm:w-36">
        <FilePreview image={a} peers={[]} items={viewer} className={PREVIEW} />
        <VersionBadge a={a} />
      </div>
      <div className="min-w-0 flex-1">
        <p
          className="min-h-[1lh] truncate text-sm font-medium leading-5"
          title={a.title}
        >
          {a.title}
        </p>
        <p className="truncate text-xs leading-5 text-muted-foreground">
          {meta(a)}
        </p>
      </div>
      <StateBadge state={a.state} className="shrink-0" />
    </li>
  );
}

/** Opens the file a shared link names, at its version, once; the link then leaves the address bar so a reload does not
 * open it again. */
function OpenShared({ id, onOpened }: { id: string; onOpened: () => void }) {
  const view = useMediaViewer();
  const done = useRef("");
  const res = useDashboardRead(
    ["factory-artifact", id] as const,
    (signal) => apiService.getFrontDeskArtifact(id, signal),
    true,
  );
  useEffect(() => {
    const a = res.data;
    if (!a || done.current === id) return;
    done.current = id;
    const versions = viewerVersions(a.versions);
    const at = versions.find((v) => v.item.id === id) ?? versions[0];
    if (at) view([{ ...at.item, versions }], 0);
    onOpened();
  }, [res.data, id, view, onOpened]);
  if (res.isError && done.current !== id)
    return <ReadState q={res} what="That shared artifact" />;
  return null;
}

/** Every page, image and PDF posted for a task, newest first, each artifact once with its versions: tabs by kind, a
 * search, and a grid or a list. */
export default function Artifacts() {
  const navigate = useNavigate();
  const search = useSearch({ from: "/factory/artifacts" });
  const query = artifactQuery(search);
  // a tab or search change starts over at page 1; defaults stay out of the URL
  const pick = (next: Partial<ArtifactSearch>, replace = false) =>
    navigate({
      from: "/factory/artifacts",
      to: "/factory/artifacts",
      replace,
      search: (s: ArtifactSearch) => {
        const r = { ...s, ...next };
        return {
          ...r,
          page: "page" in next ? r.page : undefined,
          q: r.q || undefined,
        };
      },
    });
  const dropShared = useCallback(
    () =>
      navigate({
        from: "/factory/artifacts",
        to: "/factory/artifacts",
        replace: true,
        search: (s: ArtifactSearch) => ({ ...s, a: undefined }),
      }),
    [navigate],
  );
  const [typed, setTyped] = useUrlSearchBox(query.q, (q, replace) =>
    pick({ q }, replace),
  );
  const res = useDashboardRead(
    artifactKey(query),
    (signal) => apiService.getFrontDeskArtifacts(query, signal),
    true,
    { ...instant, placeholderData: (prev) => prev },
  );
  const items = res.data?.items ?? [];
  const viewer = useMemo(() => artifactItems(items), [items]);
  const count = (t: (typeof ARTIFACT_TABS)[number][0]) => res.data?.counts[t];
  return (
    <MediaViewerProvider>
      <Shell
        title="Artifacts"
        sub="Every page, image and PDF posted for a task"
      >
        {search.a ? <OpenShared id={search.a} onOpened={dropShared} /> : null}
        <PhoneBar
          tabs={
            <TabBar
              label="Kind"
              opts={ARTIFACT_TABS.map(
                ([t, label]) =>
                  [
                    t,
                    <>
                      {label}
                      <TabCount
                        n={count(t) == null ? null : int(count(t) ?? 0)}
                      />
                    </>,
                  ] as const,
              )}
              cur={query.tab}
              onPick={(t) => pick({ tab: t === "all" ? undefined : t })}
            />
          }
        >
          <span className="sp" />
          <input
            className="input"
            type="search"
            enterKeyHint="search"
            aria-label="Search artifacts"
            placeholder="Search title or task"
            value={typed}
            onChange={(e) => setTyped(e.target.value)}
          />
          <Tabs
            type="single"
            aria-label="View"
            value={query.view}
            onValueChange={(v) =>
              v &&
              pick({
                view: v === "list" ? "list" : undefined,
                page: search.page,
              })
            }
          >
            <Tab value="grid" aria-label="Grid">
              <LayoutGrid strokeWidth={1.5} />
            </Tab>
            <Tab value="list" aria-label="List">
              <List strokeWidth={1.5} />
            </Tab>
          </Tabs>
        </PhoneBar>
        {res.isError && !res.data ? (
          <ReadState q={res} what="Artifacts" />
        ) : !res.data ? (
          <ArtifactsSkeleton />
        ) : !items.length ? (
          <EmptyLine className="empty">
            {query.page > 1
              ? "Nothing on this page."
              : query.q
                ? "Nothing matches that search."
                : "Nothing posted here yet."}
          </EmptyLine>
        ) : query.view === "list" ? (
          <ul className="mt-2">
            {items.map((a) => (
              <ListItem key={a.id} a={a} viewer={viewer} />
            ))}
          </ul>
        ) : (
          <ul className="mt-4 grid grid-cols-1 gap-x-5 gap-y-7 sm:grid-cols-2 xl:grid-cols-3">
            {items.map((a) => (
              <GridItem key={a.id} a={a} viewer={viewer} />
            ))}
          </ul>
        )}
        <Pager
          to="/factory/artifacts"
          page={query.page}
          total={res.data?.total ?? 0}
          size={ARTIFACT_PAGE_SIZE}
          prev="Newer"
          next="Older"
        />
      </Shell>
    </MediaViewerProvider>
  );
}
