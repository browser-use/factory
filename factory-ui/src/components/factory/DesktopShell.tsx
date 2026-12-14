// The Front desk page's desktop parts: the title bar, the right panel with its tabs, and the task folders and side chat
// the phone shares.
import { EmptyLine, ErrorLine } from "@/components/factory/Card";
import { MediaPlayer } from "@/components/factory/MediaPlayer";
import { tileOfTaskImage } from "@/lib/media-tiles";
import { isComposing } from "@ui-sdk/core";
import { Toggle } from "@ui-sdk/react/toggle";
import {
  useInfiniteQuery,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { useHotkeys } from "@tanstack/react-hotkeys";
import {
  ChevronDown,
  FileText,
  Folder,
  FolderOpen,
  Inbox,
  ListChecks,
  MessagesSquare,
  NotebookText,
  PanelRight,
  Plus,
  X,
} from "lucide-react";
import {
  type ElementType,
  type ReactNode,
  Suspense,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { lazyPart } from "@/lib/stale-deploy";
import { MessageMarkdown } from "@/components/factory/MessageMarkdown";
import { TextFile } from "@/components/factory/TextFile";
import { noteName } from "@/lib/notes";
import { useAddRecent, useRecentFiles } from "@/lib/recent-files";
import { openRecent, type PostedFiles } from "@/lib/posted-files";
import { useStaff } from "@/lib/staff";
import { RecentFiles } from "@/components/factory/RecentFiles";
import {
  ReplyFooter,
  ThinkingText,
  UserBubble,
} from "@/components/factory/ChatBits";
import type { OpenNotification } from "@/components/factory/Notifications";
import { Menu, MenuContent, MenuItem, MenuTrigger } from "@/components/ui/menu";
import { Drawer, DrawerContent } from "@/components/ui/drawer";
import { useSidebarShortcut } from "@/components/ui/sidebar";
import { ShortcutTip } from "@/components/factory/ShortcutTip";
import { IconButton, PageActions } from "@/components/factory/Toolbar";
import { ReplySteps, TurnTrace } from "@/components/factory/ReplySteps";
import { apiService } from "@/lib/api";
import { sideReplyText } from "@/lib/quick-actions";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import { HtmlPage } from "@/components/factory/HtmlPage";
import { useMediaViewer, viewerItems } from "@/components/factory/MediaViewer";
import { useDashboardScope } from "@/lib/dashboard-scope";
import {
  DONE_PAGE,
  type DoneTasksPage,
  doneTasksKey,
  fileProblem,
  isInlineImage,
  MAX_TEXT_BYTES,
  type Step,
  type Task,
  type TaskImage,
  fileUrlOf,
  taskImageUrl,
  utf8Bytes,
} from "@/lib/front-desk";
import { chosenKey, Composer, FileDrop, LocalImage } from "./Composer";
import { useMedia } from "@/lib/use-media";
import { cn } from "@/lib/utils";
import { useKeysBackFromFrame } from "@/hooks/use-keys-back-from-frame";
import { openerNow } from "@/lib/opener";
import { EndPill, useStickToEnd } from "./StickToEnd";
import { working } from "./TaskFilter";
import { DrawerHead, PHONE_SHEET } from "./PhoneOverlay";
import { localTime } from "@/lib/time-zone";
import {
  closePane,
  focusPane,
  forSaving,
  newPaneId,
  NO_PANES,
  openPane,
  type Pane,
  type Panes,
  parsePanes,
  RECENT,
  setScroll,
  setTitle,
} from "@/lib/panes";
import { type SideChats, useSideChat } from "@/lib/side-chats";

const PdfPages = lazyPart(() => import("./PdfPages"));
// a note's editor (CodeMirror) loads when a note opens (ios-safari-perf)
const NoteViewer = lazyPart(() =>
  import("@/components/factory/NoteViewer").then((m) => ({
    default: m.NoteViewer,
  })),
);

const priorityRank = (t: Task) => Number(t.priority?.slice(1) ?? 9);
/** By priority, then by id, so a row stays where it is when a task updates. */
const byPriority = (a: Task, b: Task) =>
  priorityRank(a) - priorityRank(b) || a.id.localeCompare(b.id);

/** A folder of the sidebar: its rows, or only its name and count while it is folded. Cards and Working start open. */
export function Folded({
  title,
  count,
  closed = false,
  children,
}: {
  title: string;
  count: number;
  /** Starts folded; its children mount, and load, only once it is opened. */
  closed?: boolean;
  children: ReactNode;
}) {
  const [shown, setShown] = useState(!closed);
  // Done opens while a search shows its matches, and folds again when the search ends, so it reads no pages unasked
  useEffect(() => setShown(!closed), [closed]);
  const Icon = shown ? FolderOpen : Folder;
  return (
    <Collapsible render={<section />} open={shown} onOpenChange={setShown}>
      <CollapsibleTrigger className="mx-2 flex h-[var(--fd-row)] w-[calc(100%-1rem)] items-center gap-2.5 rounded-[var(--fd-radius-md)] px-2 text-left text-[length:var(--fd-text-base)] hover:bg-sidebar-accent">
        <Icon
          strokeWidth={1.5}
          className="size-[var(--fd-icon)] shrink-0 text-muted-foreground"
        />
        <span className="min-w-0 flex-1 truncate">{title}</span>
        <span className="text-[length:var(--fd-text-sm)] tabular-nums text-muted-foreground">
          {count}
        </span>
      </CollapsibleTrigger>
      <CollapsibleContent className="contents">{children}</CollapsibleContent>
    </Collapsible>
  );
}

const WHO_ACTS = ["Waiting on you", "Factory is on it", "Waiting on others"];

/** The open task rows by who acts next: the tasks with a card waiting on this person, the
 * ones the factory is working on, and the ones waiting on someone else, each by priority; on a computer and a phone alike.
 * A folder stays while any open task belongs in it (`present`), so a search that hides its rows keeps its fold and lets
 * the last rows animate out. */
export function WhoActsGroups({
  tasks,
  present = tasks,
  needsYou,
  taskList,
}: {
  tasks: Task[];
  present?: Task[];
  needsYou: (t: Task) => boolean;
  taskList: (tasks: Task[]) => ReactNode;
}) {
  const group = (t: Task) => (needsYou(t) ? 0 : working(t) ? 1 : 2);
  return (
    <>
      {WHO_ACTS.map((title, i) => {
        const rows = tasks.filter((t) => group(t) === i);
        return rows.length || present.some((t) => group(t) === i) ? (
          <Folded key={title} title={title} count={rows.length}>
            {taskList([...rows].sort(byPriority))}
          </Folded>
        ) : null;
      })}
    </>
  );
}

/** The list header: how many open tasks need this person and how many are working, in words. */
export function ListCounts({
  tasks,
  needsYou,
  lead,
  children,
}: {
  tasks: Task[];
  needsYou: (t: Task) => boolean;
  lead?: ReactNode;
  /** Buttons at the end of the line, such as Search. */
  children?: ReactNode;
}) {
  const need = tasks.filter(needsYou).length;
  const busy = tasks.filter(working).length;
  return (
    <div className="flex min-h-8 items-center gap-4 pl-4 pr-2 pb-1 text-[length:var(--fd-text-sm)] text-muted-foreground">
      {lead}
      <span>
        <span className="text-foreground tabular-nums">{need}</span>
        {need === 1 ? " needs you" : " need you"}
        {need ? (
          <span
            aria-hidden="true"
            className="ml-1 inline-block size-1.5 rounded-full bg-primary align-[0.2em]"
          />
        ) : null}
      </span>
      <span>
        <span className="text-foreground tabular-nums">{busy}</span> working
      </span>
      {children ? (
        <span className="ml-auto flex items-center">{children}</span>
      ) : null}
    </div>
  );
}

/** The Done folder: closed at first, and nothing loads until it is opened; a search shows its matches in it, open. */
export function DoneFolder({
  count,
  exact,
  total,
  taskList,
  own,
  tasks,
}: {
  count: number;
  exact?: boolean;
  total: number;
  taskList: (tasks: Task[]) => ReactNode;
  own?: (t: Task) => boolean;
  tasks?: Task[];
}) {
  return (
    <Folded title="Done" count={count} closed={tasks === undefined}>
      {tasks ? (
        taskList(tasks)
      ) : (
        <DoneTasks
          count={count}
          exact={exact}
          total={total}
          taskList={taskList}
          own={own}
        />
      )}
    </Folded>
  );
}

/**
 * The finished tasks, newest finished first, a page at a time: the next page loads as the end of the list scrolls into
 * view. When the total of finished tasks changes, the pages loaded so far are read again, so a task that just finished shows.
 */
export function DoneTasks({
  count,
  exact = true,
  total,
  taskList,
  own,
}: {
  count: number;
  /** Whether count is exact; one that may fall short never stops the paging. */
  exact?: boolean;
  /** Every desk's finished tasks, own or not. */
  total: number;
  taskList: (tasks: Task[]) => ReactNode;
  /** The pages hold every desk's tasks: only these are listed, and paging stops once all `count` of them are. */
  own?: (t: Task) => boolean;
}) {
  const scope = useDashboardScope();
  const q = useInfiniteQuery({
    queryKey: [...scope.key, ...doneTasksKey],
    queryFn: ({ pageParam, signal }) =>
      apiService.getFrontDeskDoneTasks(pageParam, signal),
    initialPageParam: 0,
    getNextPageParam: (last: DoneTasksPage) =>
      last.offset + DONE_PAGE < last.total
        ? last.offset + DONE_PAGE
        : undefined,
    enabled: scope.enabled,
  });
  const {
    hasNextPage,
    isFetching,
    isFetchingNextPage,
    isError,
    fetchNextPage,
    refetch,
  } = q;
  // the total the pages shown were read at; a read already under way when it changed is followed by a fresh one
  const readAt = useRef(total);
  useEffect(() => {
    if (isFetching || readAt.current === total) return;
    readAt.current = total;
    void refetch();
  }, [total, isFetching, refetch]);
  // a task that finished while paging moves every later one down a place, so the next page can repeat a row
  const tasks = useMemo(() => {
    const ids = new Set<string>();
    return (q.data?.pages ?? [])
      .flatMap((p) => p.tasks)
      .filter((t) => !ids.has(t.id) && ids.add(t.id));
  }, [q.data]);
  const listed = own ? tasks.filter(own) : tasks;
  const more = hasNextPage && !(own && exact && listed.length >= count);
  const end = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = end.current;
    if (!el || !more || isFetchingNextPage || isError) return;
    const seen = new IntersectionObserver(([entry]) => {
      if (entry?.isIntersecting) void fetchNextPage();
    });
    seen.observe(el);
    return () => seen.disconnect();
  }, [more, isFetchingNextPage, isError, fetchNextPage]);
  return (
    <>
      {/* the next page loads once the last stretch of the list is on screen: a marker at the very end can sit under the
          sidebar's clipped bottom edge and never show */}
      <div className="relative">
        {taskList(listed)}
        <div
          ref={end}
          aria-hidden
          className="pointer-events-none absolute inset-x-0 bottom-0 h-[600px] max-h-full"
        />
      </div>
      {isError ? (
        <ErrorLine
          what="Finished tasks"
          className="px-4 py-2"
          onRetry={() => void refetch()}
        />
      ) : q.isPending || isFetchingNextPage ? (
        <EmptyLine className="px-4 py-2">Reading finished tasks…</EmptyLine>
      ) : null}
    </>
  );
}

