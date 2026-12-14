import { WIDE } from "@/lib/phone-media";
import { EmptyLine, ErrorLine } from "@/components/factory/Card";
import { MediaTile, MediaTiles } from "@/components/factory/MediaTile";
import { tileOfChatMedia, tileOfTaskImage } from "@/lib/media-tiles";
import { useMainVoice } from "./useVoiceCall";
import { type CallVisual, isOwnSite, WEB_SEARCH_NOTE } from "./voiceCall";
import { useHotkey } from "@tanstack/react-hotkeys";
import { useLocation, useNavigate, useRouter } from "@tanstack/react-router";
import { DialogClose, DialogContent, DialogTitle } from "@ui-sdk/react/dialog";
import { Dialog } from "@/components/ui/dialog";
import { toast } from "sonner";
import { Toaster } from "@/components/ui/sonner";
import { useNotificationToasts } from "./Notifications";
import { Composer, chosenKey, FileDrop } from "./Composer";
import { ArtifactTile } from "./ReplyMedia";
import { flushSync } from "react-dom";
import { PROGRESS, RightPanel, useRightPanel } from "./DesktopShell";
import { SideChats } from "@/lib/side-chats";
import {
  type InfiniteData,
  useQuery,
  useMutation,
  useMutationState,
  useQueryClient,
  useIsMutating,
} from "@tanstack/react-query";
import {
  Check,
  ChevronsDownUp,
  ChevronsUpDown,
  CornerDownRight,
  Clock,
  FileText,
  Globe,
  LoaderCircle,
  MessageSquareOff,
  Unplug,
  X,
  BrushCleaning,
  Mic,
  WifiOff,
} from "lucide-react";
import {
  type RefObject,
  type Dispatch,
  type ReactNode,
  type SetStateAction,
  createContext,
  memo,
  Suspense,
  useCallback,
  useContext,
  useEffect,
  useId,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import {
  MediaViewerProvider,
  useMediaViewer,
  viewerItems,
} from "@/components/factory/MediaViewer";
import { OpenFiles, type PostedFiles, postedFiles } from "@/lib/posted-files";
import {
  cardLineId,
  CARDS_SENDER,
  type ChatSegment,
  chatSegments,
  foldsToOneLine,
  runKey,
  runOpen,
  runSpan,
  setRunOpen,
} from "@/lib/chat-rows";
import { AGENTS, AgentFace, type AgentKind, Signed, useAgent } from "./Agent";
import { ChatRun } from "./ChatRun";
import { staysStandalone, tidyNotice } from "@/lib/cleanup";
import { useFolder } from "@/lib/folders";
import {
  ReplySteps,
  ToolCallRow,
  TurnTrace,
} from "@/components/factory/ReplySteps";
import { TaskResults } from "@/components/factory/TaskImages";
import {
  type PhoneFilter,
  PhoneChips,
  RoundButton,
} from "@/components/factory/FrontDeskPhone";
import {
  InPageLinks,
  MessageMarkdown,
  ReadViews,
} from "@/components/factory/MessageMarkdown";
import { FactoryViews } from "@/components/factory/FactoryViews";
import {
  Attachment,
  ReplyFooter,
  Shimmer,
  ThinkingText,
  UserBubble,
} from "@/components/factory/ChatBits";
import {
  forgetChatPlace,
  useChatRead,
  useChatScrollPlace,
  useConversationPages,
} from "@/components/factory/ChatPill";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import { Kbd, KbdGroup } from "@/components/ui/kbd";
import {
  Message,
  MessageContent,
  MessageHeader,
} from "@/components/ui/message";
import {
  MessageScroller,
  MessageScrollerContent,
  MessageScrollerItem,
  MessageScrollerProvider,
  MessageScrollerViewport,
  useMessageScroller,
} from "@/components/ui/message-scroller";
import { EndPill, useStickToEnd } from "@/components/factory/StickToEnd";
import { ChatImage } from "@/components/factory/ChatImage";
import { createResizableController } from "@ui-sdk/react/resizable";
import {
  createLegacyLayoutStorage,
  ResizableHandle,
  ResizablePanel,
  ResizablePanelGroup,
} from "@/components/ui/resizable";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetTitle,
} from "@/components/ui/sheet";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import {
  TraceCollapsible,
  TraceCollapsibleContent,
  TraceCollapsibleTrigger,
  TraceDescription,
  TraceLine,
  TraceTitle,
} from "@/components/ui/trace";
import { ApiError, apiService, type FailureKind, failureKind } from "@/lib/api";
import { refreshNewest } from "@/lib/chat-newest";
import { useHiddenDuring } from "@/lib/hidden-during";
import {
  CLEANUP,
  HIDE_READ_DONE,
  optionIn,
  CARD_BOX,
  OWN_TASKS,
  DEFAULT_LAYOUT,
  VIEWER_SPLIT,
} from "@/lib/front-desk-layout";
import { firstSentence } from "@/lib/first-sentence";
import { markTaskRead } from "@/lib/read-tasks";
import {
  useFrontDeskLayout,
  useFrontDeskLayoutSettled,
} from "@/lib/use-front-desk-layout";
import { QueueTray, type TraySending } from "@/components/factory/QueueTray";
import { useDashboardRead } from "@/lib/dashboard-query";
import { useDashboardScope } from "@/lib/dashboard-scope";
import {
  pickDesk,
  resolveDesks,
  useFrontDeskDesks,
  useCurrentDesk,
} from "./DeskSelector";
import { CardDesk, deskLoop, taskLoop } from "./Loops";
import { flashLine, useCardLinkMissed } from "@/lib/report-link";
import {
  type Approval,
  type Desk,
  type FrontDeskViewer,
  type FrontDeskDesks,
  capital,
  deskOwner,
  desksKey,
  isOtherDesk,
  type ChatFile,
  type ChatItem,
  thinking,
  type CardReference,
  askLines,
  approvalsKey,
  type Conversation,
  foldSummary,
  MAX_TEXT_BYTES,
  type Received,
  type Task,
  UNANSWERED_MS,
  conversationKey,
  fileProblem,
  fileUrl,
  formatSize,
  isInlineImage,
  mediaUrl,
  type ChatMedia,
  senderName,
  deskName,
  deskTitle,
  deskPerson,
  listedTasks,
  ownTasks,
  statusKey,
  openTasksKey,
  oneTaskKey,
  doneLeftOut,
  tasksKey,
  typedLength,
  PAGE_SIZE,
  utf8Bytes,
  workedFor,
} from "@/lib/front-desk";
import { NAV_ICON } from "@/lib/nav-icons";
import { useStaff } from "@/lib/staff";
import { noteName } from "@/lib/notes";
import { useConversationStream } from "@/lib/front-desk-stream";
import { useOnline } from "@/lib/online";
import {
  CHAT_DOWN_MS,
  earliest,
  RECONNECT_GRACE_MS,
  RECONNECT_REPORT_MS,
  useFailingSince,
  useLasted,
  useReconnectNotice,
} from "@/lib/reconnect-notice";
import { useMedia } from "@/lib/use-media";
import { lazyPart } from "@/lib/stale-deploy";
import { VoiceStage } from "./VoiceStage";

// a note's editor (CodeMirror) loads when a note opens, not with the page (ios-safari-perf); the call stage stays in the
// page, as a call is live before its stage draws and its End must never wait for a chunk
const NoteViewer = lazyPart(() =>
  import("@/components/factory/NoteViewer").then((m) => ({
    default: m.NoteViewer,
  })),
);
import { doneTasks, finished } from "./TaskFilter";
import { useFlip, useTaskRows } from "./TaskListMotion";
import { TaskRow } from "./TaskRow";
import {
  useAnsweredCards,
  useAnswersSaid,
  useOpenedStepUps,
} from "@/lib/answered-cards";
import { kxFonts } from "@/lib/kpi/fonts";
import {
  CardOptions,
  CardRow,
  useApprovals,
  useHeldIds,
  useApprovalsLoaded,
  useWaitingOnYou,
} from "./Approvals";
import { cn } from "@/lib/utils";
import {
  attachTask,
  type Draft,
  dropReference,
  emptyDraft,
  getDraft,
  replyTo,
  restoreDraft,
  subscribeDraft,
  updateDraft,
} from "@/lib/front-desk-draft";
import { localTime } from "@/lib/time-zone";
import type { OpenCards, PanelContext } from "./panels/context";
import { Tasks } from "./panels/Tasks";
import {
  cardOnceFor,
  hasPanel,
  renderSlot,
  showsDeskSwitch,
} from "./panels/registry";
import { instantly } from "@/lib/keyboard-instant";

/** A message that was sent and has no reply yet; `id` is known once the service accepted it. */
type Sent = {
  text: string;
  at: string;
  id?: string;
  files?: ChatFile[];
  ref?: CardReference;
  /** The task it goes to, whose ask it answers. */
  task?: string;
};

/** The current time, refreshed so elapsed times tick up. */
function useNow(ms: number) {
  const [now, setNow] = useState(() => new Date());
  useEffect(() => {
    const timer = setInterval(() => setNow(new Date()), ms);
    return () => clearInterval(timer);
  }, [ms]);
  return now;
}

export function TaskList({
  tasks,
  onSelect,
  waiting,
  cards,
  onOpenCard,
}: {
  tasks: Task[];
  onSelect: (task: Task) => void;
  /** The tasks with a post waiting on this person, each with that card's name. */
  waiting: ReadonlyMap<string, string>;
  /** Cards: each task a tile with its pictures, files and PRs, and Open card when one waits on this person. */
  cards?: boolean;
  onOpenCard?: (task: Task) => void;
}) {
  const { shown, entered } = useTaskRows(tasks);
  const list = useFlip<HTMLUListElement>();
  const now = useNow(10_000);
  return (
    // a container, so cards go two to a row where the list is wide enough, whatever the window
    <div className="@container">
      <ul
        ref={list}
        className={cn(
          "relative px-2",
          cards
            ? "grid grid-cols-1 gap-2 pb-1 @[560px]:grid-cols-2"
            : "flex flex-col gap-1",
        )}
      >
        {shown.map(({ task: t, leaving }) => (
          <li
            key={t.id}
            data-id={t.id}
            inert={leaving}
            className={
              cards
                ? "flex min-w-0 flex-col rounded-[14px] bg-card pb-2 ring-1 ring-border"
                : undefined
            }
          >
            <TaskRow
              task={t}
              onSelect={onSelect}
              waiting={waiting}
              now={now}
              entering={entered.has(t.id)}
              leaving={leaving}
              clamp={cards}
            />
            {cards ? <TaskResults task={t} /> : null}
            {cards && onOpenCard && waiting.has(t.id) ? (
              <button
                type="button"
                onClick={() => onOpenCard(t)}
                className="fd-press mx-3 mt-1 self-end rounded-full bg-primary px-3 py-1 text-[length:var(--fd-text-xs)] font-medium text-primary-foreground max-md:min-h-[var(--phone-btn)] max-md:text-[length:var(--phone-ui)]"
              >
                Open card
              </button>
            ) : null}
          </li>
        ))}
      </ul>
    </div>
  );
}

export function Unavailable({
  icon: Icon,
  title,
  text,
  onRetry,
  className,
}: {
  icon: typeof Unplug;
  title: string;
  text: string;
  onRetry?: () => void;
  className?: string;
}) {
  return (
    <div
      className={cn(
        "flex flex-col items-center justify-center gap-2 px-6 text-center",
        className,
      )}
    >
      <Icon className="h-6 w-6 text-muted-foreground" aria-hidden="true" />
      <p className="font-medium">{title}</p>
      {onRetry ? (
        <ErrorLine what={text} onRetry={onRetry} className="max-w-sm" />
      ) : (
        <EmptyLine className="max-w-sm">{text}</EmptyLine>
      )}
    </div>
  );
}

const reducedMotion = () =>
  typeof window !== "undefined" &&
  window.matchMedia("(prefers-reduced-motion: reduce)").matches;

/**
 * How much of each reply has been typed, by message id, for the life of the page. A reply that mounts again (its row
 * joining a run, a page loading above it) goes on from where it was instead of typing again from the start, which made
 * several replies look as if they were being written at once.
 */
export const typedSoFar = new Map<string, { text: string; shown: number }>();
const TYPED_KEPT = 200;
/** Where a reply drawn again goes on typing: what it had shown, within what its text then shares with its text now (a
 * reply whose text was replaced meanwhile does not go on in the middle of other words). */
const typedFrom = (id: string, text: string) => {
  const was = typedSoFar.get(id);
  return was && Math.min(was.shown, sharedPrefix(was.text, text));
};

/**
 * The reply text with a short typing effect. A transcript only holds finished blocks, so this is an effect on each
 * new block, not real tokens. Only the reply being written types (`typing`: "new" from its start, "more" only what it
 * adds to the text it had when the page loaded); every other reply shows whole. While it types, the half-written end
 * goes through TanStack Markdown's streaming profile, so an empty heading or list item does not flash.
 */
export function Typed({
  id,
  text,
  typing,
}: {
  id: string;
  text: string;
  typing?: "new" | "more";
}) {
  const animate = !!typing && !reducedMotion();
  const [shown, setShown] = useState(() =>
    animate
      ? Math.min(
          typedFrom(id, text) ?? (typing === "new" ? 0 : text.length),
          text.length,
        )
      : text.length,
  );
  const [base, setBase] = useState(text);
  if (base !== text) {
    // a block that replaces the text rather than extends it types on from what both versions share
    setBase(text);
    if (!animate) setShown(text.length);
    else if (!text.startsWith(base))
      setShown(Math.min(shown, sharedPrefix(base, text)));
  } else if (!animate && shown !== text.length) {
    // a reply that stops being the one written shows whole at once
    setShown(text.length);
  }
  useEffect(() => {
    // only replies that type are kept, the newest few hundred: a reply never typed shows whole anyway; one cut short
    // by a newer reply showed whole, so it counts as typed to the end
    if (!animate) {
      if (typedSoFar.has(id)) typedSoFar.set(id, { text, shown: text.length });
      return;
    }
    typedSoFar.delete(id);
    typedSoFar.set(id, { text, shown });
    if (typedSoFar.size > TYPED_KEPT)
      typedSoFar.delete(typedSoFar.keys().next().value as string);
  }, [id, shown, animate, text]);
  useEffect(() => {
    if (!animate || shown >= text.length) return;
    let at = shown;
    let prev = performance.now();
    let frame = 0;
    const tick = (now: number) => {
      at = typedLength(at, text.length, now - prev);
      prev = now;
      setShown(at);
      if (at < text.length) frame = requestAnimationFrame(tick);
    };
    frame = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(frame);
    // the animation continues from what is shown when the text changes, not on every frame
  }, [text, animate]);
  return (
    <MessageMarkdown
      text={animate ? text.slice(0, shown) : text}
      streaming={animate && shown < text.length}
      className="fd-prose-base"
    />
  );
}

/** How a chat reply types: only the one being written (`writing`, the newest reply) does, from its start when it
 * arrived after the page loaded, otherwise only what it adds, even after its turn ends while it is still typing. */
const typingFor = (
  it: ChatItem,
  writing: string | undefined,
  fresh: boolean,
): "new" | "more" | undefined =>
  it.id !== writing ? undefined : fresh ? "new" : "more";

function sharedPrefix(a: string, b: string) {
  let n = 0;
  while (n < a.length && n < b.length && a[n] === b[n]) n++;
  return n;
}

function Thinking() {
  return (
    <Message>
      <MessageContent>
        <ThinkingText className="text-sm max-md:text-[length:var(--phone-body)]" />
      </MessageContent>
    </Message>
  );
}

/** One received message as a folded row; opening it shows the message itself. */
function ReceivedRow({ r }: { r: Received }) {
  const lead =
    r.kind === "message"
      ? "Received message from"
      : r.kind === "scheduled"
        ? "Started by"
        : "Received";
  return (
    <TraceCollapsible className="px-3 py-2">
      <TraceCollapsibleTrigger>
        <TraceLine>
          <TraceTitle>
            {lead} <span className="ml-1 text-foreground">{r.name}</span>
          </TraceTitle>
        </TraceLine>
      </TraceCollapsibleTrigger>
      <TraceCollapsibleContent className="ml-0 border-l-0 pl-0">
        <MessageMarkdown
          text={r.text}
          className="[--tw-prose-body:var(--foreground)]"
        />
      </TraceCollapsibleContent>
    </TraceCollapsible>
  );
}

/**
 * A turn that began with messages from other sessions, folded like the Claude desktop app: one summary line, then a
 * box of rows (each message, each step), and a message shows its text only when its own row is opened.
 */
function FoldedTurn({
  item,
  at,
  aside,
}: {
  item: ChatItem;
  at?: string;
  aside?: ReactNode;
}) {
  const steps = item.steps ?? [];
  const [agent] = useAgent(useStaff()?.email);
  return (
    <TurnTrace
      running={!!item.running}
      title={
        <Signed kind={agent}>
          {AGENTS[agent].name} · {foldSummary(item.received ?? [])}
        </Signed>
      }
      runningTitle={
        <Signed kind={agent} state="working">
          {AGENTS[agent].name} · Working…
        </Signed>
      }
      at={aside ? undefined : at}
      aside={aside}
    >
      <div className="flex flex-col divide-y divide-border overflow-hidden rounded-xl border border-border bg-card/40">
        {(item.received ?? []).map((r) => (
          <ReceivedRow key={r.id} r={r} />
        ))}
        {steps.map((s, i) => (
          // biome-ignore lint/suspicious/noArrayIndexKey: steps of one immutable turn
          <div key={i} className="flex flex-col divide-y divide-border">
            {s.text ? (
              <div className="px-3 py-2">
                <MessageMarkdown
                  text={s.text}
                  className="[--tw-prose-body:var(--muted-foreground)]"
                />
              </div>
            ) : null}
            {(s.tool_calls ?? []).map((c) => (
              <div key={c.id} className="px-3 py-2">
                <ToolCallRow call={c} />
              </div>
            ))}
          </div>
        ))}
      </div>
    </TurnTrace>
  );
}

/** A reply's own line (who, how long it worked, when) and its copy row: on a computer they stay out of the way until
 * the reply is pointed at or focused, or its steps are open (globals.css, .fd-reply-meta); on a phone they show. */
function ReplyMeta({
  quiet,
  focusable = false,
  children,
}: {
  quiet: boolean;
  /** Holds nothing focusable itself: a Tab stop of its own, so the keyboard can bring it into view. */
  focusable?: boolean;
  children: ReactNode;
}) {
  // the line hides only on a wide screen that can hover (globals.css); elsewhere it is in view, so no Tab stop
  const wide = useMedia(WIDE);
  const hover = useMedia("(hover: hover)");
  const hides = wide && hover;
  return (
    <div
      className={quiet ? "fd-reply-meta" : undefined}
      tabIndex={quiet && focusable && hides ? 0 : undefined}
    >
      {children}
    </div>
  );
}

/** Front desk's turn: a quiet "Worked for" row, steps and grouped tool calls on expand, then the reply. */
function Reply({
  item,
  typing,
  below,
  foldSentence,
}: {
  item: ChatItem;
  /** Whether this is the reply being written, and from where it types (Typed). */
  typing?: "new" | "more";
  /** What shows just before the reply's words, such as how a finished task got there; folded away with the reply. */
  /** What shows under the whole reply and stays in view when it folds to one sentence, such as the tasks it started. */
  below?: ReactNode;
  foldSentence?: boolean;
}) {
  const steps = item.steps ?? [];
  const at = localTime(item.at);
  const [agent] = useAgent(useStaff()?.email);
  const name = AGENTS[agent].name;
  const [expanded, setExpanded] = useState(false);
  const sentence = foldSentence ? firstSentence(item.text) : "";
  const Icon = expanded ? ChevronsDownUp : ChevronsUpDown;
  const body = (
    <>
      {item.received?.length ? (
        <FoldedTurn item={item} at={sentence ? undefined : at} />
      ) : item.worked_ms != null || steps.length || item.running ? (
        <ReplyMeta quiet={!item.running}>
          <TurnTrace
            running={!!item.running}
            title={
              <Signed kind={agent}>
                {item.worked_ms != null
                  ? `${name} · worked for ${workedFor(item.worked_ms)}`
                  : name}
              </Signed>
            }
            runningTitle={
              <Signed kind={agent} state="working">
                {name} · Working…
              </Signed>
            }
            at={sentence ? undefined : at}
            rule
          >
            <ReplySteps steps={steps} />
          </TurnTrace>
        </ReplyMeta>
      ) : sentence ? null : (
        <ReplyMeta quiet>
          <MessageHeader>
            <Signed kind={agent}>
              {name} · {at}
            </Signed>
          </MessageHeader>
        </ReplyMeta>
      )}
      {item.text ? (
        <ReadViews value={item.running ? [] : (item.views ?? [])}>
          <Typed id={item.id} text={item.text} typing={typing} />
        </ReadViews>
      ) : null}
      {item.running ? null : <FactoryViews views={item.views} />}
      {item.media?.length ? (
        <div className="mt-3 flex flex-col gap-4">
          {sentCalls(item.media).map((files) => (
            <SentCall key={files[0].id} files={files} />
          ))}
        </div>
      ) : null}
      {item.text && !item.running ? (
        <ReplyMeta quiet>
          <ReplyFooter text={item.text} at={at} />
        </ReplyMeta>
      ) : null}
    </>
  );
  return (
    <Message className="fd-reply">
      <MessageContent className="max-md:text-[length:var(--phone-body)]">
        {sentence ? (
          <Collapsible
            open={expanded}
            onOpenChange={setExpanded}
            className="contents"
          >
            <CollapsibleTrigger
              data-fold-row
              title={
                expanded ? "Fold to one sentence" : "Show the whole message"
              }
              className="flex min-h-6 min-w-0 items-center gap-1.5 rounded-md text-left outline-hidden focus-visible:ring-2 focus-visible:ring-ring/50"
            >
              {/* folded, only the face says who wrote the sentence, so it keeps its name for screen readers */}
              <AgentFace
                kind={agent}
                state={item.running ? "working" : "idle"}
                size={16}
                still
                decorative={expanded}
              />
              <span dir="auto" className="min-w-0 flex-1 truncate">
                {expanded ? `${name} · ${at}` : sentence}
              </span>
              <Icon
                aria-hidden="true"
                className="size-3.5 shrink-0 text-muted-foreground"
              />
            </CollapsibleTrigger>
            <CollapsibleContent keepMounted className="data-open:contents">
              {body}
            </CollapsibleContent>
          </Collapsible>
        ) : (
          body
        )}
        {below}
      </MessageContent>
    </Message>
  );
}

/** The desk's sent and linked files, followed by the first ordinary link. */
export function CallVisualView({ visual }: { visual: CallVisual }) {
  // a link off our own sites is from the open web: say how the desk searches and what leaves the factory when it does
  const web = visual.link !== undefined && !isOwnSite(visual.link.host);
  const note = useId();
  return (
    <div className="flex flex-col gap-3">
      <p className="text-xs text-muted-foreground">
        {web ? "Web link from your Front desk" : "Shown by your Front desk"}
      </p>
      {sentCalls(visual.media).map((files) => (
        <SentCall key={files[0].id} files={files} />
      ))}
      {visual.linked.length ? (
        <div className="flex flex-wrap items-start gap-4">
          {visual.linked.map(({ id, label }) => (
            <ArtifactTile
              key={id}
              id={id}
              bare
              link={<a href={`/factory/artifacts?a=${id}`}>{label}</a>}
            />
          ))}
        </div>
      ) : null}
      <FactoryViews views={visual.views} />
      {visual.link ? (
        <a
          href={visual.link.url}
          target="_blank"
          rel="noreferrer"
          aria-describedby={web ? note : undefined}
          className="flex min-w-0 items-center gap-2 text-sm hover:underline"
        >
          <Globe
            className="h-4 w-4 shrink-0 text-muted-foreground"
            aria-hidden="true"
          />
          <span className="min-w-0 truncate font-medium">
            {visual.link.label}
          </span>
          <span className="shrink-0 text-muted-foreground">
            {visual.link.host}
          </span>
        </a>
      ) : null}
      {web ? (
        <p id={note} className="text-xs text-muted-foreground">
          {WEB_SEARCH_NOTE}
        </p>
      ) : null}
    </div>
  );
}

/** The files of one SendUserFile call, in the order sent; the caption belongs to the call, not to a file. */
function sentCalls(media: ChatMedia[]) {
  const calls = new Map<string, ChatMedia[]>();
  for (const m of media) calls.set(m.id, [...(calls.get(m.id) ?? []), m]);
  return [...calls.values()];
}

/** One file shows its caption under it; several show the caption once, above them. */
function SentCall({ files }: { files: ChatMedia[] }) {
  if (files.length === 1)
    return <SentFile url={mediaUrl(files[0])} media={files[0]} />;
  const caption = files.find((m) => m.caption)?.caption;
  return (
    <div className="flex flex-col gap-2">
      {caption ? (
        <span className="max-w-sm text-sm text-muted-foreground">
          {caption}
        </span>
      ) : null}
      <div className="flex flex-wrap items-start gap-4">
        {files.map((m) => (
          <SentFile
            key={mediaUrl(m)}
            url={mediaUrl(m)}
            media={{ ...m, caption: undefined }}
          />
        ))}
      </div>
    </div>
  );
}

/** A file Front desk sent, where it sent it: an image as itself; a recording, page, PDF or text as a tile that opens it in
 * the viewer; only a file of a kind no viewer shows downloads. */
function SentFile({ url, media }: { url: string; media: ChatMedia }) {
  const view = useMediaViewer();
  const [broken, setBroken] = useState(false);
  const caption = media.caption ? (
    <span className="max-w-sm text-sm text-muted-foreground">
      {media.caption}
    </span>
  ) : null;
  if (isInlineImage(media.type) && !broken)
    return (
      <figure className="flex max-w-full flex-col items-start gap-1.5">
        <button
          type="button"
          onClick={() => view([{ url, name: media.name, kind: "image" }], 0)}
          title={media.name}
        >
          <ChatImage
            src={url}
            alt={media.caption ?? media.name}
            onError={() => setBroken(true)}
            className="max-h-36 max-w-full sm:max-h-56 rounded-xl border border-border object-contain"
          />
        </button>
        {caption}
      </figure>
    );
  // a recording or any other file the viewer shows is a tile, as in a report; a click opens it there
  const tile = tileOfChatMedia(media);
  if (tile && tile.kind !== "image")
    return (
      <figure className="flex w-full max-w-full flex-col items-start gap-1.5">
        <MediaTile
          media={tile}
          onOpen={() =>
            view(
              [
                {
                  url: tile.url,
                  name: tile.name,
                  kind: tile.kind,
                  facts: tile.facts,
                },
              ],
              0,
            )
          }
        />
        {caption}
      </figure>
    );
  return (
    <figure className="flex max-w-full flex-col items-start gap-1.5">
      <a
        href={url}
        download={media.name}
        className="flex max-w-full items-center gap-2 rounded-xl border border-border bg-card px-3 py-2 text-sm hover:bg-accent"
      >
        <FileText
          className="h-4 w-4 shrink-0 text-muted-foreground"
          aria-hidden="true"
        />
        <span className="min-w-0 truncate">{media.name}</span>
        <span className="shrink-0 text-xs text-muted-foreground">
          {formatSize(media.size)}
        </span>
      </a>
      {caption}
    </figure>
  );
}

function ReferenceChip({
  title,
  removeLabel = "Remove card reference",
  onRemove,
}: {
  title: string;
  removeLabel?: string;
  onRemove?: () => void;
}) {
  return (
    <Badge variant="outline" className="max-w-full gap-1.5 font-normal">
      <CornerDownRight className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
      <span className="min-w-0 truncate" title={title}>
        {title}
      </span>
      {onRemove ? (
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className="h-5 w-5 shrink-0"
          aria-label={removeLabel}
          onClick={onRemove}
        >
          <X className="h-3 w-3" aria-hidden="true" />
        </Button>
      ) : null}
    </Badge>
  );
}

function Ask({
  item,
  sending,
}: {
  item: ChatItem;
  sending?: boolean;
  /** For an admin viewing a teammate's desk: the owner whose message Front desk hasn't marked handled yet. */
}) {
  // only the viewer's own messages go quiet: on another person's desk the name says who wrote it
  const me = useStaff()?.email;
  const mine = !!me && senderName(item.sender) === senderName(me);
  return (
    // on a computer the name and time show on hover or focus, as a reply's do (ReplyMeta); "Sending" stays in view
    <Message align="end" className="fd-reply">
      <MessageContent>
        <ReplyMeta quiet={!sending && mine} focusable>
          <MessageHeader className="md:flex md:items-center md:justify-end md:gap-1.5 md:text-[length:var(--fd-text-sm)]">
            <Clock
              strokeWidth={1.5}
              className="hidden size-3.5 md:block"
              aria-hidden="true"
            />
            {sending ? "Sending" : senderName(item.sender)} ·{" "}
            {localTime(item.at)}
          </MessageHeader>
        </ReplyMeta>
        {item.text || item.ref || item.spoken ? (
          <UserBubble>
            {item.spoken ? (
              // said in a voice call: a speech transcript, which never approves anything (task voice-desk)
              <span className="mb-1 flex items-center gap-1 text-[length:var(--fd-text-sm)] text-muted-foreground">
                <Mic
                  strokeWidth={1.5}
                  className="size-3.5"
                  aria-hidden="true"
                />
                Spoken
              </span>
            ) : null}
            {item.ref ? (
              <div className="mb-2">
                <ReferenceChip title={item.ref.title} />
              </div>
            ) : null}
            {item.text ? <MessageMarkdown text={item.text} /> : null}
          </UserBubble>
        ) : null}
        {item.files?.length ? (
          <div className="flex flex-wrap items-end justify-end gap-2">
            {item.files.map((f, i) => (
              <Attachment
                key={fileUrl(item.id, i)}
                id={item.id}
                position={i}
                file={f}
              />
            ))}
          </div>
        ) : null}
      </MessageContent>
    </Message>
  );
}