function ChatTitle({
  title,
  icon,
}: {
  title: string;
  /** Drawn before the title, such as the agent's face on its own chat. */
  icon?: ReactNode;
}) {
  return (
    <h1 className="flex min-w-0 flex-1 items-center gap-2 text-[length:var(--fd-text-base)] font-medium">
      {icon}
      {/* at least a few words of the title stay when the chat pane is narrow; the actions take what is left */}
      <span
        className={cn(
          "truncate",
          title.length > 8 && "min-w-[var(--fd-title-min,8ch)]",
        )}
      >
        {title}
      </span>
    </h1>
  );
}

/** The chat's title bar: the title and the actions every Factory page shares (Toolbar.tsx PageActions). */
export function ChatTitleBar({
  title,
  titleIcon,
  actions,
  onSideChat,
  panelOpen,
  onOpenPanel,
  onOpenNotification,
  approvals,
  lead,
  meter,
}: {
  title: string;
  /** Drawn before the title (ChatTitle icon). */
  titleIcon?: ReactNode;
  actions?: ReactNode;
  onSideChat: () => void;
  panelOpen: boolean;
  onOpenPanel: () => void;
  onOpenNotification: OpenNotification;
  approvals: ReactNode;
  /** Back, forward and the sidebar button, here while the task list is hidden. */
  lead?: ReactNode;
  /** The token meter, first of the actions, where the person's layout has it. */
  meter?: ReactNode;
}) {
  return (
    <header
      className={cn(
        "@container/titlebar hidden h-[var(--fd-titlebar)] shrink-0 items-center gap-3 bg-[var(--fd-chrome)] pr-2 [--fd-count-ring:var(--fd-chrome)] md:grid",
        // with the meter, the title gives way down to a few words, then the meter, so the two never meet
        meter &&
          "[--fd-title-min:6ch] [&_h1]:min-w-[var(--fd-title-min)] [&_h1]:[contain:inline-size]",
        meter
          ? "grid-cols-[minmax(min-content,1fr)_minmax(0,max-content)]"
          : "grid-cols-[minmax(0,1fr)_minmax(max-content,1fr)]",
        lead ? "pl-4" : "pl-6",
      )}
    >
      <div className="flex min-w-0 items-center gap-1">
        {lead}
        <ChatTitle title={title} icon={titleIcon} />
        {actions}
      </div>
      <PageActions
        meter={meter}
        approvals={approvals}
        onOpenNotification={onOpenNotification}
        onSideChat={onSideChat}
        panelOpen={panelOpen}
        onOpenPanel={onOpenPanel}
      />
    </header>
  );
}