/** Whether a card's options show only in the card: its chat line keeps the title, the link and the time. */
export const CardOnce = createContext(false);

/** The service's own line about a card or a waiting worker ("card posted · task · title · link"): one quiet line with
 * the card's title as its link, instead of a bubble that reads like the user’s own words. */
function CardEvent({
  item,
  openApproval,
}: {
  item: ChatItem;
  openApproval?: (id: string) => void;
}) {
  const posted = postedFiles(item.id, item.text, item.at);
  return posted ? (
    <FilesRow posted={posted} />
  ) : (
    <CardLine item={item} openApproval={openApproval} />
  );
}

/** Opens one of a post's files: in File preview beside the chat, the clicked file first; else the viewer, at that file
 * with the others to page through (computer and phone; the viewer plays recordings). */
function useOpenPosted() {
  const files = useContext(OpenFiles);
  const view = useMediaViewer();
  return (posted: PostedFiles, i: number) => {
    if (files) {
      const picked = posted.files[i];
      // its own key per file, so File preview opens it from the top
      return files.open({
        ...posted,
        key: `${posted.key}#${i}`,
        files: [picked, ...posted.files.filter((f) => f !== picked)],
      });
    }
    view(viewerItems(posted.files), i);
  };
}

/** A post's files as tiles: a picture's thumbnail, a video's still and length, a voice
 * clip's sound and length, another file's first page. */