function FilePreview({
  chosen,
  onCloseChosen,
  onOpenNote,
  onOpenFiles,
}: {
  /** Opens a recent card file here in File preview where the panel fits; without it, the media viewer. */
  onOpenFiles?: (posted: PostedFiles) => void;
  /** Files a click opened: a row in the chat, a recent file; with none, the files opened lately. */
  chosen: PostedFiles | null;
  onCloseChosen: () => void;
  onOpenNote: (path: string) => void;
}) {
  const view = useMediaViewer();
  const recent = useRecentFiles();
  // one header row: the title, Open (the full-screen viewer) and close; the files below it, nothing repeated
  if (chosen)
    return (
      <div className="flex h-full flex-col">
        <div className="flex items-center gap-2 px-3 py-2">
          <p className="min-w-0 flex-1 truncate text-[length:var(--fd-text-sm)] text-muted-foreground">
            {chosen.title}
          </p>
          <button
            type="button"
            onClick={() => view(viewerItems(chosen.files), 0)}
            className="text-[length:var(--fd-text-sm)] hover:underline"
          >
            Open
          </button>
          <IconButton label="Close file" onClick={onCloseChosen}>
            <X strokeWidth={1.5} />
          </IconButton>
        </div>
        {/* a new pick starts at its top */}
        <div key={chosen.key} className="min-h-0 flex-1 overflow-y-auto">
          {chosen.files.map((f) => (
            <div
              key={f.id}
              className={
                chosen.files.length === 1
                  ? "h-full"
                  : f.media === "html"
                    ? "h-[70vh]"
                    : undefined
              }
            >
              <FileView image={f} alone={chosen.files.length === 1} />
            </div>
          ))}
        </div>
      </div>
    );
  // nothing is picked for him: until he opens a file, the files opened lately
  return (
    <RecentFiles
      files={recent}
      onOpen={(f) =>
        openRecent(f, !!onOpenFiles, {
          note: onOpenNote,
          files: (p) => onOpenFiles?.(p),
          viewer: (r) =>
            view(
              [
                {
                  url: taskImageUrl(r.id),
                  name: r.name,
                  kind: r.media,
                  id: r.id,
                },
              ],
              0,
            ),
        })
      }
    />
  );
}

/** One posted file, as File preview shows it under its header: a page in its sandboxed frame, a PDF's pages, a
 * recording or a picture. */
function FileView({ image, alone }: { image: TaskImage; alone: boolean }) {
  const url = fileUrlOf(image);
  if (image.media === "html")
    return (
      <div className="flex h-full flex-col px-3 pb-3">
        <HtmlPage
          url={url}
          title={image.label}
          className="min-h-0 w-full flex-1 rounded-[var(--fd-radius-md)] border border-border"
        />
      </div>
    );
  if (image.media === "markdown" || image.media === "text")
    return <TextFile url={url} markdown={image.media === "markdown"} />;
  // a recording plays from a copy the page fetched: Safari plays nothing from the file's own address (MediaPlayer)
  if (image.media === "video" || image.media === "audio")
    return (
      <div className="h-full min-h-64">
        <MediaPlayer
          url={url}
          kind={image.media}
          name={image.label}
          about={image.about}
          facts={tileOfTaskImage(image).facts}
          autoPlay={alone}
        />
      </div>
    );
  return (
    <div className="px-3 pb-3">
      {image.media === "pdf" ? (
        <Suspense fallback={null}>
          <PdfPages url={url} />
        </Suspense>
      ) : (
        <img
          alt={image.label}
          src={url}
          className="w-full rounded-[var(--fd-radius-md)] border border-border"
        />
      )}
    </div>
  );
}

/** A tab of a right panel: here, and on the other Factory pages (ChatPanel). */
export function PanelTab({
  label,
  icon: Icon,
  keys,
  active,
  count,
  onClick,
  onClose,
}: {
  label: string;
  icon: ElementType;
  /** What waits in it, beside the label; nothing at zero. */
  count?: number;
  /** Its shortcut, shown on hover. */
  keys?: string[];
  active: boolean;
  onClick: () => void;
  /** None for a tab that stays. */
  onClose?: () => void;
}) {
  const select = (
    <Toggle
      pressed={active}
      onPressedChange={onClick}
      className={cn(
        "flex h-full min-w-0 flex-1 items-center gap-1.5 pl-[var(--tab-px)] text-left",
        !onClose && "pr-[var(--tab-px)]",
      )}
    >
      <Icon className="size-3.5 shrink-0" aria-hidden />
      <span className="min-w-0 truncate">{label}</span>
      {count ? (
        <span className="flex h-[18px] min-w-[18px] shrink-0 items-center justify-center rounded-full bg-primary px-1 text-[length:var(--fd-count-text)] font-semibold leading-none text-primary-foreground tabular-nums">
          {count > 99 ? "99+" : count}
        </span>
      ) : null}
    </Toggle>
  );
  return (
    <div
      className={cn(
        "flex h-[var(--tab-h)] min-w-0 items-center rounded-full text-[length:var(--tab-text)] font-medium text-[var(--tab-ink2)] hover:text-[var(--tab-ink)]",
        active &&
          "bg-[color-mix(in_srgb,var(--tab-ink)_var(--tab-fill),transparent)] text-[var(--tab-ink)]",
      )}
    >
      {keys ? (
        <ShortcutTip
          label={label}
          keys={keys}
          className="flex h-full min-w-0 flex-1"
        >
          {select}
        </ShortcutTip>
      ) : (
        select
      )}
      {onClose ? (
        <button
          type="button"
          aria-label={`Close ${label}`}
          onClick={onClose}
          className="mr-1 ml-1 flex size-6 shrink-0 items-center justify-center rounded-full hover:text-foreground"
        >
          <X strokeWidth={1.5} className="size-3.5" />
        </button>
      ) : null}
    </div>
  );
}

/** The cards beside the chat take the keyboard once their tab shows, so their keys work at once: after the frame that
 * shows them, since a hidden panel can't hold focus. */
export function focusCards() {
  requestAnimationFrame(() =>
    requestAnimationFrame(() =>
      document.querySelector<HTMLElement>("[data-approvals]")?.focus(),
    ),
  );
}

/** ⌥1 to ⌥9 by the number's place on the keyboard, since Option and a number types a symbol on a Mac. */
const TAB_KEYS = [
  "Alt+[Digit1]",
  "Alt+[Digit2]",
  "Alt+[Digit3]",
  "Alt+[Digit4]",
  "Alt+[Digit5]",
  "Alt+[Digit6]",
  "Alt+[Digit7]",
  "Alt+[Digit8]",
  "Alt+[Digit9]",
] as const;

/** The Approvals tab's key among the panes' ids: the cards, which are never kept (they open on what waits). */
export const APPROVALS = "approval";
export const PROGRESS = "progress";
const EMPTY_PANES: Panes = { open: [], focus: "" };
const panelKey = (email: string) => `fd-right-panel:${email}`;
/** How long the open panes wait after a change before they are saved, so a scroll or a burst of opens saves once. */
const SAVE_AFTER_MS = 800;

/** A pane's tab: its icon and label. */
export function paneTab(p: Pane): { label: string; icon: ElementType } {
  switch (p.kind) {
    case "side":
      return { label: p.title || "Side chat", icon: MessagesSquare };
    case "file":
      return { label: p.files.title || "File", icon: FileText };
    case "note":
      return { label: noteName(p.path), icon: NotebookText };
    case "recent":
      return { label: "File preview", icon: FileText };
  }
}

/**
 * The person's open panes on a desk, kept until they close them: read from the service, with this
 * browser's copy (the page's reads kept on disk, cleared at sign-out) drawn first; each change is saved a moment later.
 * Until the person changes something the service's read wins, so another browser's panes show here.
 */
function useOpenPanes(deskId: string, empty: Panes) {
  const scope = useDashboardScope();
  const qc = useQueryClient();
  const key = useMemo(
    () => [...scope.key, "front-desk-panes", deskId],
    [scope.key, deskId],
  );
  const saved = useQuery({
    queryKey: key,
    queryFn: async ({ signal }) =>
      parsePanes((await apiService.getFrontDeskPanes(deskId, signal)).panes),
    enabled: scope.enabled && !!deskId,
    // read again on every load, so another browser's changes show; this browser's copy draws until it answers
    staleTime: 0,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    retry: false,
    meta: { persist: true },
  });
  const [local, setLocal] = useState<Panes | null>(null);
  // an empty list (saved while Progress was there) opens on the page's own fallback, like no list at all
  const cached = useMemo(() => parsePanes(saved.data), [saved.data]);
  const read = local ?? cached;
  const panes = read?.open.length ? read : empty;
  const current = useRef(panes);
  current.current = panes;
  const change = (f: (p: Panes) => Panes) => {
    const next = f(current.current);
    if (next === current.current) return;
    current.current = next;
    setLocal(next);
  };
  useEffect(() => {
    if (!local || !deskId) return;
    const t = setTimeout(() => {
      const saving = forSaving(local);
      qc.setQueryData(key, saving);
      apiService.saveFrontDeskPanes(deskId, saving).catch(() => {});
    }, SAVE_AFTER_MS);
    return () => clearTimeout(t);
  }, [local, deskId, key, qc]);
  return [panes, change] as const;
}

/**
 * The right panel's one store: whether it is open, its panes (any number of side chats, files and notes, each its
 * own tab, kept per person and desk until closed) and the one on show. It opens by default where it fits beside the chat (a
 * sheet below that); whether it is open is saved in this browser for each person. The Approvals tab shows while the page's
 * cards are open, so closing and reopening the panel shows them again, read live.
 */