function PostTiles({ posted }: { posted: PostedFiles }) {
  const open = useOpenPosted();
  // the post File preview shows beside the chat is marked, as its row was
  const shown =
    useContext(OpenFiles)?.shown?.replace(/#\d+$/, "") === posted.key;
  return (
    <div
      aria-current={shown ? "true" : undefined}
      className="-m-1 flex flex-col gap-3 rounded-[var(--fd-r-14)] p-1 aria-[current=true]:ring-1 aria-[current=true]:ring-primary"
    >
      <MediaTiles
        items={posted.files.map(tileOfTaskImage)}
        onOpen={(at) => open(posted, at)}
      />
    </div>
  );
}

/** A report in the chat: its words, then its files as tiles. */
function FilesRow({ posted }: { posted: PostedFiles }) {
  return (
    <Message>
      <MessageContent className="max-md:text-[length:var(--phone-body)]">
        <div dir="auto" className="font-medium">
          {posted.title}
        </div>
        {posted.body && posted.body !== posted.title ? (
          <MessageMarkdown text={posted.body} />
        ) : null}
        {posted.files.length ? <PostTiles posted={posted} /> : null}
      </MessageContent>
    </Message>
  );
}

function CardLine({
  item,
  openApproval,
}: {
  item: ChatItem;
  openApproval?: (id: string) => void;
}) {
  // the card opens in the page, as a link in a reply does; a modified click keeps the browser's own behaviour
  const open = useContext(InPageLinks);
  const [what = "", , firstTitle = "", ...rest] = item.text.split(" · ");
  const link = rest.at(-1)?.match(/[?&]card=([\d.]+)$/);
  const detail = (link ? rest.slice(0, -1) : rest).join(" · ");
  // the service's line for a card closed by the person's words ends "… · in chat: “<words>” · <link>" (card-rule step 2);
  // the service writes the words with no " · " in them, so the last such field is the answer and a title holding " · " or
  // the marker itself stays whole
  const answered =
    what === "card answered" && link
      ? item.text.match(
          /^[^·]* · [^·]* · (.*) · in chat: (“(?:(?! · ).)*”) · \S+$/s,
        )
      : null;
  const chatAnswer = answered?.[2];
  const title = answered ? answered[1] : firstTitle;
  // an exe.dev step-up card is answered on exe.dev, so its line always carries the chat row, whose status outlives the card
  const steppedUp = useOpenedStepUps();
  // a card still open keeps its buttons on its line
  const card = useApprovals().find((a) => a.id === link?.[1]);
  const once = useContext(CardOnce);
  return (
    <Message>
      <MessageContent className="max-md:text-[length:var(--phone-body)]">
        <p className="flex min-w-0 items-baseline gap-1.5 text-sm text-muted-foreground">
          <span className="shrink-0">
            {what.charAt(0).toUpperCase() + what.slice(1)}
          </span>
          {link && openApproval ? (
            <button
              type="button"
              aria-label={`Open in Approvals: ${title}`}
              onClick={() => openApproval(link[1])}
              className="min-w-0 truncate text-foreground hover:underline"
            >
              {title}
            </button>
          ) : link && !openApproval ? (
            <a
              href={`/factory?card=${link[1]}`}
              onClick={(e) => {
                if (!open || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey)
                  return;
                e.preventDefault();
                open(e.currentTarget.getAttribute("href") ?? "");
              }}
              className="min-w-0 truncate text-foreground hover:underline"
            >
              {title}
            </a>
          ) : (
            <span className="min-w-0 truncate text-foreground">{title}</span>
          )}
          {detail && !chatAnswer ? (
            <span className="min-w-0 truncate">{detail}</span>
          ) : null}
          <span className="ml-auto shrink-0 pl-2">{localTime(item.at)}</span>
        </p>
        {chatAnswer ? (
          <p className="mt-1 flex items-baseline gap-1.5 text-sm text-muted-foreground">
            <Check
              className="size-3.5 shrink-0 translate-y-0.5 text-emerald-500"
              aria-hidden="true"
            />
            <span>
              Answered in chat:{" "}
              <span className="whitespace-pre-wrap text-foreground">
                {chatAnswer}
              </span>
            </span>
          </p>
        ) : null}
        {once ||
        openApproval ||
        card?.step_up ||
        (link && steppedUp.has(link[1])) ? (
          // the card's posted line keeps one row of answers (inline-approvals); More… opens the card where it lives:
          // the Approvals panel with Cards in Approvals on, else the card window
          link && what === "card posted" ? (
            <CardRow
              id={link[1]}
              card={card}
              onOpen={() => {
                if (openApproval) return openApproval(link[1]);
                const href = `/factory?card=${link[1]}`;
                if (open) open(href);
                else window.location.assign(href);
              }}
            />
          ) : null
        ) : card ? (
          <CardOptions approval={card} />
        ) : null}
      </MessageContent>
    </Message>
  );
}

/** The way to older messages: a press reads one page. */
function useOlder(
  conv: {
    hasNextPage: boolean;
    isFetchingNextPage: boolean;
    isFetchNextPageError: boolean;
    fetchNextPage: () => Promise<{ isFetchNextPageError: boolean }>;
    data?: { pages: { items: ChatItem[] }[] };
  },
  /** With some filters off: which lines they show, and which filters are on (a new choice starts a new search). */
  filter?: { match: (it: ChatItem) => boolean; key: string },
) {
  const {
    hasNextPage,
    isFetchingNextPage,
    isFetchNextPageError,
    fetchNextPage,
    data,
  } = conv;
  // With some filters off, the first view and each press read on until the pages they read bring a page of matching
  // lines, or the chat ends. A search counts only the pages read since it began (from), so new
  // lines on the newest page never end it; it makes at most OLDER_PAGES reads, and a failed read ends it until the next
  // press.
  const search = useRef({ from: 0, reads: OLDER_PAGES });
  const key = filter?.key;
  useEffect(() => {
    if (key !== undefined) search.current = { from: 0, reads: OLDER_PAGES };
  }, [key]);
  const read = useCallback(
    () =>
      void fetchNextPage().then((r) => {
        if (!r.isFetchNextPageError) return;
        search.current.reads = 0;
        toast.error("Older messages can't be loaded right now.");
      }),
    [fetchNextPage],
  );
  const pages = data?.pages ?? [];
  const found = filter
    ? pages
        .slice(search.current.from)
        .reduce(
          (n, p) =>
            n + p.items.filter((it) => !it.queued && filter.match(it)).length,
          0,
        )
    : 0;
  const searching = !!filter && !!data;
  useEffect(() => {
    const s = search.current;
    if (
      !searching ||
      found >= PAGE_SIZE ||
      s.reads <= 0 ||
      !hasNextPage ||
      isFetchingNextPage ||
      isFetchNextPageError
    )
      return;
    s.reads--;
    read();
    // key: a new filter choice starts its search at once, with the budget the reset above gave it
  }, [
    key,
    searching,
    found,
    hasNextPage,
    isFetchingNextPage,
    isFetchNextPageError,
    read,
  ]);
  return {
    loading: isFetchingNextPage,
    more: () => {
      // this press's own read is the first of its OLDER_PAGES
      search.current = { from: pages.length, reads: OLDER_PAGES - 1 };
      read();
    },
    // every match is loaded: what is older holds only what the filters leave out
    end: searching && !hasNextPage && !isFetchingNextPage,
  };
}

/** The most pages one press reads while it looks for matching lines. */
const OLDER_PAGES = 10;

/**
 * Older messages load as the reader nears the top, the infinite-list pattern of TanStack Query: once the reader has
 * scrolled (the chat opens at its end), the Load older row reads the next page whenever it comes within a screen of the
 * view, and again after each page while it is still that close. The row stays as a button for keys, a failed read and
 * a filtered chat.
 * Returns the ref for the row.
 */
function useLoadNearTop(
  viewport: RefObject<HTMLElement | null>,
  load: () => void,
  can: boolean,
) {
  const [row, setRow] = useState<HTMLElement | null>(null);
  const [near, setNear] = useState(false);
  const [moved, setMoved] = useState(false);
  const loadRef = useRef(load);
  loadRef.current = load;
  useEffect(() => {
    if (moved) return;
    // on the document, so a chat drawn later (after "Front desk is unavailable") still counts
    const go = (e: Event) => {
      if (e.target instanceof Node && viewport.current?.contains(e.target))
        setMoved(true);
    };
    const input = ["wheel", "touchmove", "keydown", "pointerdown"] as const;
    for (const e of input)
      document.addEventListener(e, go, { passive: true, capture: true });
    return () => {
      for (const e of input)
        document.removeEventListener(e, go, { capture: true });
    };
  }, [viewport, moved]);
  useEffect(() => {
    const v = viewport.current;
    if (!v || !row || typeof IntersectionObserver === "undefined") return;
    const io = new IntersectionObserver(
      (entries) => setNear(entries.some((e) => e.isIntersecting)),
      { root: v, rootMargin: "100% 0px 0px 0px" },
    );
    io.observe(row);
    return () => {
      io.disconnect();
      setNear(false);
    };
  }, [viewport, row]);
  useEffect(() => {
    if (near && moved && can) loadRef.current();
  }, [near, moved, can]);
  return setRow;
}

const SENDING_WAIT = "Wait for the current message to finish sending";

// Every message from this page goes out here, typed or pressed.
function useSendMessage(
  deskId: string | undefined,
  onSent: Dispatch<SetStateAction<Sent | null>>,
  onFail: (error: Error, failed: SendingMessage) => void,
  onDone?: () => void,
) {
  const scope = useDashboardScope();
  const qc = useQueryClient();
  return useMutation({
    mutationKey: sendKey(deskId),
    // a message sent offline waits for the browser to be online, then goes in the order sent: one scope per desk runs
    // its sends one at a time (each goes once; a send that fails returns to the draft)
    networkMode: "online",
    scope: { id: sendKey(deskId).join(":") },
    mutationFn: (m: SendingMessage) =>
      apiService.sendFrontDeskMessage(
        m.text,
        m.files,
        deskId,
        m.ref ?? undefined,
        m.queued,
        m.task?.id,
      ),
    onSuccess: ({ id }, m) => {
      if (!m.held) onDone?.();
      void qc.invalidateQueries({
        queryKey: [...scope.key, ...approvalsKey],
      });
      const key = [...scope.key, ...conversationKey, deskId];
      // a message for the tray (or one sent offline, shown in the tray until now) takes its place by the service's id at
      // once, without waiting for the read; the message sent before it keeps waiting for its reply
      if (m.inTray || m.held)
        qc.setQueriesData<InfiniteData<Conversation, number>>(
          { queryKey: key },
          (d) =>
            !d?.pages[0] ||
            d.pages.some((p) => p.items.some((it) => it.id === id))
              ? d
              : {
                  ...d,
                  pages: [
                    {
                      ...d.pages[0],
                      items: [
                        {
                          id,
                          at: m.at ?? new Date().toISOString(),
                          sender: "",
                          role: "user",
                          text: m.text,
                          files: m.files.map(({ name, size, type }) => ({
                            name,
                            size,
                            type,
                          })),
                          ref: m.ref ?? undefined,
                          task: m.task?.id,
                          queued: m.queued,
                        },
                        ...d.pages[0].items,
                      ],
                    },
                    ...d.pages.slice(1),
                  ],
                },
        );
      // the id goes to the message this send showed, not to one sent since (the user’s Cleanup can send beside the box)
      else
        onSent((s) =>
          s && (m.at ? s.at === m.at : s.text === m.text) ? { ...s, id } : s,
        );
      void refreshNewest(qc, key);
    },
    onError: onFail,
  });
}

/** The Cleanup button sends a request as the signed-in person; the desk performs the cleanup. */
export const CLEANUP_PROMPT =
  "Clean up my desk: merge threads that belong together and their duplicate messages, mark finished threads done, and leave in each thread only the final message I need to see, so I can decide everywhere quickly. Then give each done thread that has no impact points yet its points.";

/** The same ask from someone else (an admin on another person's desk), which names whose desk it is. */
export const cleanupPromptFor = (who: string) =>
  `Clean up this desk for ${who}: merge threads that belong together and their duplicate messages, mark finished threads done, and leave in each thread only the final message ${who} needs to see, so ${who} can decide everywhere quickly. Then give each done thread that has no impact points yet its points.`;

/** Sends the Cleanup ask to the desk as the viewer's own message, leaving whatever is typed in the box as it is; a failed send says so. */
function useCleanupSend(
  desk: Desk,
  viewer: FrontDeskViewer,
  deskId: string | undefined,
  onSent: Dispatch<SetStateAction<Sent | null>>,
) {
  const other = isOtherDesk(desk, viewer);
  const prompt = other
    ? cleanupPromptFor(capital(deskPerson(desk)))
    : CLEANUP_PROMPT;
  const send = useSendMessage(deskId, onSent, (error, failed) => {
    onSent((s) => (s?.at === failed.at ? null : s));
    toast.error(`Cleanup wasn't sent: ${error.message}`);
  });
  // each press stops dictation in the box (MainComposer's stopDictation), so speech never sends the draft after it
  const [presses, setPresses] = useState(0);
  // one send at a time: Cleanup waits while any message to this desk is on its way, and the box waits for Cleanup
  const sending =
    useIsMutating({ mutationKey: sendKey(deskId) }) > 0 || send.isPending;
  return {
    prompt,
    label: other
      ? `Cleanup as ${capital(senderName(viewer.login))}`
      : "Cleanup",
    presses,
    pending: sending,
    ownPending: send.isPending,
    send: () => {
      if (sending) return;
      setPresses((n) => n + 1);
      const at = new Date().toISOString();
      onSent(() => ({ text: prompt, at, files: [] }));
      send.mutate({ text: prompt, files: [], ref: null, at });
    },
  };
}

type SendingMessage = {
  text: string;
  files: File[];
  ref: CardReference | null;
  /** ⌘↵: held until Front desk's current turn ends (the service sends it at once when Front desk is idle). */
  queued?: boolean;
  /** Queued while Front desk is busy: it shows in the tray at once, not in the chat. */
  inTray?: boolean;
  /** Sent while offline: it waits in the tray and goes once the browser is online (useSendMessage). */
  held?: boolean;
  at?: string;
  task?: Draft["task"];
};

const sendKey = (deskId?: string) => ["front-desk-send", deskId ?? ""];

/** The queued messages and those sent offline still on their way to the service, shown in the tray until it answers
 * with their ids. */
function useTraySending(deskId?: string): TraySending[] {
  return useMutationState({
    filters: { mutationKey: sendKey(deskId), status: "pending" },
    select: (m) => m.state.variables as SendingMessage | undefined,
  }).flatMap((m) =>
    m?.inTray || m?.held
      ? [
          {
            text: m.text || m.files.map((f) => f.name).join(", "),
            at: m.at ?? "",
            held: m.held,
          },
        ]
      : [],
  );
}

function addDraftFiles(id: string, chosen: File[]) {
  if (chosen.length === 0) return;
  updateDraft(id, (d) => {
    const error = d.pending ? SENDING_WAIT : fileProblem(d.files, chosen);
    if (error) return { ...d, error };
    chosen.forEach(chosenKey);
    return { ...d, files: [...d.files, ...chosen], error: null };
  });
}

// The draft stays editable through an outage; sending waits until Front desk is reachable, since a message sent while
// the chat can't load can't be confirmed there.
/** What the main chat box says before anything is typed: on a computer, the person's own desk asks its agent; a phone
 * keeps "Message Front desk"; a task, a loop's desk and another person's desk say whose they are. */
function composerPlaceholder({
  task,
  phone,
  viewer,
  desk,
  agent,
}: {
  task?: string;
  phone: boolean;
  viewer: FrontDeskViewer;
  desk: Desk;
  agent: string;
}) {
  return task
    ? `Message about ${task}…`
    : phone
      ? "Message Front desk"
      : !viewer.admin
        ? desk.loop
          ? `Message your ${desk.loop} desk…`
          : `Ask ${agent} anything`
        : deskName(desk, viewer.login).toLowerCase() ===
            senderName(viewer.login).toLowerCase()
          ? `Ask ${agent} anything`
          : `Message ${deskTitle(desk, viewer.login)} (as ${senderName(viewer.login)})…`;
}

export function MainComposer({
  down,
  reconnecting,
  onSent,
  onOpenChat,
  deskId,
  viewer,
  desk,
  floating,
  sideChat,
  onSideChat,
  textarea,
  waiting,
  busy,
  cleanup,
  mainVoice,
}: {
  mainVoice: ReturnType<typeof useMainVoice>;
  /** the user’s Cleanup button beside Send, which sends its ask (useCleanupSend). */
  cleanup?: ReturnType<typeof useCleanupSend>;
  textarea: RefObject<HTMLTextAreaElement | null>;
  /** Messages sent with ⌘↵ that wait for Front desk's turn to end, shown in a tray on top of the box. */
  waiting: ChatItem[];
  /** Front desk is working, or a sent message waits for its reply: a queued message waits in the tray. */
  busy: boolean;
  deskId?: string;
  viewer: FrontDeskViewer;
  desk: Desk;
  down: boolean;
  reconnecting: boolean;
  onSent: Dispatch<SetStateAction<Sent | null>>;
  onOpenChat: () => void;
  /** On a phone's list screen the input floats over the list instead of taking a row. */
  floating: boolean;
  /** The running side chat's pill, above the input on a phone. */
  sideChat?: ReactNode;
  /** None off the Front desk page, where there is no side chat. */
  onSideChat?: () => void;
}) {
  const phone = !useMedia(WIDE);
  const [agent] = useAgent(useStaff()?.email);
  const { voice, showStage, closeStage } = mainVoice;
  const draft = useSyncExternalStore(
    subscribeDraft,
    () => getDraft(desk.id),
    () => emptyDraft,
  );
  const { text, files, ref, task } = draft;
  const send = useSendMessage(
    deskId,
    onSent,
    // the message left the page when it was sent; a failed one goes back to the draft
    (error, failed) => {
      if (!failed.inTray && !failed.held) onSent(() => null);
      restoreDraft(
        desk.id,
        { ...failed, task: failed.task ?? null },
        error.message,
      );
    },
    () => {
      updateDraft(desk.id, (d) => ({
        ...d,
        pending: false,
        error: d.error === SENDING_WAIT ? null : d.error,
      }));
      onOpenChat();
    },
  );
  const bytes = utf8Bytes(text);
  const tooLong = bytes > MAX_TEXT_BYTES;
  const empty = !text.trim() && files.length === 0;
  // offline the box stays open: what is sent waits in the tray and goes once the browser is back online
  const online = useOnline();
  // offline the box stays open whatever else waits: what is sent then joins the queue behind it
  const disabled =
    online && (down || reconnecting || draft.pending || !!cleanup?.ownPending);
  const sending = useTraySending(deskId);
  const submit = (queued = false) => {
    if (disabled || tooLong || empty) return;
    const m =
      task && !task.id
        ? { text: `About: ${task.title}\n\n${text}`, files, ref, task: null }
        : { text, files, ref, task };
    // a message with files waits in the box until the browser is back online, so one the service refuses later never
    // pushes the next draft's files past the limit (restoreDraft)
    if (!online && files.length > 0) {
      updateDraft(desk.id, (d) => ({
        ...d,
        error: "Files send once you're back online",
      }));
      return;
    }
    // the message shows at once, then is matched to the service's copy by its id; one queued while Front desk is busy
    // shows in the tray instead, and one queued while it is idle goes out at once like any other; one sent offline
    // waits in the tray, and the box takes the next
    const held = !online;
    const inTray = !held && queued && busy;
    const at = new Date().toISOString();
    if (!inTray && !held) {
      // the chat opens on the message sent, not on a place kept from before (the phone sends from its list too)
      forgetChatPlace(desk.id);
      onSent(() => ({
        text: m.text,
        at,
        files: m.files.map(({ name, size, type }) => ({ name, size, type })),
        ref: m.ref ?? undefined,
        task: task?.id,
      }));
    }
    // offline the box takes the next message, but an earlier send still on its way keeps it from taking files (a
    // failed one comes back with its own, addDraftFiles)
    updateDraft(desk.id, (d) => ({
      ...emptyDraft,
      pending: held ? d.pending : true,
    }));
    // after a click on Send the box is ready for the next message; a phone keeps its keyboard down
    if (matchMedia(KEYBOARD).matches) textarea.current?.focus();
    send.mutate({
      ...m,
      queued,
      inTray,
      held,
      at,
    });
  };
  const error = draft.error;
  if (showStage)
    return (
      <VoiceStage
        voice={voice}
        agent={agent}
        phone={phone}
        onChat={closeStage}
        onClose={closeStage}
        visual={voice.visual ? <CallVisualView visual={voice.visual} /> : null}
      />
    );
  return (
    <Composer
      textarea={textarea}
      text={text}
      onText={(text) =>
        updateDraft(desk.id, (d) => ({ ...d, text, error: null }))
      }
      files={files}
      onAddFiles={(chosen) => addDraftFiles(desk.id, chosen)}
      onRemoveFile={(i) =>
        updateDraft(desk.id, (d) => ({
          ...d,
          files: d.files.filter((_, j) => j !== i),
          error: null,
        }))
      }
      onReplaceFile={(old, next) =>
        updateDraft(desk.id, (d) => ({
          ...d,
          files: d.files.map((f) => (f === old ? next : f)),
        }))
      }
      onSubmit={() => submit()}
      onQueue={() => submit(true)}
      queue={
        waiting.length || sending.length ? (
          <QueueTray items={waiting} sending={sending} deskId={deskId} />
        ) : null
      }
      canSend={!(disabled || tooLong || empty)}
      disabled={disabled}
      stopDictation={`${desk.id}:${cleanup?.presses ?? 0}`}
      floating={floating}
      onOpenChat={onOpenChat}
      voice={voice}
      mainInput
      label="Message Front desk"
      placeholder={composerPlaceholder({
        task: task?.title,
        phone,
        viewer,
        desk,
        agent: AGENTS[agent].name,
      })}
      above={sideChat ? <PhoneChips>{sideChat}</PhoneChips> : null}
      beforeSend={
        cleanup ? (
          <Tooltip delay={0}>
            <TooltipTrigger
              render={<Button variant="ghost" size="sm" />}
              disabled={down || reconnecting || cleanup.pending || !online}
              onClick={cleanup.send}
              className="fd-hit h-8 gap-1.5 rounded-full px-3 text-muted-foreground max-md:h-[var(--phone-btn)] max-md:text-foreground"
            >
              <BrushCleaning strokeWidth={1.5} className="h-4 w-4" />
              {cleanup.label}
            </TooltipTrigger>
            <TooltipContent side="top" className="max-w-xs max-md:hidden">
              Sends: {cleanup.prompt}
            </TooltipContent>
          </Tooltip>
        ) : null
      }
      attached={
        ref ? (
          <ReferenceChip
            title={ref.title}
            onRemove={() => dropReference(desk.id)}
          />
        ) : task ? (
          <ReferenceChip
            title={`About: ${task.title}`}
            removeLabel="Remove task reference"
            onRemove={() => attachTask(desk.id, null)}
          />
        ) : null
      }
      tools={
        onSideChat ? (
          <Tooltip delay={0}>
            <TooltipTrigger
              render={<Button variant="ghost" size="icon" />}
              aria-label="New side chat"
              disabled={down}
              onClick={onSideChat}
              className="h-8 w-8 rounded-full text-muted-foreground max-md:size-[var(--phone-btn)] max-md:text-foreground max-md:[&_svg]:size-5"
            >
              <NAV_ICON.sideChat className="h-4 w-4" />
            </TooltipTrigger>
            <TooltipContent
              side="top"
              className="flex items-center gap-2 max-md:hidden"
            >
              New side chat
              <KbdGroup>
                <Kbd>⌥</Kbd>
                <Kbd>S</Kbd>
              </KbdGroup>
            </TooltipContent>
          </Tooltip>
        ) : null
      }
      status={
        error ? (
          <span className="text-destructive">{error}</span>
        ) : tooLong ? (
          <span className="text-destructive">
            Too long: {bytes.toLocaleString()} of{" "}
            {MAX_TEXT_BYTES.toLocaleString()} bytes
          </span>
        ) : !online ? (
          <span
            data-offline-notice
            className="inline-flex items-center gap-1.5"
          >
            <WifiOff
              strokeWidth={1.5}
              className="h-3.5 w-3.5"
              aria-hidden="true"
            />
            You're offline. Messages send when you're back.
          </span>
        ) : reconnecting ? (
          <>
            <LoaderCircle
              strokeWidth={1.5}
              className="h-3.5 w-3.5 animate-spin"
              aria-hidden="true"
            />
            Reconnecting to Front desk…
          </>
        ) : null
      }
    />
  );
}

/** The wide viewer's columns have their own ids, so their sizes are saved apart from the classic ones and the group loads
 * each set's own when the wide viewer comes or goes, without remounting the chat. */
const paneId = (id: string, wide: boolean) => (wide ? `${id}-wide` : id);
/** Set once the person drags or keys the wide viewer's columns to sizes of their own (this browser). */
const WIDE_PANES_CHOSEN = "front-desk-wide-panes-chosen";
const widePanesChosen = () => {
  try {
    return localStorage.getItem(WIDE_PANES_CHOSEN) === "1";
  } catch {
    return false;
  }
};

const PANE_LAYOUT_ID = "front-desk-panes-2";
const layoutStorage = createLegacyLayoutStorage(PANE_LAYOUT_ID, [
  ["chat", "release"],
]);

/** The card a message in the main chat is about, as its box shows it. */
const cardRef = (a: Approval) => ({
  card: a.id,
  title: a.title || askLines(a.text).headline,
});

/**
 * The main chat with one desk: its conversation, the message waiting for its copy, and whether Front desk can be reached.
 * The Front desk page and the ⌥S panel on every other page both read it.
 */

function useMainChat(desk: Desk, viewer: FrontDeskViewer) {
  // a loop desk is named in every read; a person's own desk needs no name
  const deskId =
    viewer.admin || deskPerson(desk) !== desk.name ? desk.id : undefined;
  const otherDesk = isOtherDesk(desk, viewer);
  // no query retry: the dashboard's waits 30 s or more, and the reconnect notice below reads again every two seconds
  const status = useDashboardRead(
    statusKey,
    (signal) => apiService.getFrontDeskStatus(signal),
    true,
    { retry: false },
  );
  const [sent, setSent] = useState<Sent | null>(null);
  const streamSince = useConversationStream(deskId);
  const conv = useConversationPages(deskId, true);
  // messages sent with ⌘↵ that have not reached Front desk: they wait in a tray on the composer, not in the chat
  const queued = [
    ...new Map(
      (conv.data?.pages ?? [])
        .flatMap((p) => p.items)
        .filter((it) => it.queued)
        .map((it) => [it.id, it]),
    ).values(),
  ].reverse();
  // a restart can take minutes: a failed read is read again every two seconds, the chat keeps its last copy (restored
  // from disk on a reload) with a reconnecting line past the grace, and only a conversation that has failed to read for
  // CHAT_DOWN_MS says Front desk is unavailable and holds the composer
  // a status read the service refused (403 for a teammate or the test login) is an answer, not an outage
  // a read in flight clears failureReason but keeps the last error
  const statusErr = status.failureReason ?? status.error;
  const statusRefused =
    statusErr instanceof ApiError &&
    !statusErr.updating && // a 404 from a backend mid-deploy is an outage
    statusErr.status >= 400 &&
    statusErr.status < 500;
  const statusFailing =
    (status.isError || status.failureCount > 0) && !statusRefused;
  const convFailing = conv.isError || conv.failureCount > 0;
  const failed = useRef<{ read: string; status: number; kind?: FailureKind }>({
    read: "",
    status: 0,
  });
  if (statusFailing || convFailing) {
    // a retry in flight clears failureReason; the kept error still says how the read failed
    const reason = statusFailing
      ? (status.failureReason ?? status.error)
      : (conv.failureReason ?? conv.error);
    failed.current = {
      read: statusFailing ? "status" : "conversation",
      // 0: the request itself failed; 504 also when the page stopped waiting
      status: reason instanceof ApiError ? reason.status : 0,
      kind: failureKind(reason),
    };
  }
  // a refusal is an answer: like a good read, it stops the clock
  const statusSince = useFailingSince(
    statusFailing,
    statusRefused ? status.errorUpdatedAt : status.dataUpdatedAt,
  );
  const convSince = useFailingSince(convFailing, conv.dataUpdatedAt, desk.id);
  const chatDown = useLasted(convSince, CHAT_DOWN_MS);
  const shown = useRef(false); // the notice was on screen, not hidden behind the unavailable state
  // the earliest clock: the reads', or the chat stream's since it dropped (a blip reopens within the grace)
  const since = earliest(earliest(statusSince, convSince), streamSince);
  if (!statusFailing && !convFailing && streamSince !== null)
    failed.current = { read: "stream", status: 0 };
  // before the reports below, so a spell's first report already knows
  const hidden = useHiddenDuring(since !== null);
  const report = (
    phase: "failed" | "showing" | "ended",
    ms: number,
    read = failed.current,
  ) =>
    void apiService
      .reportFrontDeskReconnect({
        phase,
        ms,
        ...read,
        hidden: hidden.current,
        page: window.location.pathname,
      })
      .catch(() => {});
  const statusOf = (reason: unknown) =>
    reason instanceof ApiError ? reason.status : 0;
  // each read's failing spell is reported once as it starts, and a notice (or the unavailable state) as it reaches
  // RECONNECT_REPORT_MS on screen, so the health alert fires while people still see it
  useEffect(() => {
    if (statusSince !== null)
      report("failed", 0, {
        read: "status",
        status: statusOf(statusErr),
        kind: failureKind(statusErr),
      });
    // eslint-disable-next-line react-hooks/exhaustive-deps -- one report per spell, as it starts
  }, [statusSince]);
  useEffect(() => {
    if (convSince !== null)
      report("failed", 0, {
        read: "conversation",
        status: statusOf(conv.failureReason ?? conv.error),
        kind: failureKind(conv.failureReason ?? conv.error),
      });
    // eslint-disable-next-line react-hooks/exhaustive-deps -- one report per spell, as it starts
  }, [convSince]);
  const longNotice = useLasted(since, RECONNECT_GRACE_MS + RECONNECT_REPORT_MS);
  // once per outage: one read recovering while the other still fails moves the clock, not the outage
  const reportedShowing = useRef(false);
  useEffect(() => {
    if (since === null) reportedShowing.current = false;
    else if (longNotice && !reportedShowing.current) {
      reportedShowing.current = true;
      report("showing", RECONNECT_REPORT_MS);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- report is a new function each render
  }, [since, longNotice]);
  const reconnecting =
    useReconnectNotice(
      since,
      () => {
        // a read already in flight is left to finish; a retryable 503 keeps its own schedule
        if (statusFailing && status.isError)
          void status.refetch({ cancelRefetch: false });
        if (conv.isError) void conv.refetch({ cancelRefetch: false });
      },
      // each notice shown is logged once the reads are back, so how often and why the page reconnects can be counted
      (ms) => {
        if (!shown.current) return;
        shown.current = false;
        report("ended", ms);
      },
    ) && !chatDown;
  useEffect(() => {
    if (reconnecting) shown.current = true;
  }, [reconnecting]);
  return {
    desk,
    viewer,
    deskId,
    otherDesk,
    conv,
    queued,
    busy: sent !== null || conv.data?.pages[0]?.running === true,
    sent,
    setSent,
    chatDown,
    reconnecting,
    retry: () => {
      void status.refetch();
      void conv.refetch();
    },
  };
}
export type MainChat = ReturnType<typeof useMainChat>;

/** The main chat's messages, oldest first: every message, reply, card line and notification in one list, folded by the
 * one rule (lib/chat-rows.ts), and the message being sent. */
type EmptyCounts = {
  /** What needs the person and what runs; none until the tasks have loaded, so the chat never claims a stale zero. */
  counts?: { need: number; busy: number };
  suggest: (text: string) => void;
};

/** What the empty chat offers to ask: each fills the box, to send or change first. */
const SUGGESTIONS = [
  { label: "What shipped today?", text: "What shipped today?" },
  { label: "Start a task", text: "Start a task: " },
  { label: "Show the release", text: "Show the latest release" },
];

/** The desk chat before its first message, on a computer: what needs the person, what runs, and a few things to ask. */
function EmptyChat({
  agent,
  counts,
  suggest,
}: { agent: AgentKind } & EmptyCounts) {
  const name = AGENTS[agent].name;
  const need = counts?.need ?? 0;
  const busy = counts?.busy ?? 0;
  return (
    <div className="flex flex-col items-center gap-2.5 px-8 text-center">
      <AgentFace kind={agent} size={112} live decorative />
      {counts ? (
        <h2 className="mt-2 text-[length:var(--fd-text-title)] font-medium text-foreground">
          {need
            ? `${need} ${need === 1 ? "task needs" : "tasks need"} you.`
            : "Nothing needs you."}
        </h2>
      ) : null}
      <p className="max-w-[380px] text-balance text-[length:var(--fd-text-base)] text-muted-foreground">
        {busy === 1
          ? `One worker is busy. ${name} will bring it back when it's done or stuck.`
          : busy
            ? `${busy} workers are busy. ${name} will bring each one back when it's done or stuck.`
            : `Ask ${name} anything below.`}
      </p>
      <div className="mt-3.5 flex flex-wrap justify-center gap-2">
        {SUGGESTIONS.map((s) => (
          <button
            key={s.label}
            type="button"
            onClick={() => suggest(s.text)}
            className="rounded-full border border-border px-3 py-1 text-[length:var(--fd-text-sm)] text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            {s.label}
          </button>
        ))}
      </div>
    </div>
  );
}

/** The desk's tasks among those a reply's turn started, in the order it started them; a task on another desk, or one the
 * tracker no longer lists, has no row. */
export function startedRows<T extends { id: string }>(
  ids: string[],
  tasks: T[],
) {
  return ids.flatMap((id) => tasks.find((t) => t.id === id) ?? []);
}

/** Which started tasks each reply lists, by reply id, from the chat oldest first: each task once, under the first reply that
 * names it, as a turn split by a session's message names its starts on every part. */
function firstStarts(items: ChatItem[]) {
  const under = new Map<string, string[]>();
  const seen = new Set<string>();
  for (const it of items) {
    const ids = (it.started ?? []).filter(
      (id) => !seen.has(id) && !!seen.add(id),
    );
    if (ids.length) under.set(it.id, ids);
  }
  return under;
}

/**
 * One chat line, drawn again only when its item (kept the same object while unchanged: withNewest) or what else it
 * shows (`deps`) changes. Without it every update of a reply drew every loaded line and parsed its Markdown again,
 * freezing a long chat for up to a second (desk-stream-perf).
 */
const ChatLine = memo(
  function ChatLine({
    item,
    draw,
  }: {
    item: ChatItem;
    /** Everything besides the item that the line's drawing reads, as one string. */
    deps: string;
    draw: (it: ChatItem) => ReactNode;
  }) {
    return draw(item);
  },
  (a, b) => a.item === b.item && a.deps === b.deps,
);
/** Makes a line's deps differ from every earlier one, for a line that draws on every render. */
let redraws = 0;

/** A chat line off screen skips its style, layout and paint (the browser keeps its last size), so a long chat costs
 * about what the lines on screen cost; every line stays in the page, so place keeping and browser find work as before. */
const OFFSCREEN =
  "[content-visibility:auto] [contain-intrinsic-size:auto_160px]";

export function ChatConversation({
  chat,
  shown,
  onRetry,
  openInPage,
  show,
  filtered,
  onShowAll,
  openApproval,
  foldSentence,
  empty,
  started,
  catchup,
  reportId,
}: {
  chat: MainChat;
  catchup?: ReactNode;
  reportId?: string;
  /** With some filters off: what the chat says once every match is loaded ("No more waiting threads"), and which filters
   * are on. */
  filtered?: { noMore: string; key: string };
  show?: (it: ChatItem) => boolean;
  /** On screen, so its replies count as read and its scroll place is kept. */
  shown: boolean;
  onRetry: () => void;
  /** A link in a reply opens here instead of as a page load. */
  openInPage: (href: string) => void;
  onShowAll?: () => void;
  openApproval?: (id: string) => void;
  foldSentence?: boolean;
  /** On a computer, the person's own desk: what the empty chat says waits and runs, and a suggestion's way into the
   * box. */
  empty?: EmptyCounts;
  /** On a computer: the rows for the tasks a reply's turn started, drawn under that reply, or nothing when none is on
   * this desk. */
  started?: (tasks: string[]) => ReactNode;
}) {
  const { desk, otherDesk, conv, sent, setSent, chatDown } = chat;
  const [agent] = useAgent(useStaff()?.email);
  const pages = conv.data?.pages ?? [];
  // pages come newest first; the chat reads oldest to newest
  // a message that arrived between page loads shifts the offsets; keep each id once
  const seen = new Set<string>();
  const items = pages
    .flatMap((p) => p.items)
    .filter((it) => !it.queued && !seen.has(it.id) && seen.add(it.id))
    .reverse();
  const head = items[items.length - 1];
  const startedUnder = firstStarts(items);
  // A reply is keyed by the message it answers, not by its turn: the turn id changes when the turn's first reply line
  // arrives, and a new key would remount the reply and type it again from the start.
  let asked = "";
  let answers = 0;
  const rowKeys = items.map((it) => {
    if (it.role === "user") {
      asked = it.id;
      answers = 0;
      return it.turn ?? it.id;
    }
    // a turn's key stays its first received message, as the turn id changes when its first reply line arrives
    if (it.received?.length) return `recv:${it.received[0].id}`;
    // a reply whose message is on an older page keeps its turn key, so loading that page shifts no other key
    return asked ? `reply:${asked}:${answers++}` : (it.turn ?? it.id);
  });
  // the sent message shows until the service's copy of it is in the list
  const sending =
    sent &&
    !items.some(
      (it) =>
        it.id === sent.id ||
        (it.role === "user" &&
          it.text === sent.text &&
          it.ref?.card === sent.ref?.card &&
          (!sent.task || it.task === sent.task) &&
          Date.parse(it.at) >= Date.parse(sent.at) - 60_000),
    );
  // Open card lines stay on their own.
  const cardsKnown = useApprovalsLoaded();
  const protections = {
    openCards: new Set(useApprovals().map((card) => card.id)),
  };
  // the posted line of a card answered here or waiting on exe.dev stays out of a run until a reload,
  // so its chat row's status doesn't fold away; filters and cleanup treat it as any other card
  const answeredHere = new Set([
    ...useAnswersSaid().keys(),
    ...useAnsweredCards(),
    ...useHeldIds(),
    ...useOpenedStepUps(),
  ]);
  const keptHere = (it: ChatItem) =>
    it.text.startsWith("card posted · ") &&
    answeredHere.has(cardLineId(it) ?? "");
  // nothing tidies before the open cards are known, so an open card's line is never taken for a notice
  const tidy = !!onShowAll && cardsKnown;
  let tidied = 0;
  const standsAlone = (it: ChatItem) =>
    it.id === reportId || staysStandalone(it, protections);
  const visible = (it: ChatItem) => standsAlone(it) || !show || show(it);
  const segments = chatSegments(
    items.filter((it) => {
      if (!visible(it)) return false;
      if (it.id === reportId || !tidy || !tidyNotice(it, protections))
        return true;
      tidied++;
      return false;
    }),
    (it) =>
      standsAlone(it) ||
      keptHere(it) ||
      (foldSentence === true && it.role === "front-desk") ||
      (!!openApproval && !!cardLineId(it)),
  );
  const rowAt = new Map(items.map((it, r) => [it.id, r]));
  // the runs opened, by their lines: a run is open while any of its lines was opened, whichever end lines join it at
  const [openRuns, setOpenRuns] = useState<ReadonlySet<string>>(
    () => new Set(),
  );

  const older = useOlder(
    conv,
    filtered && show ? { match: visible, key: filtered.key } : undefined,
  );
  const reportLoaded = !!reportId && items.some((it) => it.id === reportId);
  const { fetchNextPage, hasNextPage, isFetching, isFetchNextPageError } = conv;
  useEffect(() => {
    if (shown && reportId && reportLoaded) return flashLine(reportId);
  }, [shown, reportId, reportLoaded]);
  useEffect(() => {
    if (
      shown &&
      reportId &&
      !reportLoaded &&
      hasNextPage &&
      !isFetching &&
      !isFetchNextPageError
    )
      void fetchNextPage();
  }, [
    shown,
    reportId,
    reportLoaded,
    hasNextPage,
    isFetching,
    isFetchNextPageError,
    fetchNextPage,
  ]);
  // replies that appeared after the page loaded type in; what was there at load, or is loaded later from above, does not
  const known = useRef<Set<string> | null>(null);
  const fresh = useRef(new Set<string>());
  if (conv.data) {
    const key = (it: ChatItem) => it.turn ?? it.id;
    const seen = known.current;
    if (seen === null) {
      known.current = new Set(pages.flatMap((p) => p.items.map(key)));
      for (const it of pages[0]?.items ?? [])
        if (it.running && !it.text) fresh.current.add(key(it));
    } else {
      pages.forEach((p, i) => {
        for (const it of p.items) {
          // a running turn that had no text when first seen types the text it gets
          if (i === 0 && (!seen.has(key(it)) || (it.running && !it.text)))
            fresh.current.add(key(it));
          seen.add(key(it));
        }
      });
    }
  }
  // only the newest reply can be the one being written: an earlier one still typing shows whole (Typed)
  const writing = items.findLast((it) => it.role === "front-desk")?.id;
  // a line drawn earlier calls the newest openApproval, so a kept line never opens a card with an old one
  const openApprovalNow = useRef(openApproval);
  openApprovalNow.current = openApproval;
  const openCard = useCallback(
    (id: string) => openApprovalNow.current?.(id),
    [],
  );
  const lineEnv = [
    desk.id,
    agent,
    foldSentence,
    tidy,
    otherDesk,
    deskPerson(desk),
    !!openApproval,
  ].join("|");
  const lineDeps = (it: ChatItem) =>
    started && startedUnder.has(it.id)
      ? `${lineEnv}|${++redraws}`
      : [
          lineEnv,
          standsAlone(it),
          it.role === "front-desk"
            ? typingFor(it, writing, fresh.current.has(it.turn ?? it.id))
            : "",
        ].join("|");
  const line = (it: ChatItem) => (
    <ChatLine item={it} deps={lineDeps(it)} draw={rowBody} />
  );
  const rowBody = (it: ChatItem) =>
    it.role === "user" ? (
      it.sender === CARDS_SENDER ? (
        <CardEvent item={it} openApproval={openApproval && openCard} />
      ) : (
        <Ask item={it} />
      )
    ) : (
      <Reply
        item={it}
        typing={typingFor(it, writing, fresh.current.has(it.turn ?? it.id))}
        foldSentence={foldSentence}
        below={
          started && startedUnder.has(it.id)
            ? started(startedUnder.get(it.id) as string[])
            : undefined
        }
      />
    );
  const showThinking = thinking(
    !!sending,
    sent !== null,
    pages[0]?.running === true,
    head,
  );
  // a reply after the sent message answers it; a message nobody picks up stops waiting
  useEffect(() => {
    if (sent && !sending && head?.role === "front-desk") setSent(null);
  }, [sent, sending, head, setSent]);
  // a sent message the service has and is not working on gets a few seconds to be picked up, not two minutes
  useEffect(() => {
    if (
      sent &&
      !sending &&
      pages[0]?.running === false &&
      Date.now() - Date.parse(sent.at) > 10_000
    )
      setSent(null);
  }, [sent, sending, pages, conv.dataUpdatedAt, setSent]);
  useEffect(() => {
    if (!sent) return;
    const left = Math.max(
      0,
      UNANSWERED_MS - (Date.now() - Date.parse(sent.at)),
    );
    const timer = setTimeout(() => setSent(null), left);
    return () => clearTimeout(timer);
  }, [sent, setSent]);
  // only what was loaded counts as read
  useChatRead(desk.id, items, shown && !!conv.data);
  const chatViewport = useRef<HTMLDivElement>(null);
  useChatScrollPlace(desk.id, chatViewport, shown && !chatDown, !!conv.data);
  const scroller = useMessageScroller();
  const nearTop = useLoadNearTop(
    chatViewport,
    older.more,
    // with filters on, a press already reads on until it finds a page of matches (useOlder); reading on by itself as
    // well could go through the whole history for a filter that matches little, so there the row stays a button
    !(filtered && show) &&
      conv.hasNextPage &&
      !conv.isFetchingNextPage &&
      !conv.isFetchNextPageError,
  );
  const stick = useStickToEnd(chatViewport, sending ? sent?.at : undefined, {
    on: shown && !chatDown,
    // the line at the top of the view stays put when anything above it changes: a page of older messages, a fold
    // opening, an image loading (readChatAnchor); the Load older row itself is never what it keeps in place
    trackLayout: true,
    // the scroller's own way to the end also drops the room a jump to a late message made below it
    end: (behavior) => scroller.scrollToEnd({ behavior }),
    // a line joining a closed run leaves the chat's height as it was; it is still new
    // "" once an empty chat has loaded, so its first message counts as an arrival (it never moves the chat)
    newest: head?.id ?? (conv.isSuccess ? "" : undefined),
    writing: head?.running === true,
    untilQuiet: true,
  });
  // A run of folded lines. Closed, it stands for its first line and gives a place kept on any of its lines back to
  // itself (useChatScrollPlace); open, each line carries its own id, so a place kept inside it is that line's.
  const runItem = (seg: ChatSegment & { kind: "run" }, key: string) => {
    const run = seg.items;
    const open = runOpen(openRuns, run);
    // the newest group is always open
    const newest = segments.findLast((s) => s.kind === "run") === seg;
    return (
      <MessageScrollerItem
        key={key}
        messageId={open || newest ? undefined : run[0].id}
        data-run-ids={run.map((it) => it.id).join(" ")}
        className={OFFSCREEN}
      >
        <ChatRun
          items={run}
          span={runSpan(
            localTime(run[0].at),
            localTime(run[run.length - 1].at),
          )}
          open={open}
          onOpenChange={(now) =>
            setOpenRuns((was) => setRunOpen(was, run, now))
          }
          newest={newest}
          agent={agent}
          keyOf={(it) => rowKeys[rowAt.get(it.id) ?? 0]}
          time={(it) => localTime(it.at)}
          full={rowBody}
          detail={line}
          summary={(it) => (
            <div className="max-md:text-[length:var(--phone-body)]">
              {it.text ? (
                <ReadViews value={it.running ? [] : (it.views ?? [])}>
                  <Typed
                    id={it.id}
                    text={it.text}
                    typing={typingFor(
                      it,
                      writing,
                      fresh.current.has(it.turn ?? it.id),
                    )}
                  />
                </ReadViews>
              ) : it.running ? (
                <Shimmer>Working…</Shimmer>
              ) : null}
              {it.running ? null : <FactoryViews views={it.views} />}
              {it.media?.length ? (
                <div className="mt-3 flex flex-col gap-4">
                  {sentCalls(it.media).map((files) => (
                    <SentCall key={files[0].id} files={files} />
                  ))}
                </div>
              ) : null}
              {started && startedUnder.has(it.id)
                ? started(startedUnder.get(it.id) as string[])
                : null}
            </div>
          )}
        />
      </MessageScrollerItem>
    );
  };
  return chatDown ? (
    <Unavailable
      icon={MessageSquareOff}
      title="Front desk is unavailable"
      text="Messages"
      onRetry={onRetry}
      className="flex-1"
    />
  ) : (
    <InPageLinks.Provider value={openInPage}>
      <MessageScroller className="flex-1">
        <MessageScrollerViewport
          ref={chatViewport}
          data-jump-end="main"
          // one way keeps the place, useStickToEnd's, in every browser: the browser's own anchoring (none in Safari)
          // and the scroller's prepend check (which looks at the first row, the Load older row) stay off
          className="[overflow-anchor:none]"
          preserveScrollOnPrepend={false}
        >
          <MessageScrollerContent className="mx-auto w-full max-w-3xl px-4 py-6 md:max-w-[var(--fd-column)] md:px-6">
            {older.end && filtered ? (
              <MessageScrollerItem className="py-1.5 text-center text-sm text-muted-foreground">
                {filtered.noMore}
              </MessageScrollerItem>
            ) : conv.hasNextPage || older.loading ? (
              <MessageScrollerItem
                ref={nearTop}
                className="flex flex-col items-center gap-1"
              >
                <Button
                  variant="ghost"
                  size="sm"
                  className="text-muted-foreground"
                  disabled={older.loading}
                  onClick={older.more}
                >
                  {older.loading ? (
                    <LoaderCircle aria-hidden className="size-4 animate-spin" />
                  ) : null}
                  {older.loading
                    ? "Loading older messages…"
                    : "Load older messages"}
                </Button>
              </MessageScrollerItem>
            ) : null}
            {!items.length && !sent && !conv.hasNextPage && conv.isSuccess ? (
              empty ? (
                <MessageScrollerItem className="py-24">
                  <EmptyChat agent={agent} {...empty} />
                </MessageScrollerItem>
              ) : (
                <MessageScrollerItem className="py-24 text-center text-sm text-muted-foreground">
                  <div className="flex flex-col items-center gap-4">
                    <AgentFace kind={agent} size={112} decorative />
                    No messages yet. Ask Front desk anything below.
                  </div>
                </MessageScrollerItem>
              )
            ) : null}
            {segments.map((seg, at) =>
              seg.kind === "run" ? (
                runItem(seg, runKey(segments, at))
              ) : (
                <MessageScrollerItem
                  // a folded line keeps its own key, so the one opened stays open as lines arrive above it
                  key={
                    foldsToOneLine(seg.item)
                      ? `fold:${seg.item.turn ?? seg.item.id}`
                      : rowKeys[rowAt.get(seg.item.id) ?? 0]
                  }
                  messageId={seg.item.id}
                  className={OFFSCREEN}
                >
                  {line(seg.item)}
                </MessageScrollerItem>
              ),
            )}
            {tidied > 0 ? (
              <MessageScrollerItem className="text-sm text-muted-foreground">
                {tidied} {tidied === 1 ? "notice" : "notices"} tidied ·{" "}
                <button
                  type="button"
                  className="font-medium text-foreground hover:underline"
                  onClick={onShowAll}
                >
                  Show
                </button>
              </MessageScrollerItem>
            ) : null}
            {sending && sent ? (
              <MessageScrollerItem key="sending">
                <Ask
                  sending
                  item={{
                    id: "sending",
                    at: sent.at,
                    sender: "",
                    role: "user",
                    text: sent.text,
                    files: sent.files,
                    ref: sent.ref,
                  }}
                />
              </MessageScrollerItem>
            ) : null}
            {showThinking ? (
              <MessageScrollerItem key="thinking">
                <Thinking />
              </MessageScrollerItem>
            ) : null}
            {catchup ? (
              <MessageScrollerItem key="catchup">{catchup}</MessageScrollerItem>
            ) : null}
          </MessageScrollerContent>
        </MessageScrollerViewport>
        <EndPill
          stick={stick}
          className="max-md:size-[var(--phone-btn)] max-md:border-0 max-md:bg-muted"
        />
      </MessageScroller>
    </InPageLinks.Provider>
  );
}

// With a hardware keyboard the chat box is always ready: focused on load, on a desk switch (the page is mounted per
// desk) and after sending. A printable key or ⌘V pressed on the page lands in it. Fields, the side panel, open dialogs and menus
// keep their keys; a phone or tablet never gets its keyboard popped up.
const KEYBOARD = "(hover: hover) and (pointer: fine)";
// the side panel keeps its keys: an open card answers digits and letters while it has focus
const FIELDS = "input, textarea, select";
const OPEN_LIST =
  ':is([role="menu"], [role="listbox"]):not([data-state="closed"], [data-closed])';
const OPEN = `[role="dialog"]:not([hidden]), ${OPEN_LIST}`;
const OPEN_DIALOG = '[role="dialog"]:not([data-closed], [hidden])';
// a menu still fading out after a pick (the desk picker) is already closed
const STILL_OPEN = `${OPEN_DIALOG}, ${OPEN_LIST}`;
// a field keeps its keys, and so does the side panel
const owned = (at: EventTarget | null, box?: Element) => {
  if (!at || !("closest" in at)) return false;
  const el = at as HTMLElement;
  if (el.isContentEditable || el.closest(FIELDS)) return true;
  const panel = el.closest("aside");
  return !!panel && !(box && panel.contains(box));
};
/** Which cards the desk on screen shows, and the desk named on a card a link brings from another one. */
function cardDesks(
  viewer: FrontDeskViewer,
  allDesks: Desk[],
  mine: Desk[],
  desk: Desk,
  linkedCard: string | null,
  /** Every desk's cards show, each labelled with its own desk (a person with several desks and no desk switch). */
  all = false,
) {
  const home = (a: Approval) =>
    (viewer.admin ? allDesks : mine).find((d) => d.id === a.desk) ??
    mine[0] ??
    desk;
  const onDesk = (a: Approval) => home(a).id === desk.id;
  return {
    shown: (a: Approval) => all || a.id === linkedCard || onDesk(a),
    label: (a: Approval) =>
      onDesk(a) ? undefined : deskName(home(a), viewer.login),
  };
}

/** Route printable keys to the Front desk chat. */
function typeTarget(
  doc: Pick<Document, "getSelection" | "querySelectorAll">,
  at: EventTarget | null,
  main: Element | null,
) {
  if (!main || at === main || owned(at, main)) return null;
  if (doc.getSelection()?.isCollapsed === false) return null;
  return [...doc.querySelectorAll(STILL_OPEN)].every((o) => o.contains(main))
    ? main
    : null;
}
/** Whether a chat box may take the keyboard on its own: not from another field or the side panel, not while text is
 * selected to copy, and not from under an open dialog or menu. */
function mayFocus(
  doc: Pick<Document, "activeElement" | "getSelection" | "querySelectorAll">,
  box: Element,
) {
  const at = doc.activeElement;
  if (at !== box && owned(at, box)) return false;
  if (doc.getSelection()?.isCollapsed === false) return false;
  return [...doc.querySelectorAll(STILL_OPEN)].every((o) => o.contains(box));
}
function useTypeToChat(
  textarea: RefObject<HTMLTextAreaElement | null>,
  shown: boolean,
  typeTo = true,
) {
  const keyboard = useMedia(KEYBOARD);
  useEffect(() => {
    if (!keyboard || !shown) return;
    // a narrow window has the phone layout, whose box grows on focus: there the chat waits for a click or a key (the
    // listener below) rather than growing on its own after load
    const waits = typeTo && !matchMedia(WIDE).matches;
    // after the frame, once a closed menu has handed the keyboard back to its button
    const ready = waits
      ? undefined
      : setTimeout(() => {
          const box = textarea.current;
          if (box && mayFocus(document, box))
            box.focus({ preventScroll: true });
        }, 0);
    if (!typeTo) return () => clearTimeout(ready);
    const onKey = (e: globalThis.KeyboardEvent) => {
      const at = e.target;
      if (e.isComposing || e.altKey) return;
      const paste = (e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "v";
      if (!paste && (e.metaKey || e.ctrlKey || e.key.length !== 1)) return;
      // Space on a focused button or link presses it; the page or a panel itself has nothing to press
      if (
        e.key === " " &&
        at !== document.body &&
        !(at instanceof Element && at.matches(`aside, ${OPEN}`))
      )
        return;
      const box = typeTarget(document, at, textarea.current);
      // focusing before the key's default action makes the browser type or paste it into the box
      if (box instanceof HTMLElement) box.focus();
    };
    document.addEventListener("keydown", onKey, true);
    return () => {
      clearTimeout(ready);
      document.removeEventListener("keydown", onKey, true);
    };
  }, [keyboard, shown, textarea, typeTo]);
}

function Page({ desk, viewer }: { desk: Desk; viewer: FrontDeskViewer }) {
  // the desk's owner's layout, whoever views it; what the viewer does there stays their own
  const owner = deskOwner(desk);
  const savedLayout = useFrontDeskLayout(desk, viewer);
  const layoutSettled = useFrontDeskLayoutSettled(desk, viewer);
  const layout = savedLayout ?? DEFAULT_LAYOUT;
  const chat = useMainChat(desk, viewer);
  const { deskId, otherDesk, chatDown } = chat;
  const qc = useQueryClient();
  const scope = useDashboardScope();
  const catchupKey = [...scope.key, "voice-catchup"];
  const ownDesk = !otherDesk && desk.id === senderName(viewer.login);
  const catchup = useQuery({
    queryKey: catchupKey,
    queryFn: () => apiService.voiceCatchup(deskId).catch(() => null),
    enabled: scope.enabled && ownDesk && typeof window !== "undefined",
    staleTime: "static",
    gcTime: Infinity,
  });
  useEffect(() => {
    qc.setQueryData<FrontDeskDesks>([...scope.key, ...desksKey], (data) =>
      data
        ? {
            ...data,
            desks: data.desks.map((d) =>
              d.id === desk.id ? { ...d, unread: 0 } : d,
            ),
          }
        : data,
    );
  }, [qc, scope.key, desk.id]);
  // the phone opens on the chat; the drawer on the other Factory pages links to a list or task here with ?page= or ?task=, and a notification with ?card=
  const from = new URLSearchParams(useLocation({ select: (l) => l.searchStr }));
  const linkedTaskId = from.get("task");
  const navigate = useNavigate();
  const router = useRouter();
  const clearTaskLink = () => {
    const { pathname, searchStr } = router.latestLocation;
    const params = new URLSearchParams(searchStr);
    if (!params.has("task")) return;
    params.delete("task");
    void navigate({
      href: params.size ? `${pathname}?${params}` : pathname,
      replace: true,
    });
  };
  // on a phone the list and the chat share the screen's one view
  const [phoneChat, setPhoneChat] = useState(
    !linkedTaskId && !from.has("page") && !from.has("card"),
  );
  const [drawer, setDrawer] = useState(false);
  const [query, setQuery] = useState("");
  const searchInput = useRef<HTMLInputElement>(null);
  const [phoneFilter, setPhoneFilter] = useState<PhoneFilter>("open");
  // the phone's two list pages: Inbox and Progress
  const [phonePage, setPhonePage] = useState<"inbox" | "tasks">(
    !linkedTaskId && (from.get("page") === "inbox" || from.has("card"))
      ? "inbox"
      : "tasks",
  );
  // one list for every desk, so a desk switch reuses it. The page reads the open tasks only (about 1% of the list, with
  // how many finished ones it left out) until it lists finished ones it can't page through: a search, or a layout of task
  // unread done tasks; a service that doesn't count them sends no counts, and the page reads the whole list.
  // DoneTasks pages through the finished tasks; a link can also read one task alone.
  const openList = useDashboardRead(
    openTasksKey,
    (signal) => apiService.getFrontDeskTasks(signal, true),
    true,
    { live: true },
  ).data;
  const wholeList =
    (!!openList && !openList.done) ||
    query.trim() !== "" ||
    // a layout that hides the read done tasks shows the unread ones in the list
    optionIn(layout, "tasks", HIDE_READ_DONE);
  const tasksQ = useDashboardRead(
    wholeList ? tasksKey : openTasksKey,
    (signal) => apiService.getFrontDeskTasks(signal, !wholeList),
    true,
    { live: true },
  );
  const allDesks = useFrontDeskDesks().data?.desks ?? [desk];
  const textarea = useRef<HTMLTextAreaElement>(null);
  const focusAfterPanel = useRef(false);
  const [reportId, setReportId] = useState<string>();
  // ⌘↓ shows the newest message: the side chat's while typing there, otherwise the Front desk chat's end. Other
  // inputs keep the key, and the chat field only gives it up with the caret at the end, so a draft's caret moves first.
  useHotkey(
    "Mod+ArrowDown",
    (e) => {
      const at = e.target instanceof Element ? e.target : null;
      if (
        at instanceof HTMLInputElement ||
        (at instanceof HTMLTextAreaElement &&
          at.selectionStart !== at.value.length)
      )
        return;
      const pane = at?.closest("[data-card-chat]")
        ? "card"
        : at?.closest("[data-side-chat]")
          ? "side"
          : "main";
      const end = [
        ...document.querySelectorAll<HTMLElement>(`[data-jump-end="${pane}"]`),
      ].find((p) => p.getClientRects().length > 0);
      if (!end) return;
      e.preventDefault();
      end.scrollTo({ top: end.scrollHeight, behavior: "smooth" });
    },
    { preventDefault: false, stopPropagation: false },
  );
  // A failed check keeps what is loaded on screen and retries on the next poll; only a page that never loaded shows
  // the outage.
  const tasksDown = tasksQ.isError && !tasksQ.data;
  // a read that is still retrying because the backend is mid-deploy (see isBackendUpdating)
  const tasksUpdating =
    !tasksQ.data &&
    !tasksQ.isError &&
    tasksQ.failureReason instanceof ApiError &&
    tasksQ.failureReason.updating;
  const allTasks = tasksQ.data?.tasks ?? [];
  const trackedTask = allTasks.find((t) => t.id === linkedTaskId);
  const linkedTask = useDashboardRead(
    oneTaskKey(linkedTaskId ?? ""),
    (signal) => apiService.getFrontDeskTask(linkedTaskId ?? "", signal),
    !!linkedTaskId && !trackedTask,
    { live: true },
  ).data?.tasks[0];
  const progressTask = trackedTask ?? linkedTask;
  // A person who owns more than one desk picks one in the task list, and the whole page follows it: the chat, the
  // tasks and the cards. the user’s all-desks view is unchanged. Without the loops panel there is no switch, so nothing
  // is filtered by desk and every desk's tasks and cards stay in reach.
  const { mine } = resolveDesks(viewer, allDesks, desk.id);
  // The switch itself shows wherever the layout has the loops panel, an admin's own desks too (on a phone, which has no
  // task-list title for an admin to pick from); only the filtering by desk leaves an admin's all-desks view as it is.
  const deskSwitch = showsDeskSwitch(layout, mine);
  const switching = !viewer.admin && deskSwitch;
  const inDesk = (loop: string) => !switching || loop === deskLoop(desk);
  const tasks = allTasks.filter((t) => inDesk(taskLoop(t)));
  // A card shows on the desk that asked for it; one from no desk the viewer can pick (none asked, or it was shared with
  // them) shows on their own desk. A card a link or notification names stays, whatever its desk, labelled with it.
  // the card a link named stays in reach after the Approvals window takes the link out of the address (a reload then
  // shows the waiting cards), until another link names one
  const linkCard = from.get("card");
  const [heldCard, setHeldCard] = useState(linkCard);
  if (linkCard && linkCard !== heldCard) setHeldCard(linkCard);
  const cardDesk = cardDesks(
    viewer,
    allDesks,
    mine,
    desk,
    heldCard,
    !viewer.admin && !switching,
  );
  const openApprovals = useApprovals();
  const approvals = openApprovals.filter(cardDesk.shown);
  // the open cards: the one to start on (none: the newest), and a count that opens them afresh even on the same link;
  // null while closed. Where the panel fits they show in its Approvals tab, read live every time; below that, the dialog
  const [cards, setCards] = useState<OpenCards | null>(null);
  // a layout without the cards panel opens no cards: links, shortcuts and notifications leave the page as it is
  const showsCards = hasPanel(layout, "cards");
  // counts what the viewer opens, so a report read that answers after they moved on opens nothing (openReport)
  const opened = useRef(0);
  // Back and Forward move on too
  useEffect(() => {
    const moved = () => {
      opened.current++;
    };
    window.addEventListener("popstate", moved);
    return () => window.removeEventListener("popstate", moved);
  }, []);
  const openCards = (c: Omit<OpenCards, "opened">) => {
    opened.current++;
    if (!showsCards) return;
    setCards((was) => ({ ...c, opened: (was?.opened ?? 0) + 1 }));
    if (wide) panel.showCards();
  };
  // Request changes: beside the chat the change is typed in the main chat, its box naming the card; in the dialog, the
  // chat beside the card; on a phone, its sheet
  const [chatCard, setChatCard] = useState<string>();
  const requestChanges = (approval: Approval) => {
    if (cardsInPanel || (wide && !showsCards)) {
      // the change is typed in the main chat, including on layouts with no cards to open
      toChat();
      replyTo(desk.id, cardRef(approval));
      requestAnimationFrame(() => textarea.current?.focus());
    } else if (wide) openCards({ id: approval.id, chat: true });
    else setChatCard(approval.id);
  };
  // the open cards, from the newest, or that nothing waits; while they are open it only shows them, so a reply being
  // written stays
  const review = () => {
    if (!cards) openCards({ id: "" });
    else if (wide) panel.showCards();
  };
  // ⌥A opens them; the physical key, since Option+A types å on a Mac; also from the chat field, where nothing gets typed
  useHotkey("Alt+[KeyA]", () => instantly(review), { ignoreInputs: false });
  // a task with a card waiting on the viewer, shared cards included, as the one "waiting on you" count does: Waiting on
  // you, with its card's name; a card another person must answer leaves its task with the others
  const waitingCards = openApprovals.filter((a) => a.waits_on_you === true);
  const waiting = new Map<string, string>();
  for (const a of waitingCards)
    if (a.task && !waiting.has(a.task))
      waiting.set(a.task, a.title || askLines(a.text).headline);
  const search = query.trim().toLowerCase();
  const filtering = search !== "";
  const own = optionIn(layout, "tasks", OWN_TASKS)
    ? ownTasks(allDesks, owner, openApprovals, cardDesk.shown)
    : undefined;
  const unfiltered = listedTasks(tasks, "", own);
  const running = unfiltered.filter((t) => t.state === "running").length;
  const listed = listedTasks(tasks, search, own);
  const filteredOpen = listed.filter((t) => !finished(t));
  const filteredDone = doneTasks(listed);
  // the Done count: the finished tasks listed, or, from the open list, its counts of those it left out
  const leftOut = tasksQ.data?.done;
  const doneCount = leftOut
    ? doneLeftOut(leftOut, (t) => inDesk(taskLoop(t)) && (!own || own(t)))
    : filteredDone.length;
  // a finished task another desk asked for, with a card waiting on this person, is theirs but not in the counts by asker:
  // the count can fall short, so the Done pages don't stop at it
  const doneExact = !leftOut || !own;
  const doneTotal = leftOut
    ? doneLeftOut(leftOut, (t) => inDesk(taskLoop(t)))
    : doneTasks(tasks).length;
  const reader = useStaff()?.email.toLowerCase().trim() ?? "";
  const marksRead = optionIn(layout, "tasks", HIDE_READ_DONE);
  const [tidy, setTidy] = useFolder(reader, "Cleanup");
  const cardBox = optionIn(layout, "cards", CARD_BOX);
  const sendCleanup = useCleanupSend(desk, viewer, chat.deskId, chat.setSent);
  const cleanup = optionIn(layout, "chat", CLEANUP)
    ? { on: !!tidy, set: setTidy, ...sendCleanup }
    : undefined;
  const phoneTasks = phoneFilter === "done" ? filteredDone : filteredOpen;
  const toList = (page: "inbox" | "tasks") => {
    opened.current++;
    setReportId(undefined);
    clearTaskLink();
    setPhonePage(page);
    setPhoneChat(false);
  };
  const toChat = () => {
    opened.current++;
    setReportId(undefined);
    clearTaskLink();
    setPhoneChat(true);
  };
  const phoneList = !phoneChat;
  const toInbox = () => {
    if (!showsCards) return;
    toList("inbox");
  };
  // the url keeps the task and the card a remounted Inbox opens on; the phone page is this page's own state
  const openNotification = (url: string) => {
    setReportId(undefined);
    const q = new URL(url, window.location.href).searchParams;
    const id = q.get("task");
    const card = q.get("card");
    if (id) {
      showProgress();
      setTaskJump((jump) => jump + 1);
    }
    void navigate({ href: url });
    if (id) return;
    if (card && !showsCards) reportRef.current(card, true);
    else if (card) {
      opened.current++;
      setPhoneChat(false);
      setPhonePage("inbox");
      if (wide) {
        // an answered card opens alone, read only
        openCards({ id: card });
      }
    }
  };
  // a link in a reply opens like a notification does: the task or card in place, otherwise its page
  const openLink = useRef(openNotification);
  openLink.current = openNotification;
  const openInPage = useCallback((href: string) => openLink.current(href), []);
  const retry = () => {
    chat.retry();
    void tasksQ.refetch();
  };

  useNotificationToasts(openNotification);
  // a toast belongs to this page and desk
  useEffect(() => () => void toast.dismiss(), []);

  const askAboutTask = (task: Task) => {
    if (marksRead && finished(task))
      markTaskRead(reader, task.id, task.updated);
    // a task another desk asked for has no thread here: its title goes in the message instead (useComposer submit)
    attachTask(desk.id, {
      // a task nobody asked for through a desk is the user’s desk's, as the service reads it (taskOfDesk)
      id: task.asker === desk.id ? task.id : "",
      title: task.title,
    });
    if (wide) toChat();
    else flushSync(toChat);
    if (wide && !panel.roomy) {
      focusAfterPanel.current = true;
      panel.setOpen(false);
    } else {
      textarea.current?.focus({ preventScroll: true });
    }
  };
  // a card's Open card opens the card that waits on this person, as its notification does
  const openTaskCard = (t: Task) => {
    const a = waitingCards.find((x) => x.task === t.id);
    if (a) openNotification(`/factory?card=${encodeURIComponent(a.id)}`);
  };
  const taskRows: PanelContext["taskRows"] = (rows, cards) => (
    <TaskList
      tasks={rows.filter((t) => inDesk(taskLoop(t)))}
      onSelect={askAboutTask}
      waiting={waiting}
      cards={cards}
      onOpenCard={openTaskCard}
    />
  );
  const wide = useMedia(WIDE);
  const chatShown = wide || phoneChat;
  useTypeToChat(textarea, chatShown);
  const waitingOnYou = useWaitingOnYou().length;
  // the tasks with a card that waits on the viewer, shared cards included, as the one "waiting on you" count does
  const needsYou = unfiltered.filter(
    (t) =>
      !finished(t) &&
      openApprovals.some((a) => a.task === t.id && a.waits_on_you === true),
  ).length;
  // the wide viewer: the chat narrow on the left, the panel always open with Approvals first
  const split = showsCards && optionIn(layout, "cards", VIEWER_SPLIT);
  // the side chats open on this desk, by their ids; the page starts again on another desk
  const [sides] = useState(() => new SideChats(deskId));
  useEffect(() => () => sides.dropAll(), [sides]);
  const panel = useRightPanel(
    wide,
    {
      open: !!cards,
      close: () => setCards(null),
      show: () => review(),
      waiting: waitingOnYou,
      needsYou,
      progress: hasPanel(layout, "tasks") || !!linkedTaskId,
      split,
    },
    desk.id,
    sides,
  );
  const [taskJump, setTaskJump] = useState(0);
  const showProgress = () => {
    opened.current++;
    setReportId(undefined);
    if (wide) {
      if (!panel.roomy) setCards(null);
      panel.pick(PROGRESS);
      panel.setOpen(true);
    } else {
      setDrawer(false);
      setChatCard(undefined);
      setSideShown(false);
      setPhoneNote(null);
      setPhonePage("tasks");
      setPhoneChat(false);
    }
  };
  const showProgressNow = useRef(showProgress);
  showProgressNow.current = showProgress;
  useEffect(() => {
    if (linkedTaskId) showProgressNow.current();
  }, [linkedTaskId, wide]);
  useEffect(() => {
    if (
      linkedTaskId &&
      progressTask?.id === linkedTaskId &&
      marksRead &&
      finished(progressTask)
    ) {
      markTaskRead(reader, progressTask.id, progressTask.updated);
    }
  }, [linkedTaskId, marksRead, progressTask, reader]);
  const cardsInPanel = wide && panel.roomy;
  // A card link whose id no card has: an --fyi report's id, which ask --fyi prints and the factory links like a card's.
  // It opens the report in the Front desk chat, scrolled to and lit up;
  // an id nothing has says so instead of leaving an empty desk. A layout without cards asks here first, and a card's id
  // then changes nothing, as before.
  const openReport = (ts: string, cardsHidden = false) => {
    const at = ++opened.current;
    apiService.getFrontDeskReport(ts).then(
      (report) => {
        if (at !== opened.current) return;
        setCards(null);
        if (report.desk !== desk.id) {
          if (allDesks.some((d) => d.id === report.desk)) {
            // the page starts again on the report's desk, where the same link opens it in place
            void navigate({
              href: `${router.latestLocation.pathname}?card=${encodeURIComponent(ts)}`,
              replace: true,
            }).then(() => pickDesk(report.desk));
            return;
          }
          openNotification(`/factory?task=${encodeURIComponent(report.task)}`);
          return;
        }
        toChat();
        setReportId(report.id);
      },
      (err: unknown) => {
        if (at !== opened.current) return;
        if (cardsHidden && err instanceof ApiError && err.status === 404)
          return;
        toast(
          err instanceof ApiError && err.status === 404
            ? "Nothing has this link's id: no card or post. It may have been removed."
            : "Couldn't open that link. Try again.",
        );
      },
    );
  };
  const reportRef = useRef(openReport);
  reportRef.current = openReport;
  useCardLinkMissed(useCallback((ts: string) => reportRef.current(ts), []));
  // a card link opened in a new tab, or Approvals on another Factory page (?approvals): on a computer the cards open on
  // it; an answered one shows alone, read only
  const linkedOnLoad = useRef(
    from.get("card") ?? (from.has("approvals") ? "" : null),
  );
  useEffect(() => {
    const card = linkedOnLoad.current;
    // whether the layout has the cards panel is known once the saved layout is read; by then the viewer may have
    // opened something else, which the link then leaves alone
    if (!layoutSettled) return;
    if (opened.current) {
      linkedOnLoad.current = null;
      return;
    }
    if (card && !showsCards) {
      linkedOnLoad.current = null;
      reportRef.current(card, true);
      return;
    }
    if (!wide || card === null) return;
    linkedOnLoad.current = null;
    // a card opens among the open ones, or alone and read only once answered; Approvals opens on the waiting ones, as
    // the button does
    openCards({ id: card });
    // the request is done, so switching desks (which remounts this page) doesn't open them again
    if (!card) {
      const q = new URLSearchParams(router.latestLocation.searchStr);
      q.delete("approvals");
      void navigate({
        href: q.size ? `/factory?${q}` : "/factory",
        replace: true,
      });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- once, when the page knows its layout and that it is on a computer
  }, [wide, layoutSettled]);
  const { open: panelOpen, roomy, setOpen: setPanelOpen } = panel;
  // a note a reply names opens in the panel's Note tab, or on a phone as a page of its own; only the user’s notes open
  const admin = useStaff()?.gateAdmin;
  const [phoneNote, setPhoneNote] = useState<string | null>(null);
  const openNote = admin
    ? (path: string) => (wide ? panel.openNote(path) : setPhoneNote(path))
    : null;
  // posted files open in File preview beside the chat; a phone keeps its full-screen viewer
  const filesOpener = wide
    ? {
        open: panel.openFiles,
        shown: panelOpen ? panel.files?.key : undefined,
      }
    : null;
  // The panel's Side chat tab marks a running side chat at every width; a phone shows it in a drawer, or as the pill
  // above the input while the drawer is closed.
  const sideRunning = panel.sideChats.length > 0;
  const [sideShown, setSideShown] = useState(false);
  // a phone shows one side chat at a time: the one picked in its switcher, else the newest
  const [phoneSide, setPhoneSide] = useState<string | null>(null);
  const newSideChat = () => {
    setPhoneSide(panel.newSideChat());
    setSideShown(!wide);
  };
  // ⌥S opens a new side chat, unless its button is off; the physical key, since Option+S types ß on a Mac; also from
  // the chat field, where nothing gets typed; once per press, so a held key doesn't keep restarting it
  useHotkey("Alt+[KeyS]", newSideChat, {
    enabled: !chatDown,
    ignoreInputs: false,
    requireReset: true,
  });
  const panelBeside = panelOpen && roomy;
  // The wide viewer opens at chat 40%, viewer 60% each time it comes in (at load, back above 1100 px, or switched on),
  // unless the person sized its columns themselves: the group's own default doesn't apply when the columns switch on a
  // live page, and a window resize saves whatever it shows.
  const [panes] = useState(createResizableController);
  useEffect(() => {
    if (!panel.pinned || widePanesChosen()) return;
    const frame = requestAnimationFrame(() => {
      if (panes.getLayout().length === 2) panes.setLayout([40, 60]);
    });
    return () => cancelAnimationFrame(frame);
  }, [panel.pinned, panes]);

  const cardTasks = new Set(waiting.keys());
  const ctx: PanelContext = {
    desk,
    viewer,
    chat,
    reportId,
    catchup: ownDesk && catchup.data?.due ? catchup.data : undefined,
    dismissCatchup: () => qc.setQueryData(catchupKey, null),
    allDesks,
    mine,
    owner,
    switching,
    deskSwitch,
    approvals,
    cardTasks,
    openTaskCard,
    tasks,
    allTasks,
    otherDesk,
    wide,
    chatShown,
    toChat,
    toProgress: () => toList("tasks"),
    toInbox,
    running,
    needsYou,
    phoneChat,
    setPhoneChat,
    phoneList,
    // without the cards panel the phone has no Inbox page
    phonePage: showsCards ? phonePage : "tasks",
    phoneFilter,
    setPhoneFilter,
    phoneTasks,
    chatCard,
    setChatCard,
    drawer,
    setDrawer,
    searchInput,
    textarea,
    query,
    setQuery,
    tasksLoaded: !!tasksQ.data,
    tasksUpdating,
    tasksDown,
    filtering,
    filteredOpen,
    filteredDone,
    doneCount,
    doneExact,
    doneTotal,
    taskRows,
    progressTask: linkedTaskId === progressTask?.id ? progressTask : undefined,
    taskJump,
    progressShown: wide
      ? panel.open && panel.tab === PROGRESS
      : phoneList && phonePage === "tasks",
    askAboutTask,
    waiting,
    own,
    initialCard: from.get("card") ?? undefined,
    retry,
    openNotification,
    openInPage,
    openNote,
    phoneNote,
    setPhoneNote,
    filesOpener,
    panelOpen,
    setPanelOpen,
    newSideChat,
    sides,
    panes: panel.panes,
    closePane: panel.closeTab,
    phoneSide:
      panel.sideChats.find((p) => p.chat === phoneSide)?.chat ??
      panel.sideChats.at(-1)?.chat ??
      null,
    setPhoneSide,
    nameSideChat: panel.nameSideChat,
    sideRunning,
    sideShown,
    setSideShown,
    cards,
    setCards,
    cardsInPanel,
    approvalsPinned: panel.pinned,
    cardBox,
    // a card line opens its card as a link to it does: the Approvals panel beside the chat, the Inbox on a phone
    openApproval: (id) =>
      openNotification(`/factory?card=${encodeURIComponent(id)}`),
    cleanup,
    requestChanges,
    review,
    // The page starts again on the new desk; the address keeps it on the task list.
    pickPhoneDesk: (id) =>
      void navigate({
        href: `${router.latestLocation.pathname}?page=tasks`,
        replace: true,
      }).then(() => pickDesk(id, true)),
    placement: "sidebar",
    has: (id) => hasPanel(layout, id),
    renderSlot: (slot, placement = "sidebar") =>
      renderSlot(
        layout,
        slot,
        placement === ctx.placement ? ctx : { ...ctx, placement },
      ),
  };
  const { renderSlot: slot } = ctx;
  const progress = (placement: "phone" | "panel") => (
    <>
      {slot("left", placement)}
      {linkedTaskId && !hasPanel(layout, "tasks") ? (
        <Tasks ctx={{ ...ctx, placement }} options={{}} />
      ) : null}
    </>
  );
  const cardsWindow = cards && showsCards ? slot("right") : null;
  // One tree at every width, so crossing the breakpoint keeps the chat (and its draft) mounted.
  return (
    <CardDesk.Provider value={cardDesk}>
      <div
        className={cn(
          kxFonts,
          "fd-desktop flex h-dvh min-h-0 w-full md:bg-[var(--fd-chrome)] md:pb-[var(--fd-edge)] md:pr-[var(--fd-edge)]",
        )}
      >
        <ResizablePanelGroup
          className="fd-frame"
          orientation="horizontal"
          autoSaveId={PANE_LAYOUT_ID}
          storage={layoutStorage}
          controller={panes}
          // on a finished change only, so a drag let go with Esc (put back) is not a choice
          onLayoutCommit={(sizes, details) => {
            // only the person dragging or keying the handle between the chat and the viewer is their own choice; the
            // group laying itself out, a window resize and our own 40/60 are not
            if (
              panel.pinned &&
              sizes.length === 2 &&
              (details.reason === "drag" || details.reason === "step-key")
            )
              try {
                localStorage.setItem(WIDE_PANES_CHOSEN, "1");
              } catch {}
          }}
          pixelResize={{
            panels: 1 + Number(panelBeside),
            // in the wide viewer a window resize goes to the viewer rather than the chat
            flexibleIndex: panel.pinned ? 1 : 0,
          }}
        >
          <ResizablePanel
            key="chat"
            id={paneId("chat", panel.pinned)}
            // a share, not pixels: the group may not know its width yet when the wide viewer comes in
            defaultSize={panel.pinned ? "40%" : undefined}
            minSize={wide ? "360px" : "0px"}
          >
            <FileDrop
              page
              onFiles={(chosen) => addDraftFiles(desk.id, chosen)}
              as="main"
              className="flex h-full min-h-0 min-w-0 flex-1 flex-col"
            >
              {slot("top")}
              {slot("main-note")}
              {!phoneChat ? progress("phone") : null}
              {slot("main")}
            </FileDrop>
          </ResizablePanel>
          {panelBeside ? (
            <ResizableHandle
              key="panel-handle"
              aria-label="Resize the right panel"
            />
          ) : null}
          {panelBeside ? (
            <ResizablePanel
              key="release"
              id={paneId("release", panel.pinned)}
              defaultSize={panel.pinned ? undefined : "50%"}
              minSize={panel.pinned ? "55%" : "300px"}
              maxSize="75%"
            >
              <RightPanel
                panel={panel}
                sides={sides}
                approvals={cardsInPanel ? cardsWindow : null}
                progress={progress("panel")}
              />
            </ResizablePanel>
          ) : null}
        </ResizablePanelGroup>
        <Sheet
          // with the cards open below the panel's width they are a dialog, so the sheet stays shut under it
          open={panelOpen && !roomy && !cards}
          onOpenChange={(o) => {
            if (!o) setPanelOpen(false);
          }}
          onOpenChangeComplete={(isOpen) => {
            if (isOpen || !focusAfterPanel.current) return;
            focusAfterPanel.current = false;
            textarea.current?.focus({ preventScroll: true });
          }}
        >
          <SheetContent
            side="right"
            className="w-[384px] p-0 [&>button]:hidden"
          >
            <SheetTitle className="sr-only">Right panel</SheetTitle>
            <SheetDescription className="sr-only">
              Task progress, side chats and files
            </SheetDescription>
            <RightPanel
              panel={panel}
              sides={sides}
              progress={progress("panel")}
            />
          </SheetContent>
        </Sheet>
        {wide && !cardsInPanel ? cardsWindow : null}
        <Toaster
          position="top-center"
          // a phone held sideways is wider than the toaster's mobile cut-off but still has the phone's top bar
          offset={{ top: wide ? 56 : "calc(96px + env(safe-area-inset-top))" }}
          mobileOffset={{ top: "calc(96px + env(safe-area-inset-top))" }}
          // an open dialog turns pointer events off outside it; a toast stays pressable, for Undo
          toastOptions={{ style: { pointerEvents: "auto" } }}
        />
      </div>
    </CardDesk.Provider>
  );
}

/** A note on a phone: a page over everything, with its name and a round close button, as the notes viewer fills it. */
export function PhoneNote({
  path,
  onClose,
}: {
  path: string;
  onClose: () => void;
}) {
  return (
    <Dialog
      open
      closeOnOutsidePress={false}
      onOpenChange={(open) => !open && onClose()}
    >
      <DialogContent
        inline
        initialFocus="content"
        className="fd-desktop fixed inset-0 z-50 flex flex-col bg-background pt-[env(safe-area-inset-top)] pb-[env(safe-area-inset-bottom)]"
      >
        <div className="flex shrink-0 items-center gap-3 px-[var(--phone-gutter)] py-2">
          <DialogClose render={<RoundButton label="Close note" />}>
            <X strokeWidth={1.5} />
          </DialogClose>
          <DialogTitle className="min-w-0 flex-1 truncate text-[length:var(--phone-title)] font-semibold leading-tight">
            {noteName(path)}
          </DialogTitle>
        </div>
        <Suspense fallback={null}>
          <NoteViewer key={path} path={path} className="min-h-0 flex-1" />
        </Suspense>
      </DialogContent>
    </Dialog>
  );
}

/** The main chat on its own, as the ⌥S panel shows it beside another page: the same messages, asks and composer. */
function MainChatPane({
  desk,
  viewer,
  shown,
}: {
  desk: Desk;
  viewer: FrontDeskViewer;
  shown: boolean;
}) {
  const chat = useMainChat(desk, viewer);
  const mainVoice = useMainVoice(chat.deskId, () => {});
  const once = cardOnceFor(useFrontDeskLayout(desk, viewer) ?? DEFAULT_LAYOUT);
  const navigate = useNavigate();
  const openInPage = useCallback(
    (href: string) => void navigate({ href }),
    [navigate],
  );
  const textarea = useRef<HTMLTextAreaElement>(null);
  return (
    <FileDrop
      page
      onFiles={(chosen) => addDraftFiles(desk.id, chosen)}
      className="flex h-full min-h-0 flex-col"
    >
      <CardOnce.Provider value={once}>
        <div className="fd-voice-hide flex min-h-0 flex-1 flex-col">
          <ChatConversation
            chat={chat}
            shown={shown}
            onRetry={chat.retry}
            openInPage={openInPage}
          />
        </div>
      </CardOnce.Provider>
      <MainComposer
        mainVoice={mainVoice}
        textarea={textarea}
        waiting={chat.queued}
        busy={chat.busy}
        deskId={chat.deskId}
        desk={desk}
        viewer={viewer}
        down={chat.chatDown}
        reconnecting={chat.reconnecting}
        onSent={chat.setSent}
        onOpenChat={() => {}}
        floating={false}
      />
    </FileDrop>
  );
}

/** The main chat for the ⌥S panel on the other Factory pages (ChatPanel.tsx). */
export function MainChatPanel({ shown }: { shown: boolean }) {
  const { query, data, desk } = useCurrentDesk();
  if (!data || !desk)
    return query.isError ? (
      <Unavailable
        icon={Unplug}
        title="Front desks unavailable"
        text="Your desks"
        onRetry={query.refetch}
        className="flex-1"
      />
    ) : null;
  return (
    <MessageScrollerProvider key={desk.id} defaultScrollPosition="end">
      <MediaViewerProvider>
        <MainChatPane desk={desk} viewer={data.viewer} shown={shown} />
      </MediaViewerProvider>
    </MessageScrollerProvider>
  );
}

export default function FrontDesk() {
  const { query, data, desk } = useCurrentDesk();
  if (!data)
    return query.isError ? (
      <Unavailable
        icon={Unplug}
        title="Front desks unavailable"
        text="Your desks"
        onRetry={query.refetch}
      />
    ) : null;
  if (!desk) return null;
  return (
    <MessageScrollerProvider key={desk.id} defaultScrollPosition="end">
      <MediaViewerProvider>
        <Page desk={desk} viewer={data.viewer} />
      </MediaViewerProvider>
    </MessageScrollerProvider>
  );
}