export function useRightPanel(
  enabled: boolean,
  cards: {
    open: boolean;
    close: () => void;
    /** Opens the waiting cards from the newest and gives them the keyboard, as Approvals does. */
    show: () => void;
    /** The cards waiting on the viewer. */
    waiting: number;
    /** Open tasks that need the viewer. */
    needsYou: number;
    /** Whether the layout lists tasks: only then is there a Progress tab. */
    progress: boolean;
    /** The wide viewer (VIEWER_SPLIT): where the panel fits it stays open, with Approvals pinned as its first tab. */
    split: boolean;
  },
  deskId: string,
  sides: SideChats,
) {
  const roomy = useMedia("(min-width: 1100px)");
  const pinned = enabled && cards.split && roomy;
  const [chosen, setChosen] = useState<boolean | null>(null);
  // below the width where it fits the panel is a sheet over the page, opened by hand each time and never kept
  const [sheet, setSheet] = useState(false);
  // with Progress there is always a tab, so nothing else opens by itself; without it File preview does, as before
  const empty = cards.progress ? EMPTY_PANES : NO_PANES;
  const [panes, change] = useOpenPanes(deskId, empty);
  const [fixedTab, setFixedTab] = useState<
    typeof APPROVALS | typeof PROGRESS | null
  >(null);
  const addRecent = useAddRecent();
  /** The latest file opening: what opened it, and whether its pane has yet to take the keyboard for it. A new object
   * each time, so opening the file on show again counts too. */
  const [opened, setOpened] = useState<{
    from: HTMLElement | null;
    pending: boolean;
  }>({ from: null, pending: false });
  const ids = panes.open.map((p) => p.id);
  const fixed = cards.progress ? [PROGRESS] : [];
  const tabs: string[] = pinned
    ? [APPROVALS, ...fixed, ...ids]
    : cards.open && roomy
      ? [...fixed, ...ids, APPROVALS]
      : [...fixed, ...ids];
  const tab =
    fixedTab && tabs.includes(fixedTab)
      ? fixedTab
      : ids.includes(panes.focus)
        ? panes.focus
        : // with no pane on show: Progress, where the layout lists tasks
          cards.progress
          ? PROGRESS
          : (tabs[0] ?? APPROVALS);
  const pane = panes.open.find((p) => p.id === tab) ?? null;
  const open = enabled && (roomy ? pinned || (chosen ?? true) : sheet);
  const setOpen = (o: boolean) => (roomy ? setChosen(o) : setSheet(o));
  // a side chat kept from before reads its messages back
  const chats = panes.open.flatMap((p) => (p.kind === "side" ? [p.chat] : []));
  const chatList = chats.join(" ");
  // and one no longer open (closed, the oldest past the limit, or closed in another browser) is followed no longer
  const shownChats = useRef<string[]>([]);
  useEffect(() => {
    const now = chatList.split(" ").filter(Boolean);
    for (const c of shownChats.current) if (!now.includes(c)) sides.drop(c);
    shownChats.current = now;
    for (const c of now) sides.load(c);
  }, [chatList, sides]);
  // read after the first render, since the server has no localStorage
  const email = useStaff()?.email.toLowerCase().trim() ?? "";
  const loaded = useRef(false);
  useEffect(() => {
    try {
      const v = JSON.parse(localStorage.getItem(panelKey(email)) ?? "null");
      if (typeof v?.open === "boolean") setChosen(v.open);
    } catch {}
    loaded.current = true;
  }, [email]);
  useEffect(() => {
    if (!loaded.current) return;
    try {
      localStorage.setItem(panelKey(email), JSON.stringify({ open: chosen }));
    } catch {}
  }, [email, chosen]);
  // the wide viewer shows the panes once the cards close (Esc, Close, or the last one answered)
  const wasOpen = useRef(cards.open);
  useEffect(() => {
    const closed = wasOpen.current && !cards.open;
    wasOpen.current = cards.open;
    if (closed) setFixedTab((tab) => (tab === APPROVALS ? null : tab));
  }, [cards.open]);
  const show = (p: Pane) => {
    change((ps) => openPane(ps, p));
    setFixedTab(null);
    setOpen(true);
  };
  const showCards = () => {
    setFixedTab(APPROVALS);
    // the cards show in the panel only where it fits; below that they are a dialog, and the panel stays as it was
    if (roomy) setOpen(true);
    focusCards();
  };
  // the wide viewer's Approvals tab opens the cards when none are open, as Approvals does
  const pick = (id: string) => {
    if (id === PROGRESS) {
      setFixedTab(PROGRESS);
      setOpen(true);
    } else if (id !== APPROVALS) {
      change((ps) => focusPane(ps, id));
      setFixedTab(null);
      setOpen(true);
    } else if (pinned && !cards.open) cards.show();
    else showCards();
  };
  const closeTab = (id: string) => {
    if (id === PROGRESS) return;
    if (id === APPROVALS) return cards.close();
    change((ps) => {
      const left = closePane(ps, id);
      return left.open.length ? left : empty;
    });
    // without Progress the last one closed closes the panel; a pinned panel stays open
    if (!cards.progress && panes.open.length === 1 && !cards.open && !pinned)
      setOpen(false);
  };
  // ⌥1 to ⌥9 show the tab in that place (⌥R, the Releases page, is ChatPanel.tsx's, on every Factory page). The
  // physical keys, since Option and a key types a symbol on a Mac; also from the chat field, where nothing gets typed;
  // once per press, so a held key doesn't flicker it. Only the places that hold a tab, so ⌥ and a number past them
  // still types its character.
  useHotkeys(
    [
      ...TAB_KEYS.slice(0, tabs.length).map((hotkey, i) => ({
        hotkey,
        callback: () => pick(tabs[i]),
      })),
    ],
    { enabled, ignoreInputs: false, requireReset: true },
  );
  // the wide viewer doesn't close where it fits
  useSidebarShortcut("Backslash", () => setOpen(!open), enabled && !pinned);
  const sideChats = panes.open.filter(
    (p): p is Extract<Pane, { kind: "side" }> => p.kind === "side",
  );
  return {
    open,
    roomy,
    pinned,
    waiting: cards.waiting,
    needsYou: cards.needsYou,
    pick,
    setOpen,
    panes: panes.open,
    tabs,
    tab,
    pane,
    closeTab,
    showCards,
    /** The side chats open, oldest first. */
    sideChats,
    openNote: (path: string) => show({ id: newPaneId(), kind: "note", path }),
    openRecent: () => show(RECENT),
    /** A new side chat, at the end of the tabs and on show; it returns its chat's id. */
    newSideChat: () => {
      const chat = crypto.randomUUID();
      sides.start(chat);
      show({ id: newPaneId(), kind: "side", chat });
      return chat;
    },
    /** Names a side chat's tab after its first message. */
    nameSideChat: (chat: string, text: string) => {
      const p = sideChats.find((s) => s.chat === chat);
      if (p && !p.title) change((ps) => setTitle(ps, p.id, text));
    },
    saveScroll: (id: string, top: number) =>
      change((ps) => {
        const p = ps.open.find((x) => x.id === id);
        return p && (p.scroll ?? 0) !== Math.round(top)
          ? setScroll(ps, id, top)
          : ps;
      }),
    /** The file on show beside the chat, by its chat line. */
    files: tab !== APPROVALS && pane?.kind === "file" ? pane.files : null,
    opened,
    openFiles: (f: PostedFiles) => {
      setOpened({ from: openerNow(), pending: true });
      show({ id: newPaneId(), kind: "file", files: f });
      // a file Front desk sent has no card file id to open again
      for (const i of f.files)
        if (!i.url)
          addRecent({
            kind: "file",
            id: i.id,
            name: f.title,
            media: i.media,
            at: new Date().toISOString(),
          });
    },
  };
}

/** A reply of the side chat: what it did, folded once it finishes, then what it said, then the copy button (and on a phone the time). */
function SideAnswer({
  text: raw,
  steps,
  running,
  at,
}: {
  text: string;
  steps: Step[];
  running: boolean;
  at?: string;
}) {
  const text = sideReplyText(raw);
  return (
    <div className="space-y-2">
      {steps.length || running ? (
        <TurnTrace running={running} title="Worked">
          <ReplySteps steps={steps} />
        </TurnTrace>
      ) : null}
      {text ? <MessageMarkdown text={text} /> : null}
      {text && at ? <ReplyFooter text={text} at={localTime(at)} /> : null}
    </div>
  );
}

function SideChat({
  store,
  id,
  autoFocus,
  onSend,
}: {
  store: SideChats;
  /** The side chat's id. */
  id: string;
  autoFocus?: boolean;
  /** A message sent, before its reply: its tab takes the first one's words. */
  onSend?: (text: string) => void;
}) {
  const chat = useSideChat(store, id);
  const { draft, setDraft, files, setFiles } = chat;
  const [problem, setProblem] = useState<string | null>(null);
  const view = useRef<HTMLDivElement>(null);
  const stick = useStickToEnd(
    view,
    chat.messages.filter((m) => m.role === "user").length || undefined,
  );
  const tooLong = utf8Bytes(draft) > MAX_TEXT_BYTES;
  const canSend =
    (draft.trim() !== "" || files.length > 0) && !tooLong && !chat.pending;
  const send = () => {
    if (!canSend) return;
    onSend?.(draft.trim() || files.map((f) => f.name).join(", "));
    chat.send(draft.trim());
    setDraft("");
    setProblem(null);
  };
  const addFiles = (chosen: File[]) => {
    if (chosen.length === 0) return;
    const error = fileProblem(files, chosen);
    setProblem(error);
    if (!error) setFiles((old) => [...old, ...chosen]);
  };
  return (
    <FileDrop
      data-side-chat
      onFiles={addFiles}
      className="flex h-full min-h-0 flex-col"
    >
      <div className="relative min-h-0 flex-1">
        <div
          ref={view}
          data-jump-end="side"
          className="h-full space-y-4 overflow-y-auto px-5 py-4 text-[length:var(--fd-text-base)] max-md:px-[var(--phone-gutter)] max-md:text-[length:var(--phone-body)]"
        >
          <p className="text-[length:var(--fd-text-sm)] text-muted-foreground">
            Continues from this chat
          </p>
          {chat.messages.map((m, i) =>
            m.role === "user" ? (
              // biome-ignore lint/suspicious/noArrayIndexKey: the list only grows, and a message has no id
              <div key={i} className="flex justify-end">
                <UserBubble>
                  {m.text ? <MessageMarkdown text={m.text} /> : null}
                  {m.saved?.length ? (
                    <div className="flex flex-wrap gap-2 pt-1">
                      {m.saved.map((f, n) => (
                        <div
                          // biome-ignore lint/suspicious/noArrayIndexKey: a kept message's files never change
                          key={n}
                          className="truncate text-[length:var(--fd-text-sm)] text-muted-foreground"
                        >
                          {f.name}
                        </div>
                      ))}
                    </div>
                  ) : null}
                  {m.files?.length ? (
                    <div className="flex flex-wrap gap-2 pt-1">
                      {m.files.map((f) =>
                        isInlineImage(f.type) ? (
                          <LocalImage
                            key={chosenKey(f)}
                            file={f}
                            className="max-h-48 max-w-full rounded-xl border border-border object-cover"
                          />
                        ) : (
                          <div
                            key={chosenKey(f)}
                            className="truncate text-[length:var(--fd-text-sm)] text-muted-foreground"
                          >
                            {f.name}
                          </div>
                        ),
                      )}
                    </div>
                  ) : null}
                </UserBubble>
              </div>
            ) : (
              <SideAnswer
                // biome-ignore lint/suspicious/noArrayIndexKey: the list only grows, and a message has no id
                key={i}
                text={m.text}
                steps={m.steps ?? []}
                running={false}
                at={m.at}
              />
            ),
          )}
          {/* Thinking until the reply's first step or text, as in the main chat */}
          {chat.reply && (chat.reply.text || chat.reply.steps.length) ? (
            <SideAnswer
              text={chat.reply.text}
              steps={chat.reply.steps}
              running
            />
          ) : chat.pending ? (
            <ThinkingText />
          ) : null}
          {chat.failed ? (
            <p role="alert" className="text-muted-foreground">
              The side chat didn't answer.{" "}
              <button
                type="button"
                onClick={chat.retry}
                className="text-foreground underline"
              >
                Try again
              </button>
            </p>
          ) : null}
        </div>
        <EndPill stick={stick} />
      </div>
      <Composer
        text={draft}
        onText={(text) => {
          setDraft(text);
          setProblem(null);
        }}
        files={files}
        onAddFiles={addFiles}
        onRemoveFile={(i) => {
          setFiles((old) => old.filter((_, n) => n !== i));
          setProblem(null);
        }}
        onReplaceFile={(old, next) =>
          setFiles((fs) => fs.map((f) => (f === old ? next : f)))
        }
        onSubmit={send}
        canSend={canSend}
        autoFocus={autoFocus}
        label="Message the side chat"
        placeholder="Work with Front desk"
        className="md:px-3 max-md:border-t max-md:border-border max-md:pt-3 max-md:pb-[max(0.75rem,env(safe-area-inset-bottom))]"
        status={
          problem ? (
            <span className="text-destructive">{problem}</span>
          ) : tooLong ? (
            <span className="text-destructive">Too long</span>
          ) : null
        }
      />
    </FileDrop>
  );
}

/**
 * The side chat on a phone: a full-height drawer over the main chat. Closing it, by its × or a swipe down, only hides it;
 * the side chat keeps running and its pill above the main chat's input brings it back.
 */
export function PhoneSideChat({
  open,
  onOpenChange,
  title,
  place,
  store,
  chat,
  onSend,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** The side chat's name. */
  title: string;
  /** Where it sits among the side chats, such as "2 of 3". */
  place?: string;
  store: SideChats;
  /** The side chat on show; none while no side chat is open. */
  chat: string | null;
  onSend?: (chat: string, text: string) => void;
}) {
  return (
    <Drawer open={open} onOpenChange={onOpenChange}>
      <DrawerContent className={PHONE_SHEET} initialFocus="content">
        <DrawerHead
          title={title}
          subtitle={place ? `Side chat · ${place}` : "Side chat"}
          close="Close side chat"
          closeClassName="size-[var(--phone-btn-lg)]"
        />
        <div className="min-h-0 flex-1">
          {chat ? (
            <SideChat
              key={chat}
              store={store}
              id={chat}
              onSend={(text) => onSend?.(chat, text)}
            />
          ) : null}
        </div>
      </DrawerContent>
    </Drawer>
  );
}

/** What a phone shows of the panes open beside the chat: the side chats, files and notes. */
export const phonePanes = (panes: Pane[]) =>
  panes.filter(
    (p) => p.kind === "side" || p.kind === "file" || p.kind === "note",
  );

const count = (n: number, one: string) =>
  n === 1 ? `1 ${one}` : `${n} ${one}s`;

/** The pill above a phone's input while side chats or files are open: what is open (a note counts as a file, as it is
 * one); a tap opens the switcher. Its words are its name, so a screen reader hears the counts too. A press
 * keeps the focus where it was, so the input under it does not grow and move the pill away mid-tap. */
export function OpenPanesPill({
  panes,
  onOpen,
}: {
  panes: Pane[];
  onOpen: () => void;
}) {
  const sides = panes.filter((p) => p.kind === "side").length;
  const files = panes.length - sides;
  return (
    <button
      type="button"
      onMouseDown={(e) => e.preventDefault()}
      onClick={onOpen}
      className="pointer-events-auto flex h-9 shrink-0 items-center gap-2 rounded-full bg-muted pr-3 pl-3.5 text-[length:var(--phone-small)] text-foreground"
    >
      <MessagesSquare strokeWidth={1.5} className="size-4" />
      {[sides && count(sides, "side chat"), files && count(files, "file")]
        .filter(Boolean)
        .join(" · ")}
      <ChevronDown strokeWidth={1.5} className="size-4 text-muted-foreground" />
    </button>
  );
}

const PANE_KIND = {
  side: "Side chat",
  file: "File",
  note: "Note",
  recent: "File preview",
} as const;

/** The phone's switcher: every side chat, file and note open beside the chat, one row each with its close; a row opens
 * it (a side chat in its sheet, a file in the viewer, a note as its page). */
export function PhoneSwitcher({
  open,
  onOpenChange,
  panes,
  onPick,
  onClose,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  panes: Pane[];
  onPick: (pane: Pane) => void;
  onClose: (pane: Pane) => void;
}) {
  return (
    <Drawer open={open} onOpenChange={onOpenChange}>
      <DrawerContent initialFocus="content">
        <DrawerHead
          title="Open beside the chat"
          subtitle="Kept until you close them"
          closeClassName="size-[var(--phone-btn-lg)]"
        />
        <ul className="flex min-h-0 flex-col gap-1 overflow-y-auto px-2 pt-2 pb-[max(1rem,env(safe-area-inset-bottom))]">
          {panes.map((p) => {
            const { label, icon: Icon } = paneTab(p);
            return (
              <li key={p.id} className="flex h-16 items-center gap-1">
                <button
                  type="button"
                  onClick={() => onPick(p)}
                  className="flex h-full min-w-0 flex-1 items-center gap-3 rounded-[var(--fd-radius-md)] px-2 text-left active:bg-muted"
                >
                  <span className="flex size-9 shrink-0 items-center justify-center rounded-full bg-muted">
                    <Icon strokeWidth={1.5} className="size-4" />
                  </span>
                  <span className="min-w-0">
                    <span className="block truncate text-[length:var(--phone-body)] text-foreground">
                      {label}
                    </span>
                    <span className="block truncate text-[length:var(--phone-small)] text-muted-foreground">
                      {PANE_KIND[p.kind]}
                    </span>
                  </span>
                </button>
                <button
                  type="button"
                  aria-label={`Close ${label}`}
                  onClick={() => onClose(p)}
                  className="flex size-11 shrink-0 items-center justify-center text-muted-foreground"
                >
                  <X strokeWidth={1.5} className="size-5" />
                </button>
              </li>
            );
          })}
        </ul>
      </DrawerContent>
    </Drawer>
  );
}

/** Where a pane scrolls: a side chat's messages, the panel's body, or the first part inside that scrolls. */
function scroller(body: HTMLElement): HTMLElement {
  const side = body.querySelector<HTMLElement>("[data-jump-end='side']");
  if (side) return side;
  const scrolls = (e: Element) =>
    /auto|scroll/.test(getComputedStyle(e).overflowY) &&
    e.scrollHeight > e.clientHeight;
  if (scrolls(body)) return body;
  // the part inside that scrolls: a file's own view
  for (const e of body.querySelectorAll<HTMLElement>("*"))
    if (scrolls(e)) return e;
  return body;
}

/** The right panel: its tabs, one per open pane, sit in the title bar's row. */
export function RightPanel({
  panel,
  sides,
  approvals,
  progress,
}: {
  panel: ReturnType<typeof useRightPanel>;
  sides: SideChats;
  /** The cards, answered here beside the chat where the panel fits. */
  approvals?: ReactNode;
  progress?: ReactNode;
}) {
  const {
    tabs,
    tab,
    pane,
    panes,
    closeTab,
    setOpen,
    pinned,
    waiting,
    needsYou,
    pick,
  } = panel;
  // a click in a file's frame takes the keyboard to a page with none of the app's keys, so it comes back to the panel
  // and ⌘\, Esc and ⌥ work there too; the cards bring it back to themselves (Approvals.tsx)
  const aside = useRef<HTMLElement>(null);
  const body = useRef<HTMLDivElement>(null);
  useKeysBackFromFrame(aside, "[data-approvals]");
  // a file opened from the chat takes the keyboard too, so Esc closes it at once; one
  // opened by nobody, from a field or from a dialog leaves the keyboard where it is
  const { opened } = panel;
  // once per opening, also when it opens the panel: the panel shown again (⌘\) leaves the keyboard where it is
  useEffect(() => {
    if (!opened.pending) return;
    opened.pending = false;
    if (
      opened.from &&
      !opened.from.closest(
        "input, textarea, [contenteditable='true'], [role='dialog']",
      )
    )
      aside.current?.focus({ preventScroll: true });
  }, [opened]);
  // each pane comes back where it was scrolled, also after a refresh: once its content is tall enough, within a moment.
  // Once per pane on show, and never after the person scrolled it, also when the saved place arrives after the tab
  const restoreTo = pane?.scroll ?? 0;
  const placed = useRef<string | null>(null);
  useEffect(() => {
    if (!body.current || !tab || tab === APPROVALS || placed.current === tab)
      return;
    if (!restoreTo) return;
    const at = body.current;
    let frame = 0;
    const until = performance.now() + 1500;
    const step = () => {
      // the person scrolled while it waited for the content: their place stays
      if (placed.current === tab) return;
      const el = scroller(at);
      if (el.scrollHeight - el.clientHeight >= restoreTo) {
        el.scrollTop = restoreTo;
        placed.current = tab;
        return;
      }
      if (performance.now() < until) frame = requestAnimationFrame(step);
    };
    frame = requestAnimationFrame(step);
    return () => cancelAnimationFrame(frame);
  }, [tab, restoreTo]);
  // another pane on show is placed again when it comes back
  useEffect(() => {
    if (placed.current !== tab) placed.current = null;
  }, [tab]);
  const scrollSave = useRef<ReturnType<typeof setTimeout>>(undefined);
  const label =
    tab === PROGRESS
      ? "Progress"
      : tab === APPROVALS
        ? "Approvals"
        : pane
          ? paneTab(pane).label
          : "";
  // the cards and side chats stay chat-coloured; a file or note is the sheet
  const sheet = pane && pane.kind !== "side";
  return (
    <aside
      ref={aside}
      aria-label={label}
      // a click on the panel gives it the keyboard, so Esc closes the tab on show
      tabIndex={-1}
      className={cn(
        "flex h-full flex-col outline-none",
        tab !== APPROVALS && sheet && "fd-viewer",
      )}
      // Esc closes the pane on show, except while typing or in a menu, where Esc is theirs, or when something took it
      // first or it came from a layer over the panel (portaled, such as a picture's editor); a side chat's box is the side
      // chat itself, so Esc there closes it; the cards close themselves, and File preview's recent files stay
      onKeyDown={(e) => {
        const at = e.target;
        const sideBox =
          pane?.kind === "side" &&
          at instanceof HTMLTextAreaElement &&
          !!at.closest("[data-side-chat]");
        if (
          e.key !== "Escape" ||
          e.defaultPrevented ||
          isComposing(e) ||
          !(at instanceof Node && e.currentTarget.contains(at)) ||
          tab === APPROVALS ||
          !pane ||
          pane.kind === "recent" ||
          (!sideBox &&
            at instanceof HTMLElement &&
            (at.closest(
              "input, textarea, [contenteditable='true'], [role='menu']",
            ) ||
              at.isContentEditable))
        )
          return;
        e.preventDefault();
        if (pane.kind === "file") e.stopPropagation();
        closeTab(pane.id);
        if (pane.kind === "file") {
          // the focus goes back to what opened the file, where it is still on the page
          const { from } = opened;
          if (from?.isConnected && !aside.current?.contains(from)) from.focus();
        } else if (pane.kind === "side") {
          // the side chat continues from the main chat, so the keyboard goes back there where the panel sits beside it;
          // a sheet over the page keeps it, so the next Esc closes the sheet
          // (in a voice call the chat box is hidden, so it stays in the panel then too)
          const box = panel.roomy
            ? document.querySelector<HTMLElement>("[data-chat-input]")
            : null;
          box?.focus({ preventScroll: true });
          if (!box || document.activeElement !== box)
            aside.current?.focus({ preventScroll: true });
        }
      }}
    >
      <div className="flex h-[var(--fd-titlebar)] shrink-0 items-center gap-1 bg-[var(--fd-chrome)] px-2">
        {/* the tabs scroll sideways when there are more than fit; the one on show stays readable */}
        <div className="flex h-full min-w-0 flex-1 items-center gap-1 overflow-x-auto [scrollbar-width:none]">
          {tabs.map((id, i) => {
            const p = panes.find((x) => x.id === id);
            const { label: name, icon } =
              id === PROGRESS
                ? { label: "Progress", icon: ListChecks }
                : p
                  ? paneTab(p)
                  : { label: "Approvals", icon: Inbox };
            return (
              <div
                key={id}
                className={cn(
                  "flex h-full min-w-[72px] max-w-[200px] items-center",
                  id === tab ? "shrink-0" : "shrink",
                )}
              >
                <PanelTab
                  label={name}
                  icon={icon}
                  keys={
                    id === APPROVALS
                      ? ["⌥", "A"]
                      : i < 9
                        ? ["⌥", String(i + 1)]
                        : undefined
                  }
                  active={id === tab}
                  count={
                    id === PROGRESS
                      ? needsYou
                      : pinned && id === APPROVALS
                        ? waiting
                        : undefined
                  }
                  onClick={() => pick(id)}
                  onClose={
                    id === PROGRESS || (pinned && id === APPROVALS)
                      ? undefined
                      : () => closeTab(id)
                  }
                />
              </div>
            );
          })}
        </div>
        <Menu>
          <MenuTrigger render={<IconButton label="New tab" />}>
            <Plus strokeWidth={1.5} />
          </MenuTrigger>
          <MenuContent align="end" className="fd-menu w-[220px]">
            <MenuItem className="fd-menu-row" onSelect={panel.newSideChat}>
              Side chat
            </MenuItem>
            <MenuItem className="fd-menu-row" onSelect={panel.openRecent}>
              File preview
            </MenuItem>
          </MenuContent>
        </Menu>
        {pinned ? null : (
          <ShortcutTip label="Close right panel" keys={["⌘", "\\"]}>
            <IconButton
              label="Close right panel"
              onClick={() => setOpen(false)}
            >
              <PanelRight strokeWidth={1.5} />
            </IconButton>
          </ShortcutTip>
        )}
      </div>
      <div
        ref={body}
        className={cn(
          "min-h-0 flex-1",
          tab === APPROVALS || tab === PROGRESS || pane?.kind === "side"
            ? "flex flex-col"
            : "fd-scroll-edge overflow-y-auto",
        )}
        // where each pane was scrolled is kept with it, a moment after the scroll stops
        onScrollCapture={(e) => {
          if (!pane || !body.current) return;
          if (e.target !== scroller(body.current)) return;
          const top = (e.target as HTMLElement).scrollTop;
          const id = pane.id;
          // the person's own scroll wins over a saved place read later
          placed.current = id;
          clearTimeout(scrollSave.current);
          scrollSave.current = setTimeout(() => panel.saveScroll(id, top), 300);
        }}
      >
        {/* the cards stay mounted while another tab shows, so the card and a reply being written are kept */}
        {approvals ? (
          <div
            hidden={tab !== APPROVALS}
            className="flex min-h-0 flex-1 flex-col"
          >
            {approvals}
          </div>
        ) : null}
        {progress ? (
          <div
            hidden={tab !== PROGRESS}
            className="min-h-0 flex-1 overflow-y-auto bg-[var(--fd-list)]"
          >
            {progress}
          </div>
        ) : null}
        {tab === APPROVALS || !pane ? null : pane.kind === "side" ? (
          // a click on the tab puts the keyboard in its box, as a new chat is opened to be written in
          <SideChat
            key={pane.id}
            store={sides}
            id={pane.chat}
            autoFocus
            onSend={(text) => panel.nameSideChat(pane.chat, text)}
          />
        ) : pane.kind === "note" ? (
          <Suspense fallback={null}>
            <NoteViewer key={pane.id} path={pane.path} />
          </Suspense>
        ) : (
          <FilePreview
            key={pane.id}
            chosen={pane.kind === "file" ? pane.files : null}
            onCloseChosen={() => closeTab(pane.id)}
            onOpenNote={panel.openNote}
            onOpenFiles={panel.roomy ? panel.openFiles : undefined}
          />
        )}
      </div>
    </aside>
  );
}

export function DeskPicker({
  name,
  children,
}: {
  name: string;
  children: ReactNode;
}) {
  return (
    <Menu>
      <MenuTrigger
        render={
          <button
            type="button"
            aria-label={`Choose Front desk, current: ${name}`}
            className="flex min-w-0 items-center gap-1 rounded-[var(--fd-radius-md)] px-2 py-1 text-[length:var(--fd-text-sm)] text-muted-foreground hover:bg-sidebar-accent hover:text-foreground"
          />
        }
      >
        <span className="truncate">{name}</span>
        <ChevronDown strokeWidth={1.5} className="size-4 shrink-0" />
      </MenuTrigger>
      {children}
    </Menu>
  );
}
