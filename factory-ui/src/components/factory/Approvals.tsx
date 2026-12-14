import { PHONE } from "@/lib/phone-media";
import { MediaPlayer } from "@/components/factory/MediaPlayer";
import { withPasskeyStepUp } from "@/hooks/use-passkey-step-up";
import { CardDesk, CardLoopBadge } from "./Loops";
import { cardLinkMissed } from "@/lib/report-link";
import {
  ChatCircle,
  Check,
  CheckCircle,
  Stack,
  X as XIcon,
} from "@phosphor-icons/react";
import { useHotkeys } from "@tanstack/react-hotkeys";
import { useNavigate, useRouter } from "@tanstack/react-router";
import {
  useIsMutating,
  useMutation,
  useQueries,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import {
  ArrowUpRight,
  ChevronDown,
  ChevronLeft,
  ChevronUp,
  ChevronRight,
  Clock,
  Lock,
  MessageSquare,
  MoreHorizontal,
  X,
  KeyRound,
} from "lucide-react";
import {
  type PointerEvent as ReactPointerEvent,
  type ComponentProps,
  createContext,
  Suspense,
  type RefObject,
  useCallback,
  useContext,
  type ReactNode,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { toast } from "sonner";
import {
  CardBox,
  CardChatPanel,
  chatUnread,
} from "@/components/factory/CardChat";
import {
  htmlFileQuery,
  HtmlPreview,
  pictureFileQuery,
} from "@/components/factory/HtmlPage";
import {
  PhoneOverlay,
  ResponsiveDialog,
  ResponsiveDialogClose,
  ResponsiveDialogContent,
  ResponsiveDialogDescription,
  ResponsiveDialogTitle,
  useDrawers,
  DrawerHead,
  PHONE_SHEET,
} from "@/components/factory/PhoneOverlay";
import { ShortcutTip } from "@/components/factory/ShortcutTip";
import { useMediaViewer, viewerItems } from "@/components/factory/MediaViewer";
import { ZoomBox, zoomWithin } from "@/components/factory/ZoomBox";
import {
  CardCommentContext,
  CommentToggle,
  commentable,
  useCardComments,
} from "@/components/factory/CardComments";
import { EmptyLine, ErrorLine } from "@/components/factory/Card";
import {
  HandedOverNote,
  useHandOverCard,
} from "@/components/factory/HandOverCard";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import { Drawer, DrawerContent } from "@/components/ui/drawer";
import {
  Menu,
  MenuContent,
  MenuItem,
  MenuSeparator,
  MenuTrigger,
} from "@/components/ui/menu";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import { Kbd } from "@/components/ui/kbd";
import { Skeleton } from "@/components/ui/skeleton";
import { Tab, Tabs } from "./ViewPicker";
import { handOff, inSafariWebApp } from "@/lib/external-links";
import {
  cardSent,
  putCardBack,
  rememberAnswer,
  rememberStepUp,
  takeCard,
  useAnsweredCards,
  useAnswersSaid,
  useOpenedStepUps,
} from "@/lib/answered-cards";
import { Toolbar, ToolbarButton } from "@ui-sdk/react/toolbar";
import { ApiError, apiService } from "@/lib/api";
import { useDashboardScope } from "@/lib/dashboard-scope";
import {
  type Approval,
  type ApprovalAnswer,
  type CardAnswer,
  type FrontDeskApprovals,
  approvalsKey,
  askLines,
  CARD_ANSWERS,
  cardHistoryKey,
  chatRoot,
  senderName,
  versionTag,
  taskImagePreviewUrl,
  taskImageUrl,
  drawnPageUrl,
  cardTitle,
} from "@/lib/front-desk";
import { useMedia } from "@/lib/use-media";
import { NAV_ICON } from "@/lib/nav-icons";
import { cn } from "@/lib/utils";
import { useKeysBackFromFrame } from "@/hooks/use-keys-back-from-frame";
import { useDashboardRead } from "@/lib/dashboard-query";
import { localTime } from "@/lib/time-zone";

import { lazyPart } from "@/lib/stale-deploy";

// An answer carries its card in the key, so a failed one's words come back with the card.
const answerKey = (id: string) => ["front-desk-answer", id] as const;

// How the card history names each answer once the service has it; a pick of a choice is an approval.
const ANSWERED: Record<ApprovalAnswer["kind"], CardAnswer> = {
  approve: "approved",
  choose: "approved",
  changes: "changes",
  done: "done",
  cancelled: "cancelled",
  backlog: "backlogged",
};

/** Close and File as an issue wait this long before they are sent, so a slip can be undone. */
const UNDO_MS = 5000;

/** The Close and File as an issue answers waiting out their Undo, by card: each sends its answer once. The card leaves the list
 * at once and Undo brings it back. Leaving the page (closing the tab, or the app going to the background on a phone, where it
 * may never run again) sends every waiting answer straight away, with keepalive so the request outlives the page; offline,
 * the send fails, says so and the card comes back. */
const held = new Map<string, () => void>();
let heldIds: readonly string[] = [];
const heldListeners = new Set<() => void>();
const setHeld = (id: string, send?: () => void) => {
  if (send) held.set(id, send);
  else held.delete(id);
  heldIds = [...held.keys()];
  for (const l of heldListeners) l();
};
export const useHeldIds = () =>
  useSyncExternalStore(
    (l) => {
      heldListeners.add(l);
      return () => heldListeners.delete(l);
    },
    () => heldIds,
    () => heldIds,
  );
/** Whether a card has an answer from this page, held for its Undo or sent: until that fails or is undone it takes no other. */
export function useCardLeaving(id?: string) {
  const waiting = useHeldIds();
  const answered = useAnsweredCards();
  return !!id && (waiting.includes(id) || answered.includes(id));
}
if (typeof window !== "undefined") {
  const flush = () => {
    for (const send of [...held.values()]) send();
  };
  window.addEventListener("pagehide", flush);
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "hidden") flush();
  });
}

/** Holds a card's answer for UNDO_MS behind an Undo toast, then sends it; the card stays out of the list until it is sent. */
function holdAnswer(
  answer: ReturnType<typeof useAnswer>,
  id: string,
  a: ApprovalAnswer,
  said: string,
) {
  if (held.has(id) || answer.isPending) return;
  let settled = false;
  const toastId = `held-${id}`;
  const settle = () => {
    if (settled) return false;
    settled = true;
    clearTimeout(timer);
    return true;
  };
  const send = () => {
    if (!settle()) return;
    toast.dismiss(toastId);
    // out of the held list once the send is under way, so the card never shows in between
    answer
      .mutateAsync(a)
      .catch(() => {})
      .finally(() => setHeld(id));
  };
  const timer = setTimeout(send, UNDO_MS);
  setHeld(id, send);
  toast(said, {
    id: toastId,
    duration: UNDO_MS,
    action: {
      label: "Undo",
      onClick: () => {
        if (settle()) setHeld(id);
      },
    },
  });
}

/** The number on the installed app's icon; a browser without badges, or one that refuses, stays as it was. */
async function setAppIconBadge(count: number) {
  if (!("setAppBadge" in navigator)) return;
  try {
    await (count ? navigator.setAppBadge(count) : navigator.clearAppBadge());
  } catch {
    // no permission, for one
  }
}

/** The cards waiting for this person, newest first; a failed read keeps the last list. */
/** Set where the approvals window is a panel beside the chat (the File viewer setting), not a dialog: its cards are named by a
 * heading, since a dialog title needs a dialog around it. */
const InPanel = createContext<RefObject<HTMLDivElement | null> | null>(null);
/** Whether a card's file, opened from the phone's Inbox, has the card's feedback box under it (the cards panel's option). */
const FeedbackBox = createContext(false);
function CardHeading(props: ComponentProps<"h2">) {
  if (useContext(InPanel)) return <h2 {...props} />;
  return <ResponsiveDialogTitle {...props} />;
}

const useApprovalsRead = () =>
  useDashboardRead(
    approvalsKey,
    (signal) => apiService.getFrontDeskApprovals(signal),
    true,
    { live: true },
  );

/** Whether the open cards have been read once, so "no card" can be told from "not known yet". */
export const useApprovalsLoaded = () => !!useApprovalsRead().data;

export function useApprovals(): Approval[] {
  const q = useApprovalsRead();
  const answered = useAnsweredCards();
  const waiting = useHeldIds();
  const all = q.data?.approvals ?? [];
  const open =
    answered.length || waiting.length
      ? all.filter((a) => !answered.includes(a.id) && !waiting.includes(a.id))
      : all;
  // Every read sets the number again, since a push may have changed it while the app was away. Nothing read yet leaves it.
  const count = open.filter(waitsOnYou).length;
  const read = q.dataUpdatedAt;
  useEffect(() => {
    if (read) void setAppIconBadge(count);
  }, [count, read]);
  return open;
}

const waitsOnYou = (a: Approval) => a.waits_on_you === true;

/** The open cards the service counts as waiting on the viewer: the one "waiting on you" number of every page and badge. */
export const useWaitingOnYou = () => useApprovals().filter(waitsOnYou);

/** Every card ever sent to the desk, read only while a link to a card that isn't open is being opened. */
function useCardHistory(on = true) {
  const { shown } = useContext(CardDesk);
  const q = useDashboardRead(
    cardHistoryKey,
    (signal) => apiService.getFrontDeskCardHistory(signal),
    on,
  );
  return q.data
    ? { ...q, data: { ...q.data, approvals: q.data.approvals.filter(shown) } }
    : q;
}

const stepUpPopups = new Map<string, Window>();
const STEP_UP_LABEL = "Approve on exe.dev";
const STEP_UP_PENDING = "Getting a fresh link…";

function useStepUp(card: Approval) {
  const opened = useOpenedStepUps();
  const qc = useQueryClient();
  const scope = useDashboardScope();
  const mutationKey = ["front-desk-step-up", card.id];
  const pending = useIsMutating({ mutationKey, exact: true }) > 0;
  const refresh = useMutation({
    mutationKey,
    mutationFn: async ({
      page,
      webApp,
    }: {
      page?: Window;
      webApp: boolean;
    }) => {
      const result = await apiService.refreshFrontDeskStepUp(card.id);
      if ("approved" in result && result.approved) {
        page?.close();
        rememberStepUp(card.id);
        cardSent(qc, scope.key, card.id);
        return;
      }
      if (
        !("url" in result) ||
        !/^https:\/\/exe\.dev(?:[/?#]|$)/.test(result.url)
      )
        throw new Error("Invalid exe.dev approval URL");
      if (webApp) handOff(result.url, webApp);
      else if (page && !page.closed) page.location.href = result.url;
      else return;
      rememberStepUp(card.id);
    },
    onError: (err, { page }) => {
      page?.close();
      if (err instanceof ApiError && err.status === 409) {
        void qc.invalidateQueries({
          queryKey: [...scope.key, ...approvalsKey],
        });
        void qc.invalidateQueries({
          queryKey: [...scope.key, ...cardHistoryKey],
        });
      }
      toast("Couldn't get a fresh exe.dev link. Try again.");
    },
  });
  if (!card.step_up) return undefined;
  return {
    waiting: opened.has(card.id),
    pending,
    open() {
      if (qc.isMutating({ mutationKey, exact: true })) return;
      const webApp = inSafariWebApp();
      if (webApp) {
        refresh.mutate({ webApp });
        return;
      }
      let page = stepUpPopups.get(card.id);
      if (page && !page.closed) {
        page.location.href = "about:blank";
        page.focus();
      } else {
        page =
          window.open(
            "about:blank",
            `exe-step-up-${card.id}`,
            "popup,width=480,height=720",
          ) ??
          window.open("about:blank", "_blank") ??
          undefined;
        if (!page) return;
        page.opener = null;
        stepUpPopups.set(card.id, page);
      }
      refresh.mutate({ page, webApp });
    },
  };
}

/** The words a sent answer leaves on its card's chat line. */
export function answerSaid(card: Approval, a: ApprovalAnswer) {
  switch (a.kind) {
    case "choose": {
      const i = (card.choices ?? []).findIndex((c) => c.letter === a.choice);
      return i < 0 ? "Answered" : `Chose ${i + 1}: ${card.choices?.[i].label}`;
    }
    case "approve":
      return `Approved: ${approveLabel(card)}`;
    case "done":
      return "Done";
    case "backlog":
      return "Filed as an issue";
    case "cancelled":
      return "Closed";
    case "changes":
      return "Changes requested";
  }
}

/** The phone card chat's answer chips: the primary filled, the rest soft. */
const PHONE_SOFT =
  "bg-foreground/[.08] text-foreground hover:bg-foreground/[.12] dark:bg-foreground/[.08]";
const PHONE_PRIMARY = "bg-foreground text-background hover:bg-foreground/90";

/** Sends one card's answer. */
export function useAnswer(approval: Approval) {
  const qc = useQueryClient();
  const scope = useDashboardScope();
  return useMutation({
    mutationKey: answerKey(approval.id),
    mutationFn: (a: ApprovalAnswer) =>
      withPasskeyStepUp(() =>
        apiService.answerFrontDeskApproval(approval.id, a),
      ),
    onMutate: () => takeCard(approval.id),
    onError: (err) => {
      if (approval.passkey && err instanceof ApiError && err.status === 400) {
        toast(err.message);
        return;
      }
      toast(
        err instanceof ApiError && err.status === 409
          ? "Already answered, for example in Slack."
          : "Couldn't send that answer. Try again.",
      );
    },
    onSettled: (_data, err, a) => {
      // the history shows its answer until the next read brings the service's own
      if (!err)
        qc.setQueryData<FrontDeskApprovals>(
          [...scope.key, ...cardHistoryKey],
          (d) =>
            d && {
              ...d,
              approvals: d.approvals.map((x) =>
                x.id === approval.id ? { ...x, answer: ANSWERED[a.kind] } : x,
              ),
            },
        );
      // answered here, or in Slack first (409): the post is gone whether or not the next read succeeds
      if (!err) rememberAnswer(approval.id, answerSaid(approval, a));
      else if (err instanceof ApiError && err.status === 409)
        rememberAnswer(approval.id, "Already answered");
      if (!err || (err instanceof ApiError && err.status === 409))
        cardSent(qc, scope.key, approval.id);
      else putCardBack(approval.id);
    },
  });
}

/** The card actions' icons (Phosphor, as in the navigation), one per answer. */
const ICON = {
  approve: Check,
  done: CheckCircle,
  reply: ChatCircle,
  backlog: Stack,
  cancel: XIcon,
} as const;

type Act = {
  icon: keyof typeof ICON;
  label: string;
  primary?: boolean;
  run: () => void;
};

/** Chat or a card action, with its shortcut and phone label. */
type Common = Act & {
  key: "R" | "B" | "X";
  hotkey: "[KeyR]" | "[KeyB]" | "[KeyX]";
  short: string;
};

function commonActions(
  a: Approval,
  answer: ReturnType<typeof useAnswer>,
  chat?: { run: () => void; label: string; short: string },
): Common[] {
  return [
    ...(chat
      ? [{ icon: "reply", key: "R", hotkey: "[KeyR]", ...chat } as const]
      : []),
    {
      icon: "backlog",
      label: "File as an issue",
      short: "Issue",
      key: "B",
      hotkey: "[KeyB]",
      run: () =>
        holdAnswer(
          answer,
          a.id,
          { kind: "backlog" },
          "Filed as an issue; a worker will pick it up",
        ),
    },
    {
      icon: "cancel",
      label: "Close",
      short: "Close",
      key: "X",
      hotkey: "[KeyX]",
      run: () => holdAnswer(answer, a.id, { kind: "cancelled" }, "Closed"),
    },
  ];
}

/** A desktop action: a small icon button whose name shows on hover. */
function IconAction({ act, busy }: { act: Act; busy: boolean }) {
  const Icon = ICON[act.icon];
  return (
    <Tooltip delay={300}>
      <TooltipTrigger
        render={
          <Button size="icon" variant={act.primary ? "default" : "outline"} />
        }
        aria-label={act.label}
        disabled={busy}
        onClick={act.run}
        className="size-[var(--fd-card-btn)] rounded-[var(--fd-radius-sm)]"
      >
        <Icon className="size-[var(--fd-card-icon)]!" aria-hidden="true" />
      </TooltipTrigger>
      <TooltipContent>{act.label}</TooltipContent>
    </Tooltip>
  );
}

/** The thin line between a card's own answers and the three every card has. */
function ActionsDivider({ className }: { className?: string }) {
  return (
    <span
      aria-hidden="true"
      className={cn("mx-1.5 h-5 w-px shrink-0 bg-border", className)}
    />
  );
}

function Actions({
  approval,
  answer,
  large = false,
  onRequestChanges,
}: {
  approval: Approval;
  answer: ReturnType<typeof useAnswer>;
  onRequestChanges: (approval: Approval) => void;
  /** The phone card: full-width named buttons and a row of quiet words. */
  large?: boolean;
}) {
  const stepUp = useStepUp(approval);
  const send = (a: ApprovalAnswer) => {
    if (stepUp) stepUp.open();
    else answer.mutate(a);
  };
  // a held Close or File as an issue takes every other answer away until it is sent or undone (the All list still shows it)
  const held = useCardLeaving(approval.id);
  const busy = answer.isPending || held;
  const share = useHandOverCard(approval, "h-[40px]");
  const own = cardOptions(approval).find((option) => option.n === undefined);
  const common = commonActions(approval, answer, {
    label: "Open chat",
    short: "Chat",
    run: () => onRequestChanges(approval),
  });
  // many answers open folded to the recommended one (FOLD_FROM), on the phone too; the button moves between the two
  // lines, so a keyboard press moves the focus on: opened, to the first answer, so Tab goes through the answers it
  // revealed; folded again, to the button
  const [opened, setOpened] = useState(false);
  const foldBox = useRef<HTMLDivElement>(null);
  const refocus = useRef(false);
  useEffect(() => {
    if (!refocus.current) return;
    refocus.current = false;
    // while an answer is on its way, the button keeps it
    const box = foldBox.current;
    (
      (opened &&
        box?.querySelector<HTMLButtonElement>(
          ".fd-answers .fd-answer:not([hidden]):not(:disabled)",
        )) ||
      box?.querySelector<HTMLButtonElement>(".fd-answer-more")
    )?.focus();
  }, [opened]);
  if (large) {
    const options = cardOptions(approval).map((o) => ({
      ...o,
      run: () => send(o.answer),
    }));
    const folds = options.length >= FOLD_FROM;
    const folded = folds && !opened;
    const fold = (
      <FoldToggle
        phone
        opened={opened}
        count={options.length}
        alone={!options.some((o) => o.primary)}
        onToggle={(hadFocus) => {
          refocus.current = hadFocus;
          setOpened((o) => !o);
        }}
      />
    );
    const request = common.find((c) => c.key === "R");
    const tucked = common.filter((c) => c !== request);
    return (
      <div className="flex flex-col gap-[var(--fd-answer-gap)]">
        {approval.changes_requested ? (
          <Badge variant="outline" className="w-fit gap-1 font-normal">
            <Clock className="h-3 w-3" aria-hidden="true" />
            Changes requested
          </Badge>
        ) : null}
        <HandedOverNote approval={approval} />
        <div
          ref={foldBox}
          className="fd-answer-fold"
          data-size="phone"
          data-folded={folded || undefined}
        >
          {stepUp && (stepUp.waiting || stepUp.pending) ? (
            <StepUpStatus
              open={stepUp.open}
              disabled={busy}
              pending={stepUp.pending}
            />
          ) : (
            <AnswerList
              phone
              disabled={busy}
              options={options}
              folded={folded}
            />
          )}
          <div className="fd-answer-row">
            {folded ? fold : null}
            {request ? (
              <Button
                variant="ghost"
                aria-label={request.label}
                disabled={busy}
                onClick={request.run}
                className="fd-answer-quiet"
              >
                {request.short}
              </Button>
            ) : null}
            <span className="fd-answer-space" />
            {folds && !folded ? fold : null}
            <Menu>
              <MenuTrigger
                disabled={busy}
                render={
                  <Button
                    variant="ghost"
                    aria-label="More answers"
                    className="fd-answer-quiet fd-answer-menu w-[var(--fd-answer-quiet)] px-0 text-muted-foreground"
                  />
                }
              >
                <MoreHorizontal aria-hidden="true" />
              </MenuTrigger>
              <MenuContent side="top" align="end" className="fd-menu w-52">
                {tucked.map((c) => (
                  <MenuItem
                    key={c.key}
                    onSelect={() => {
                      c.run();
                    }}
                    className={cn(
                      "fd-menu-row h-[40px]",
                      c.key === "X" &&
                        "text-destructive data-highlighted:text-destructive",
                    )}
                  >
                    {c.label}
                  </MenuItem>
                ))}
                {share.item}
              </MenuContent>
            </Menu>
            {share.dialog}
          </div>
        </div>
      </div>
    );
  }
  return (
    <div className="flex items-center gap-1.5">
      {approval.changes_requested ? (
        <Badge variant="outline" className="gap-1 font-normal">
          <Clock className="h-3 w-3" aria-hidden="true" />
          Changes requested
        </Badge>
      ) : (
        approval.choices?.map((c, i) => {
          const rec = approval.recommend === c.letter;
          return (
            <Button
              key={c.letter}
              size="sm"
              title={c.label}
              aria-label={`${i + 1}: ${c.label}`}
              variant={approval.recommend && !rec ? "outline" : "default"}
              className={cn(
                "h-[var(--fd-card-btn)] w-[var(--fd-card-btn)] rounded-[var(--fd-radius-sm)] px-0",
                rec && "bg-emerald-600 text-white hover:bg-emerald-500",
              )}
              disabled={busy}
              onClick={() => send({ kind: "choose", choice: c.letter })}
            >
              {i + 1}
            </Button>
          );
        })
      )}
      {stepUp && (stepUp.waiting || stepUp.pending) ? (
        <StepUpStatus
          open={stepUp.open}
          disabled={busy}
          pending={stepUp.pending}
        />
      ) : stepUp ? (
        <Button size="sm" disabled={busy} onClick={stepUp.open}>
          {STEP_UP_LABEL}
        </Button>
      ) : own ? (
        <IconAction
          act={{
            icon: own.answer.kind === "done" ? "done" : "approve",
            label: own.label,
            primary: true,
            run: () => send(own.answer),
          }}
          busy={busy}
        />
      ) : null}
      <ActionsDivider />
      {common.map((act) => (
        <IconAction key={act.icon} act={act} busy={busy} />
      ))}
    </div>
  );
}

/** A card's answer and when it came; "Open" while it has none. */
function AnswerLine({ card }: { card: Approval }) {
  const closedWell = card.answer === "approved" || card.answer === "done";
  return (
    <span className="flex items-center gap-1.5 text-xs text-muted-foreground max-md:text-[length:var(--phone-small)]">
      <span
        aria-hidden="true"
        className={cn(
          "size-1.5 shrink-0 rounded-full",
          !card.answer || card.answer === "changes"
            ? "bg-amber-500"
            : closedWell
              ? "bg-emerald-500"
              : "bg-muted-foreground/50",
        )}
      />
      <span className="font-medium text-foreground">
        {card.answer ? CARD_ANSWERS[card.answer] : "Open"}
      </span>
      {card.answered_at ? `· ${localTime(card.answered_at)}` : null}
    </span>
  );
}

/** How an answered card's top line words each answer, after who gave it, and alone when who is not known. */
const ANSWER_VERB: Record<CardAnswer, [string, string]> = {
  approved: ["approved", "Approved"],
  changes: ["asked for changes", "Changes requested"],
  done: ["marked it done", "Done"],
  investigate: ["asked to investigate", "Investigation requested"],
  cancelled: ["closed it", "Closed"],
  resolved: ["closed it", "Closed"],
  backlogged: ["filed it as an issue", "Filed as an issue"],
  replaced: ["replaced it", "Replaced"],
};

/** "You" for the person looking, otherwise the name of whoever answered. */
const whoAnswered = (sender: string, viewer?: string) =>
  viewer && senderName(sender) === senderName(viewer)
    ? "You"
    : senderName(sender);

/** Every version of an answered card's ask, oldest first, from the All list: the newest one it led to and that one's earlier
 * versions. */
function versionChain(card: Approval, cards: Approval[]): Approval[] {
  // every card linked to one already in the chain, either way: it replaced one, one replaced it, or one lists it as earlier
  const chain = new Map([[card.id, card]]);
  const linked = (c: Approval) =>
    (!!c.replaced_by && chain.has(c.replaced_by)) ||
    !!c.versions?.some((v) => chain.has(v.id)) ||
    [...chain.values()].some(
      (x) => x.replaced_by === c.id || x.versions?.some((v) => v.id === c.id),
    );
  for (let grew = true; grew; ) {
    grew = false;
    for (const c of cards)
      if (!chain.has(c.id) && linked(c)) {
        chain.set(c.id, c);
        grew = true;
      }
  }
  return [...chain.values()].sort((a, b) => Number(a.id) - Number(b.id));
}

/** The one line on top of an answered card: who answered, how and when, and the choice they picked; a replaced card links to
 * the newer version. Who comes only from the service's verified sender; an answer recorded without one says so. */
function AnsweredTop({
  card,
  cards,
  viewer,
  onOpen,
}: {
  card: Approval;
  cards: Approval[];
  viewer?: string;
  onOpen: (id: string) => void;
}) {
  const answer = card.answer ?? "approved";
  const newer = card.replaced_by
    ? cards.find((c) => c.id === card.replaced_by)
    : undefined;
  const newerName = newer?.version ? `v${newer.version}` : "the new version";
  const picked = card.choice
    ? card.choices?.find((c) => c.letter === card.choice)
    : undefined;
  const [verb, noun] = card.choice
    ? [`chose ${card.choice}`, `Chose ${card.choice}`]
    : ANSWER_VERB[answer];
  const lead =
    answer === "replaced"
      ? `Replaced by ${newerName}`
      : card.answered_by
        ? `${whoAnswered(card.answered_by, viewer)} ${verb}`
        : noun;
  const good = answer === "approved" || answer === "done";
  return (
    <div
      data-answered-top
      className="flex shrink-0 flex-wrap items-center gap-x-2 gap-y-1 border-b border-border bg-[var(--fd-bubble)] px-5 py-3 text-[length:var(--fd-t-15)] leading-5 max-md:px-[var(--phone-gutter)] max-md:text-[length:var(--phone-ui)]"
    >
      <span
        aria-hidden="true"
        className={cn(
          "size-2 shrink-0 rounded-full",
          good
            ? "bg-emerald-500"
            : answer === "changes"
              ? "bg-amber-500"
              : "bg-muted-foreground/60",
        )}
      />
      <b className="font-semibold">{lead}</b>
      {picked ? <span>{picked.label}</span> : null}
      {card.answered_at ? (
        <span className="text-muted-foreground">
          · {localTime(card.answered_at)}
        </span>
      ) : null}
      {card.answered_at && !card.answered_by && answer !== "replaced" ? (
        <span className="text-muted-foreground">
          · who answered was not recorded
        </span>
      ) : null}
      {newer ? (
        <button
          type="button"
          onClick={() => onOpen(newer.id)}
          className="ml-auto inline-flex items-center gap-1.5 font-medium text-sky-600 hover:underline dark:text-sky-400 max-md:ml-0"
        >
          Open {newerName}
          <ChevronRight className="size-4" aria-hidden="true" />
        </button>
      ) : null}
    </div>
  );
}

/** The place `to` lands on among `count` cards, wrapping past either end: one step right of the last is the first. */
export const wrapCard = (to: number, count: number) =>
  count > 0 ? ((to % count) + count) % count : 0;

/** ‹ 3 of 204 ›: the arrows that move between cards; they wrap around, so they only rest with one card. */
export function CardArrows({
  at,
  count,
  onStep,
  className,
}: {
  at: number;
  count: number;
  onStep: (to: number) => void;
  className?: string;
}) {
  return (
    <>
      <Button
        variant="ghost"
        size="icon"
        aria-label="Previous card"
        disabled={count <= 1}
        onClick={() => onStep(at - 1)}
        className={cn("text-muted-foreground", className)}
      >
        <ChevronLeft />
      </Button>
      <span className="text-[13px] tabular-nums text-muted-foreground max-md:text-[length:var(--phone-small)]">
        {at + 1} of {count}
      </span>
      <Button
        variant="ghost"
        size="icon"
        aria-label="Next card"
        disabled={count <= 1}
        onClick={() => onStep(at + 1)}
        className={cn("text-muted-foreground", className)}
      >
        <ChevronRight />
      </Button>
    </>
  );
}

/** An answered card on a phone, read only: the top line, its files or its chat, and the arrows. It has no answers to give. */
function AnsweredBody({
  card,
  cards,
  viewer,
  onOpen,
  nav,
}: {
  card: Approval;
  cards: Approval[];
  viewer?: string;
  onOpen: (id: string) => void;
  nav: ReactNode;
}) {
  const [chat, setChat] = useState(false);
  return (
    <>
      <AnsweredTop card={card} cards={cards} viewer={viewer} onOpen={onOpen} />
      <div className="relative min-h-0 flex-1 overflow-y-auto bg-white">
        {chat ? (
          <CardChatPanel approval={card} readOnly head={null} />
        ) : (
          <CardArtifact approval={card} />
        )}
      </div>
      <div className="flex shrink-0 items-center gap-2 border-t border-border px-[var(--phone-gutter)] py-2">
        {card.chat_at ? (
          <Button
            variant="secondary"
            onClick={() => setChat((c) => !c)}
            className="h-[var(--phone-btn)] gap-2 rounded-full px-4 text-[length:var(--phone-ui)]"
          >
            <MessageSquare className="size-4" aria-hidden="true" />
            {chat ? "Back to the card" : "Chat, read only"}
          </Button>
        ) : (
          <span className="flex items-center gap-1.5 text-[length:var(--phone-small)] text-muted-foreground">
            <Lock className="size-3.5" aria-hidden="true" />
            Read only
          </span>
        )}
        <div className="ml-auto flex items-center gap-1">{nav}</div>
      </div>
    </>
  );
}

/** One answered card in the Approvals window, read only: the top line, its files, and the bar with its versions and no answers.
 * It has no keys of its own, so nothing typed or pressed can answer it, even in a tab left open since. */
function AnsweredWindowCard({
  card,
  cards,
  viewer,
  onOpen,
  nav,
  close,
}: {
  card: Approval;
  cards: Approval[];
  viewer?: string;
  onOpen: (id: string) => void;
  nav: ReactNode;
  close: ReactNode;
}) {
  const chain = versionChain(card, cards);
  const title = cardTitle(card);
  return (
    <>
      <AnsweredTop card={card} cards={cards} viewer={viewer} onOpen={onOpen} />
      <div className="min-h-0 flex-1 overflow-y-auto">
        <CardArtifact approval={card} />
      </div>
      <div className="flex max-h-1/2 shrink-0 flex-wrap items-center gap-x-3 gap-y-1 overflow-y-auto px-2 py-3">
        <div className="flex items-center gap-1">{nav}</div>
        {chain.length > 1 ? (
          <VersionPicker versions={chain} value={card.id} onPick={onOpen} />
        ) : null}
        <CardHeading
          title={[title, contextLine(card)].filter(Boolean).join("\n")}
          className="min-w-40 flex-1 truncate text-[length:var(--fd-t-15)] font-medium leading-5"
        >
          {title}
        </CardHeading>
        <span className="flex items-center gap-1.5 text-[13px] text-muted-foreground">
          <Lock className="size-3.5" aria-hidden="true" />
          Answered, read only
        </span>
        <div className="flex items-center gap-1">{close}</div>
      </div>
    </>
  );
}

const phoneCardButton =
  "fd-press flex size-11 shrink-0 items-center justify-center rounded-full border border-border bg-muted text-foreground";

function PhoneCardHeader({
  onClose,
  place,
  children,
}: {
  onClose: () => void;
  place?: string;
  children?: ReactNode;
}) {
  const drag = useRef<{ id: number; x: number; y: number }>(null);
  return (
    <div
      className="grid shrink-0 select-none grid-cols-[1fr_auto_1fr] items-center gap-2 px-2 py-1 [touch-action:pan-x_pinch-zoom]"
      onPointerDown={(e) => {
        if (!e.isPrimary || e.button !== 0) return;
        drag.current = { id: e.pointerId, x: e.clientX, y: e.clientY };
        if (e.target instanceof Element)
          e.target.setPointerCapture(e.pointerId);
      }}
      onLostPointerCapture={() => {
        drag.current = null;
      }}
      onPointerUp={(e) => {
        const start = drag.current;
        if (!start || start.id !== e.pointerId) return;
        drag.current = null;
        const down = e.clientY - start.y;
        if (down > 80 && down > Math.abs(e.clientX - start.x)) onClose();
      }}
    >
      <button
        type="button"
        aria-label="Close"
        onClick={onClose}
        className={phoneCardButton}
      >
        <X className="size-[18px]" aria-hidden="true" />
      </button>
      <span className="text-[length:var(--phone-small)] tabular-nums text-muted-foreground">
        {place}
      </span>
      <div className="flex justify-end gap-2">{children}</div>
    </div>
  );
}

const phoneCardSurface =
  "fd-viewer relative flex size-full flex-col overflow-hidden rounded-[var(--phone-radius)] border border-border bg-[var(--phone-card)] shadow-[var(--phone-card-shadow)]";

/** One rounded surface. Its own page names the card, so the title isn't said again. */
function PhoneCard({
  approval: a,
  place,
  onClose,
  onRequestChanges,
}: {
  approval: Approval;
  place: string;
  onClose: () => void;
  onRequestChanges: (approval: Approval) => void;
}) {
  const answer = useAnswer(a);
  // Comment mode: only where the card's own page shows
  const comments = useCardComments(a, () => onRequestChanges(a));
  const canComment = !!a.explainer && commentable(a) && comments.ready;
  return (
    <div className={phoneCardSurface}>
      <PhoneCardHeader place={place} onClose={onClose}>
        {canComment ? (
          <CommentToggle phone on={comments.on} onToggle={comments.toggle} />
        ) : null}
      </PhoneCardHeader>
      {a.explainer ? (
        <>
          <div className="min-h-0 flex-1 overflow-y-auto">
            <CardCommentContext.Provider
              value={a.explainer && commentable(a) ? comments.context : null}
            >
              <CardArtifact approval={a} />
            </CardCommentContext.Provider>
          </div>
          {comments.tray}
        </>
      ) : (
        <CardTop approval={a} />
      )}
      {/* the header gives way first; up to nine long choices scroll rather than leave the card */}
      <div className="mt-auto max-h-[60%] shrink-0 overflow-y-auto p-[var(--phone-card-pad)] pt-3">
        <Actions
          approval={a}
          answer={answer}
          large
          onRequestChanges={onRequestChanges}
        />
      </div>
    </div>
  );
}

/** Takes a card link that led nowhere out of the address, so a reload or a later visit opens the cards as usual, and
 * hands its id to the page, which opens the report that has it or says nothing does. */
function useDropCardLink() {
  const router = useRouter();
  const navigate = useNavigate();
  return useCallback(
    (id?: string) => {
      // a window shown outside the page (no router) has no address to change
      if (!router) return;
      const { pathname, searchStr } = router.latestLocation;
      const q = new URLSearchParams(searchStr);
      // a link the address no longer names was left already: only the one still open goes on to its report
      if (id && q.get("card") === id) cardLinkMissed(id);
      if (!q.has("card")) return;
      q.delete("card");
      q.delete("chat");
      void navigate({
        href: q.size ? `${pathname}?${q}` : pathname,
        replace: true,
      });
    },
    [router, navigate],
  );
}

/** A link to an answered card on a phone: that one card, read only, over the Inbox; closing it shows the open cards. */
function LinkedPhoneCard({
  card,
  cards,
  viewer,
  onOpen,
  onClose,
}: {
  card: Approval;
  cards: Approval[];
  viewer?: string;
  onOpen: (id: string) => void;
  onClose: () => void;
}) {
  return (
    <PhoneOverlay
      open
      onClose={onClose}
      viewer
      title={cardTitle(card)}
      subtitle={[
        card.task ?? card.feature,
        versionTag(card),
        `sent ${localTime(card.at)}`,
      ]
        .filter(Boolean)
        .join(" · ")}
    >
      <AnsweredBody
        key={card.id}
        card={card}
        cards={cards}
        viewer={viewer}
        onOpen={onOpen}
        nav={null}
      />
    </PhoneOverlay>
  );
}

/** The phone's Inbox: swipe or use the arrow keys to move between
 * cards. The page sits below drawers and other popups. */
export function PhoneInbox({
  approvals,
  initialCard,
  viewer,
  onProgress,
  onClose,
  onRequestChanges,
  fileFeedback = false,
  onShown,
}: {
  approvals: Approval[];
  /** A feedback box under the card's file when opened in the viewer. */
  fileFeedback?: boolean;
  /** The zero-based place of the card on show. */
  onShown?: (at: number) => void;
  /** The card to show first: the one a tapped notification is about. */
  initialCard?: string;
  /** Who is looking, so an answer of theirs says "You". */
  viewer?: string;
  onProgress: () => void;
  onClose: () => void;
  onRequestChanges: (approval: Approval) => void;
}) {
  // The Inbox holds only the open cards. A link to an answered card shows that one card, read only, over it, decided once
  // on the first read; a link to a card that isn't there opens the Inbox as usual.
  // acted on only at a phone's width, where this Inbox is on screen; wider, the Approvals window opens the link. Decided once
  // at any width, after the first read, so a later resize never brings back a link already dealt with.
  const narrow = useMedia(PHONE);
  const [decided, setDecided] = useState(!initialCard);
  const [linkedId, setLinkedId] = useState<string>();
  const history = useCardHistory(!decided || !!linkedId);
  const linked = linkedId
    ? history.data?.approvals.find((c) => c.id === linkedId && c.answer)
    : undefined;
  const dropCardLink = useDropCardLink();
  // A failed read of the open cards is not an empty inbox.
  const openRead = useApprovalsRead();
  const openFailed = openRead.isError && !openRead.data;
  useEffect(() => {
    // decided once both reads are in, so a link to an earlier version finds its open successor
    if (decided || !history.isFetchedAfterMount) return;
    if (!openRead.data && !openRead.isError) return;
    setDecided(true);
    if (!narrow) return;
    const linked = history.data?.approvals.find((c) => c.id === initialCard);
    // a link to an earlier version of a card that still waits shows the waiting one
    const waiting = approvals.find(
      (a) =>
        a.id === initialCard || a.versions?.some((v) => v.id === initialCard),
    );
    if (waiting) setSelected(waiting.id);
    else if (linked?.answer) setLinkedId(linked.id);
    else if (!linked) {
      // a failed read keeps the link, so a reload tries it again
      if (history.isError) toast("Couldn't read the cards. Try again.");
      else dropCardLink(initialCard);
    }
  }, [
    decided,
    narrow,
    history,
    openRead,
    initialCard,
    approvals,
    dropCardLink,
  ]);
  const last = approvals.length - 1;
  // the card on screen is followed by id, so an answer or a new post elsewhere doesn't move it; once its own card is
  // answered, the carousel stays at the same place in the list, which shows the next one
  const [selected, setSelected] = useState(initialCard);
  const place = useRef(0);
  const found = approvals.findIndex((a) => a.id === selected);
  const at = found >= 0 ? found : Math.max(0, Math.min(place.current, last));
  place.current = at;
  // the card shown in an answered card's place is followed by its own id from then on; a link waits for its first read
  const shown = approvals[at]?.id;
  useEffect(() => {
    if (decided && shown && shown !== selected) setSelected(shown);
  }, [decided, shown, selected]);
  useEffect(() => {
    onShown?.(at);
  }, [at, onShown]);
  // the scroll position follows the card on screen: a step glides there, an answer or a new card moves it at once
  const rail = useRef<HTMLElement>(null);
  // the card an arrow is gliding to; scrolling on the way doesn't change the card until it gets there or a finger takes over
  const target = useRef<number>(undefined);
  const ids = approvals.map((a) => a.id).join();
  useLayoutEffect(() => {
    const el = rail.current;
    if (!el) return;
    if (target.current === at)
      el.scrollTo({ left: at * el.clientWidth, behavior: "smooth" });
    else if (Math.round(el.scrollLeft / el.clientWidth) !== at)
      el.scrollTo({ left: at * el.clientWidth, behavior: "instant" });
  }, [at, ids]);
  // a swipe settles on a card; following it by id keeps it on screen when cards come and go
  const follow = (el: HTMLElement) => {
    const i = Math.round(el.scrollLeft / el.clientWidth);
    if (target.current !== undefined) {
      if (i === target.current) target.current = undefined;
      return;
    }
    const id = approvals[i]?.id;
    if (id && id !== shown) {
      setDecided(true);
      setSelected(id);
    }
  };
  const step = (to: number) => {
    const next = wrapCard(to, approvals.length);
    if (next === at) return;
    target.current = next;
    setDecided(true);
    setSelected(approvals[next]?.id);
  };
  useHotkeys(
    [
      { hotkey: "ArrowLeft", callback: () => step(at - 1) },
      { hotkey: "ArrowRight", callback: () => step(at + 1) },
    ],
    { enabled: narrow && !linked, ignoreInputs: true },
  );
  useEffect(() => {
    if (!narrow || linked) return;
    const close = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !e.defaultPrevented && !e.isComposing)
        onClose();
    };
    const fromPage = (e: MessageEvent) => {
      const frame = document.activeElement;
      if (
        e.data?.frameEscape !== true ||
        !(frame instanceof HTMLIFrameElement) ||
        e.source !== frame.contentWindow ||
        !rail.current?.contains(frame) ||
        frame.closest("[inert]")
      )
        return;
      frame.dispatchEvent(
        new KeyboardEvent("keydown", {
          key: "Escape",
          bubbles: true,
          cancelable: true,
        }),
      );
    };
    window.addEventListener("keydown", close);
    window.addEventListener("message", fromPage);
    return () => {
      window.removeEventListener("keydown", close);
      window.removeEventListener("message", fromPage);
    };
  }, [narrow, linked, onClose]);
  const linkedCard =
    narrow && linked ? (
      <LinkedPhoneCard
        card={linked}
        cards={history.data?.approvals ?? []}
        viewer={viewer}
        onOpen={(id) => {
          // a newer version still waiting shows in the Inbox
          setLinkedId(id);
          setSelected(id);
        }}
        onClose={() => setLinkedId(undefined)}
      />
    ) : null;
  return (
    <div className="fixed inset-0 z-40 flex flex-col bg-background pt-[max(0.5rem,env(safe-area-inset-top))] pb-[max(0.5rem,env(safe-area-inset-bottom))] pl-[max(0.5rem,env(safe-area-inset-left))] pr-[max(0.5rem,env(safe-area-inset-right))] md:hidden">
      {linkedCard}
      {last < 0 ? (
        <div className={phoneCardSurface}>
          <PhoneCardHeader onClose={onClose} />
          <div className="flex flex-1 flex-col items-center justify-center gap-3 px-[var(--phone-gutter)]">
            {/* only a read that worked says nothing waits: before the first one lands, nothing is said */}
            {openFailed ? (
              <ErrorLine what="Cards" onRetry={openRead.refetch} />
            ) : openRead.data ? (
              <EmptyLine>Nothing waits on you.</EmptyLine>
            ) : null}
            <Button
              type="button"
              variant="ghost"
              onClick={onProgress}
              className="h-[var(--phone-btn)] rounded-full bg-muted px-4 text-[length:var(--phone-ui)] text-foreground hover:bg-muted"
            >
              See Progress
            </Button>
          </div>
        </div>
      ) : (
        <FeedbackBox.Provider value={fileFeedback}>
          <section
            ref={rail}
            aria-roledescription="carousel"
            aria-label="Cards"
            onTouchStart={() => {
              target.current = undefined;
            }}
            onWheel={() => {
              target.current = undefined;
            }}
            onScroll={(e) => follow(e.currentTarget)}
            className="flex min-h-0 flex-1 snap-x snap-mandatory overflow-x-auto overscroll-x-contain [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
          >
            {approvals.map((a, i) => (
              <div
                key={a.id}
                inert={i !== at}
                className="h-full w-full shrink-0 snap-center snap-always"
              >
                <PhoneCard
                  approval={a}
                  place={`${i + 1} of ${approvals.length}`}
                  onClose={onClose}
                  onRequestChanges={onRequestChanges}
                />
              </div>
            ))}
          </section>
        </FeedbackBox.Provider>
      )}
    </div>
  );
}

/** The top of a phone card. An HTML page shows its own header, edge to edge and in the dashboard's theme, cut where the
 * templates' header ends; it names the card. A picture or PDF shows its top with the title under it; a card with no file
 * shows its title and words. A click on a file opens every file of the card in the viewer. */
function CardTop({ approval: a }: { approval: Approval }) {
  const view = useMediaViewer();
  const feedback = useContext(FeedbackBox);
  const first = a.images.find(
    (i) => i.media !== "video" && i.media !== "audio",
  );
  const title = cardTitle(a);
  // a page fills its card down to the buttons, so no dark band shows under it
  const page = "relative min-h-0 w-full flex-1 overflow-hidden bg-white";
  if (a.drawn) {
    const url = drawnPageUrl(a.id);
    return (
      <HtmlPreview
        url={url}
        title={title}
        live
        className={page}
        onOpen={() =>
          view(
            [{ url, name: title, kind: "html" }],
            0,
            feedback && !a.answer ? <CardBox approval={a} /> : undefined,
          )
        }
        fallback={<CardWords approval={a} short />}
      />
    );
  }
  if (!first)
    return (
      // white down to the buttons, as a page fills its card
      <div className="min-h-0 flex-1 overflow-hidden bg-white">
        <TextCardPage
          approval={a}
          clamp
          badge={<CardLoopBadge approval={a} className="ml-auto" />}
        />
      </div>
    );
  const open = () => {
    const items = viewerItems(a.images);
    view(
      items,
      items.findIndex((v) => v.url === taskImageUrl(first.id)),
      feedback && !a.answer ? <CardBox approval={a} /> : undefined,
    );
  };
  const box =
    "relative aspect-[var(--phone-preview-ratio)] min-h-0 w-full shrink overflow-hidden";
  return first.media === "html" ? (
    <HtmlPreview
      url={taskImageUrl(first.id)}
      title={first.label}
      live
      className={page}
      onOpen={open}
      fallback={<CardWords approval={a} short />}
    />
  ) : (
    <>
      <button
        type="button"
        onClick={open}
        aria-label={`Open ${first.label}`}
        className={box}
      >
        <img
          // a new element per file, so a newer file is not left hidden by an older one's failure
          key={first.id}
          src={
            first.media === "pdf"
              ? taskImagePreviewUrl(first.id)
              : taskImageUrl(first.id)
          }
          alt=""
          draggable={false}
          // a file that can't load leaves the plain card colour, not a broken-image icon
          onError={(e) => {
            e.currentTarget.style.visibility = "hidden";
          }}
          ref={(el) => {
            if (el?.complete && !el.naturalWidth)
              el.style.visibility = "hidden";
          }}
          className="size-full object-cover object-top"
        />
      </button>
      <p className="line-clamp-2 shrink-0 px-[var(--phone-card-pad)] pt-3 text-[length:var(--phone-title)] font-semibold leading-snug">
        <CardLoopBadge approval={a} className="mr-2 align-middle" />
        {title}
      </p>
    </>
  );
}

/** A card's title and note in words, for when its page can't be drawn: the page is what names the card otherwise. */
function CardWords({
  approval: a,
  short = false,
}: {
  approval: Approval;
  /** In a small preview: the note cut to a few lines. */
  short?: boolean;
}) {
  return (
    <div className="max-w-prose">
      <p className="text-[length:var(--fd-text-body)] font-semibold">
        {cardTitle(a)}
      </p>
      {contextLine(a) ? (
        <p
          className={cn(
            "mt-1 whitespace-pre-wrap break-words text-[length:var(--fd-text-body)]",
            short && "line-clamp-4",
          )}
        >
          {contextLine(a)}
        </p>
      ) : null}
    </div>
  );
}

/** The card's text without its title and the lines the poster adds for Slack, as one line. */
function contextLine(a: Approval): string {
  const { headline, detail } = askLines(
    a.text
      .split("\n")
      .filter((l) => !/^(Recommended:|Attached in order)/.test(l.trim()))
      .join("\n"),
  );
  return a.title && a.title !== headline
    ? `${headline} ${detail}`.trim()
    : detail;
}

/** A card's choices by ⌥⇧ and the number's place on the keyboard: a plain number answers nothing, and ⌥ alone switches
 * the right panel's tabs. */
const DIGITS = [
  "Alt+Shift+[Digit1]",
  "Alt+Shift+[Digit2]",
  "Alt+Shift+[Digit3]",
  "Alt+Shift+[Digit4]",
  "Alt+Shift+[Digit5]",
  "Alt+Shift+[Digit6]",
  "Alt+Shift+[Digit7]",
  "Alt+Shift+[Digit8]",
  "Alt+Shift+[Digit9]",
] as const;

/** An image once it is read, or its address if reading failed; a calm block of the same size until then. */
function CardPicture({
  url,
  label,
  zoomable,
}: {
  url: string;
  label: string;
  zoomable: boolean;
}) {
  const { data, isPending } = useQuery(pictureFileQuery(url));
  if (isPending) return <Skeleton className="size-full rounded-none" />;
  return (
    <ZoomBox
      kind="image"
      url={data ?? url}
      title={label}
      zoomable={zoomable}
      buttons={false}
      fill
    />
  );
}

/** A card with no page of its own, drawn as a card page is (templates/artifacts/artifact.css): light in either theme, what
 * it is, its title in the serif, then its words. */
function TextCardPage({
  approval: a,
  clamp = false,
  badge,
}: {
  approval: Approval;
  /** On a phone card: the words cut to a few lines. */
  clamp?: boolean;
  /** Beside what it is, such as the loop or desk it came from. */
  badge?: ReactNode;
}) {
  return (
    <article className="min-h-full bg-white text-[#16171a] [color-scheme:light]">
      <div className="mx-auto max-w-[680px] px-5 pb-10 pt-8">
        <p className="flex items-center gap-1.5 text-sm text-[#5d6068]">
          <b className="font-semibold text-[#16171a]">
            {a.todo ? "To do" : "Decision"}
          </b>
          {badge}
        </p>
        <h2 className="mt-3 text-balance font-['Source_Serif_4',Georgia,serif] text-[length:var(--fd-card-title)] font-semibold leading-[1.12] tracking-[-0.01em]">
          {cardTitle(a)}
        </h2>
        {contextLine(a) ? (
          <p
            className={cn(
              "mt-3 whitespace-pre-wrap text-[length:var(--fd-t-17)] leading-[1.6] [overflow-wrap:anywhere]",
              clamp && "line-clamp-6",
            )}
          >
            {contextLine(a)}
          </p>
        ) : null}
      </div>
    </article>
  );
}

/** Everything a card attached, each file as tall as the dialog; its text when it has none. A click on a file opens nothing,
 * so the card's buttons stay in view. On desktop each image, PDF and page zooms by itself (ZoomBox). */
function CardArtifact({ approval: a }: { approval: Approval }) {
  const zoomable = !useDrawers();
  if (a.drawn)
    return (
      <div className="h-full overflow-y-auto">
        <ZoomBox
          kind="html"
          url={drawnPageUrl(a.id)}
          title={cardTitle(a)}
          zoomable={zoomable}
          buttons={false}
          outline={false}
          fallback={<TextCardPage approval={a} />}
        />
      </div>
    );
  if (!a.images.length) return <TextCardPage approval={a} />;
  return a.images.map((i) => {
    const url = taskImageUrl(i.id);
    return (
      <div key={i.id} className="h-full overflow-y-auto">
        {i.media === "html" || i.media === "pdf" ? (
          <ZoomBox
            kind={i.media}
            url={url}
            title={i.label}
            zoomable={zoomable}
            buttons={false}
            outline={false}
            fallback={<CardWords approval={a} />}
          />
        ) : i.media === "audio" ? (
          <MediaPlayer url={url} kind="audio" name={i.label} autoPlay={false} />
        ) : i.media === "video" ? (
          <video
            src={url}
            controls
            muted
            playsInline
            preload="metadata"
            aria-label={i.label}
            // the focus stays on the dialog, so the keys still work
            onMouseDown={(e) => e.preventDefault()}
            className="size-full"
          />
        ) : (
          <CardPicture url={url} label={i.label} zoomable={zoomable} />
        )}
      </div>
    );
  });
}

/** The card's Approve button text, naming the version once a card has several. */
const approveLabel = (a: Approval) => {
  const label = a.approve_label ?? "Approve";
  return a.versions?.length
    ? `${label} v${a.version ?? a.versions.length + 1}`
    : label;
};

/** v1, v2… to switch between an answered card's versions, by card id. */
function VersionPicker({
  versions,
  value,
  onPick,
}: {
  versions: { id: string; version?: number | null }[];
  value: string;
  onPick: (id: string) => void;
}) {
  return (
    <Tabs
      type="single"
      value={value}
      aria-label="Version"
      onValueChange={(v) => {
        if (v) onPick(v);
      }}
      className="shrink-0"
    >
      {versions.map((v, i) => (
        <Tab key={v.id} value={v.id}>
          v{v.version ?? i + 1}
        </Tab>
      ))}
    </Tabs>
  );
}

/** An earlier version's number: its own, else its place in the chain. */
const versionNumber = (a: Approval, v: { id: string; version?: number }) =>
  v.version ?? (a.versions ?? []).findIndex((x) => x.id === v.id) + 1;

/** A card's versions as one menu in its header, newest first, each with what it changed; nothing for a card with one
 * version. Answers act only on the newest, so an older one shows amber here and its answers stay off. */
function VersionMenu({
  approval: a,
  viewing,
  onView,
}: {
  approval: Approval;
  viewing?: string;
  onView: (id?: string) => void;
}) {
  const trigger = useRef<HTMLButtonElement>(null);
  const earlier = a.versions ?? [];
  if (!earlier.length) return null;
  const newest = a.version ?? earlier.length + 1;
  const all = [
    { id: a.id, version: newest, changes: a.changes ?? "a new version" },
    ...earlier
      .map((v, i) => ({
        id: v.id,
        version: versionNumber(a, v),
        changes: v.changes ?? (i === 0 ? "first version" : "a new version"),
      }))
      .reverse(),
  ];
  const shown = all.find((v) => v.id === (viewing ?? a.id)) ?? all[0];
  return (
    <Menu>
      <MenuTrigger
        render={
          <Button
            ref={trigger}
            variant="outline"
            size="sm"
            aria-label={`Version ${shown.version} of ${newest}`}
            className={cn(
              "h-7 shrink-0 gap-1 rounded-md px-2 text-[13px] font-normal tabular-nums text-muted-foreground",
              viewing &&
                "border-amber-500/40 bg-amber-500/15 text-amber-700 dark:text-amber-200",
            )}
          />
        }
      >
        v{shown.version}
        <ChevronDown className="size-3.5" aria-hidden="true" />
      </MenuTrigger>
      <MenuContent
        // a closed menu hands the keys back to the window, so ⌥⇧1-9, ⌘↵, R, B and X answer again
        finalFocus={() =>
          trigger.current?.closest<HTMLElement>(
            '[role="dialog"], [data-approvals]',
          )
        }
        align="end"
        className="fd-menu w-72"
      >
        {all.map((v) => (
          <MenuItem
            key={v.id}
            onSelect={() => onView(v.id === a.id ? undefined : v.id)}
            className={cn(
              "fd-menu-row items-start gap-3",
              v.id === shown.id && "bg-accent",
            )}
          >
            <span className="w-7 shrink-0 font-medium tabular-nums">
              v{v.version}
            </span>
            <span className="min-w-0 flex-1 text-muted-foreground">
              {v.changes}
            </span>
          </MenuItem>
        ))}
        <MenuSeparator />
        <p className="px-2 py-1.5 text-xs text-muted-foreground">
          Answers act on v{newest}; the chat carries over.
        </p>
      </MenuContent>
    </Menu>
  );
}

/** Zoom, in a card's ⋯ menu instead of buttons over its page (desktop); ⌘+, ⌘− and ⌘0 do the same. */
const ZOOM_ITEMS = [
  ["+", "Zoom in", "⌘+"],
  ["-", "Zoom out", "⌘−"],
  ["0", "Actual size", "⌘0"],
] as const;

/** A card's own answers as one grouped list: full-width rows of equal width,
 * left-aligned and wrapping, thin lines between them; the recommended one is the one filled row, said by its style alone.
 * A row's key shows only on hover or keyboard focus on a desktop pointer, and never on a phone. */
function AnswerList({
  options,
  disabled,
  phone = false,
  folded = false,
}: {
  options: (CardOption & { run: () => void; kbd?: ReactNode })[];
  disabled: boolean;
  phone?: boolean;
  /** Only the recommended row shows; the others wait for "N options" (FoldToggle), and their keys still answer. */
  folded?: boolean;
}) {
  if (!options.length) return null;
  return (
    <fieldset
      aria-label="Answers"
      data-size={phone ? "phone" : undefined}
      hidden={folded && !options.some((o) => o.primary)}
      className="fd-answers"
    >
      {options.map((o) => (
        <Button
          key={o.key}
          hidden={folded && !o.primary}
          variant={o.primary ? "default" : "ghost"}
          data-primary={o.primary || undefined}
          disabled={disabled}
          onClick={o.run}
          aria-label={
            o.n
              ? `${o.n}: ${o.label}${o.primary ? ", recommended" : ""}`
              : o.label
          }
          className="fd-answer"
        >
          {o.n ? (
            <span aria-hidden="true" className="fd-answer-n">
              {o.n}
            </span>
          ) : null}
          <span className="fd-answer-label min-w-0 flex-1 [overflow-wrap:anywhere]">
            {o.label}
          </span>
          {o.kbd && !phone ? o.kbd : null}
        </Button>
      ))}
    </fieldset>
  );
}

/** A card with this many answers or more opens them folded; fewer show as a list. */
const FOLD_FROM = 3;

/** Opens or folds a card's answers: "5 options" (on a phone "All 5", or "Choose from 5 options" when none is recommended)
 * while folded, "Fewer" while open. */
function FoldToggle({
  opened,
  count,
  alone,
  phone = false,
  onToggle,
}: {
  opened: boolean;
  count: number;
  /** No recommended row beside it: it takes the row and names the choice. */
  alone: boolean;
  phone?: boolean;
  /** Whether the button had the focus: pressed from the keyboard, not by a tap or click. */
  onToggle: (hadFocus: boolean) => void;
}) {
  const Icon = opened ? ChevronDown : ChevronUp;
  return (
    <Button
      variant="secondary"
      aria-expanded={opened}
      onClick={(e) => onToggle(document.activeElement === e.currentTarget)}
      // the focus stays where it was, so a dialog's own keys keep working
      onMouseDown={(e) => e.preventDefault()}
      data-alone={(alone && !opened) || undefined}
      className="fd-answer-more"
    >
      {opened
        ? "Fewer"
        : alone
          ? `Choose from ${count} options`
          : phone
            ? `All ${count}`
            : `${count} options`}
      <Icon aria-hidden="true" />
    </Button>
  );
}

/** One card in the Approvals window: its artifact, and under it its own answers as one grouped list numbered 1, 2, 3…, then
 * chat on decisions and the menu for File as an issue and Close on their own row. */
function WindowCard({
  approval: a,
  changing,
  onChanging,
  focused,
  nav,
  close,
  onReply,
}: {
  approval: Approval;
  changing: boolean;
  onChanging: (on: boolean) => void;
  /** Beside the chat: Reply names this card in the main chat's box, where the change is typed. */
  onReply?: (card: Approval) => void;
  /** Whether keys belong to the window: not on one of its buttons, where Enter presses that button, nor while anything
   * above it has focus. */
  focused: () => boolean;
  /** The bar's two ends: the card arrows and the way out. */
  nav: ReactNode;
  close: ReactNode;
}) {
  const answer = useAnswer(a);
  const share = useHandOverCard(a);
  // the card's file edited in place (a file at a pull request); its answers wait while an edit is not saved
  // Comment mode: a click on the page pins what was clicked; Send opens the chat beside the card with the lines
  const comments = useCardComments(a, () => {
    if (!onReply) onChanging(true);
  });
  const panelBox = useContext(InPanel);
  const zoomable = !useDrawers();
  // a held Close or File as an issue takes every other answer away until it is sent or undone (the All list still shows it)
  const held = useCardLeaving(a.id);
  const busy = answer.isPending || held;
  const stepUp = useStepUp(a);
  const send = (x: ApprovalAnswer) => {
    if (busy) return;
    if (stepUp) stepUp.open();
    else answer.mutate(x);
  };
  const chatting = changing;
  const [viewing, setViewing] = useState<string>();
  const old = a.versions?.find((v) => v.id === viewing);
  const picks = cardOptions(a).map((option) => ({
    ...option,
    run: () => send(option.answer),
  }));
  const common = commonActions(
    a,
    answer,
    onReply
      ? { label: "Reply", short: "Reply", run: () => onReply(a) }
      : {
          label: chatting ? "Close chat" : "Open chat",
          short: "Chat",
          run: () => onChanging(!chatting),
        },
  );
  const isChat = (c: Common) => c.key === "R";
  const unread = !chatting && !onReply && chatUnread(a);
  const primary = picks.find((p) => p.primary);
  useHotkeys(
    [
      ...picks.slice(0, DIGITS.length).map((p, i) => ({
        hotkey: DIGITS[i],
        callback: (e: KeyboardEvent) =>
          !e.repeat && focused() && !old && p.run(),
      })),
      ...common.map((c) => ({
        hotkey: c.hotkey,
        callback: (e: KeyboardEvent) =>
          !e.repeat && focused() && !busy && (isChat(c) || !old) && c.run(),
      })),
      ...(primary
        ? [
            {
              hotkey: "Mod+Enter" as const,
              callback: (e: KeyboardEvent) =>
                !e.repeat && focused() && !old && primary.run(),
            },
          ]
        : []),
    ],
    // a held key repeats; only the first press answers, so the next card is never answered by it; beside the chat the keys
    // are the panel's alone, so Enter, digits and letters elsewhere on the page are left alone
    { ignoreInputs: true, target: panelBox ?? undefined },
  );
  const title = cardTitle(a);
  // one grouped list of the card's own answers; ⌥⇧ and its number press one, ⌘↵ the recommended one
  const request = common.find((c) => c.key === "R");
  const quiet = common.filter((c) => c !== request);
  const requestButton = request && (
    <Button
      variant="ghost"
      disabled={busy}
      onClick={onReply ? request.run : undefined}
      className="fd-answer-quiet gap-2"
    >
      {request.label}
      {unread ? (
        <span
          role="img"
          aria-label="New reply"
          className="size-1.5 rounded-full bg-sky-500"
        />
      ) : null}
    </Button>
  );
  // each row's key, shown on hover or keyboard focus only
  const keyed = picks.map((p, i) => ({
    ...p,
    kbd: p.primary ? (
      <Kbd className="fd-answer-kbd">⌘↵</Kbd>
    ) : i < DIGITS.length ? (
      <Kbd className="fd-answer-kbd">⌥⇧{i + 1}</Kbd>
    ) : undefined,
  }));
  const bar = useRef<HTMLDivElement>(null);
  const page = useRef<HTMLDivElement>(null);
  // many answers open folded to the recommended one; the window shows one card at a time, keyed by card, so each card
  // opens folded again
  const [opened, setOpened] = useState(false);
  const folds = keyed.length >= FOLD_FROM;
  const folded = folds && !opened;
  // pressed from the keyboard too, it hands the keys back to the window, so ⌥⇧1-9 and ⌘↵ answer at once
  const fold = (
    <FoldToggle
      opened={opened}
      count={keyed.length}
      alone={!keyed.some((p) => p.primary)}
      onToggle={() => {
        setOpened((o) => !o);
        bar.current
          ?.closest<HTMLElement>('[role="dialog"], [data-approvals]')
          ?.focus();
      }}
    />
  );
  // a closed menu hands the keys back to the window, so ⌥⇧1-9, ⌘↵, R, B and X answer again
  const backToWindow = () =>
    bar.current?.closest<HTMLElement>('[role="dialog"], [data-approvals]');
  return (
    <>
      <div className="flex shrink-0 items-center gap-3 border-b border-border px-2 py-2">
        <div className="flex items-center">{nav}</div>
        <CardLoopBadge approval={a} />
        <CardHeading
          title={[title, contextLine(a), a.why].filter(Boolean).join("\n")}
          className={cn(
            "min-w-0 flex-1 text-center text-[length:var(--fd-t-15)] font-medium leading-5",
            // a card's own page may not name it, so its whole title shows
            a.explainer ? "text-balance [overflow-wrap:anywhere]" : "truncate",
          )}
        >
          {title}
        </CardHeading>
        {commentable(a) && comments.ready && !old ? (
          <CommentToggle on={comments.on} onToggle={comments.toggle} />
        ) : null}
        <VersionMenu approval={a} viewing={viewing} onView={setViewing} />
        {close ? <div className="flex items-center gap-1">{close}</div> : null}
      </div>
      <div className="flex min-h-0 flex-1 flex-col">
        <div ref={page} className="min-h-0 flex-1 overflow-y-auto">
          <CardCommentContext.Provider
            value={commentable(a) && !old ? comments.context : null}
          >
            <CardArtifact
              approval={
                old ? { ...a, images: old.images, drawn: undefined } : a
              }
            />
          </CardCommentContext.Provider>
        </div>
        {!old ? comments.tray : null}
        <div
          ref={bar}
          className="flex max-h-[60%] shrink-0 flex-col gap-[var(--fd-answer-gap)] overflow-y-auto border-t border-border bg-background p-3"
        >
          {old ? (
            <Button
              variant="ghost"
              onClick={() => setViewing(undefined)}
              className="fd-answer-quiet self-start text-amber-700 dark:text-amber-200"
            >
              Reading v{versionNumber(a, old)}. Back to v
              {a.version ?? (a.versions?.length ?? 0) + 1}
            </Button>
          ) : null}
          {a.changes_requested ? (
            <Badge variant="outline" className="gap-1 self-start font-normal">
              <Clock className="h-3 w-3" aria-hidden="true" />
              Changes requested
            </Badge>
          ) : null}
          <HandedOverNote approval={a} />
          <div className="fd-answer-fold" data-folded={folded || undefined}>
            {stepUp && (stepUp.waiting || stepUp.pending) ? (
              <StepUpStatus
                open={stepUp.open}
                disabled={busy || !!old}
                pending={stepUp.pending}
              />
            ) : (
              <AnswerList
                options={keyed}
                disabled={busy || !!old}
                folded={folded}
              />
            )}
            <div className="fd-answer-row">
              {folded ? fold : null}
              {requestButton && !onReply ? (
                <CollapsibleTrigger render={requestButton} />
              ) : (
                requestButton
              )}
              <span className="fd-answer-space" />
              {folds && !folded ? fold : null}
              <Menu>
                <MenuTrigger
                  disabled={busy}
                  render={
                    <Button
                      variant="ghost"
                      size="icon"
                      aria-label="More answers"
                      className="fd-answer-quiet fd-answer-menu w-9 px-0 text-muted-foreground"
                    />
                  }
                >
                  <MoreHorizontal aria-hidden="true" />
                </MenuTrigger>
                <MenuContent
                  finalFocus={backToWindow}
                  side="top"
                  align="end"
                  className="fd-menu w-56"
                >
                  {quiet.map((c) => (
                    <MenuItem
                      key={c.key}
                      onSelect={() => {
                        c.run();
                      }}
                      disabled={!!old}
                      className={cn(
                        "fd-menu-row",
                        c.key === "X" &&
                          "text-destructive data-highlighted:text-destructive",
                      )}
                    >
                      <span className="flex-1">{c.label}</span>
                      <Kbd>{c.key}</Kbd>
                    </MenuItem>
                  ))}
                  {share.item}
                  {zoomable &&
                  (old ?? a).images.some((i) => i.media !== "video") ? (
                    <>
                      <MenuSeparator />
                      {ZOOM_ITEMS.map(([key, label, hint]) => (
                        <MenuItem
                          key={key}
                          onSelect={() => zoomWithin(page.current, key)}
                          className="fd-menu-row"
                        >
                          <span className="flex-1">{label}</span>
                          <Kbd>{hint}</Kbd>
                        </MenuItem>
                      ))}
                    </>
                  ) : null}
                </MenuContent>
              </Menu>
            </div>
          </div>
          {share.dialog}
        </div>
      </div>
    </>
  );
}

/** Shows how many cards wait in the title bar and opens Approvals when there's a card to review. */
export function ApprovalsButton({
  count,
  onOpen,
}: {
  count: number;
  onOpen: () => void;
}) {
  // "Nothing waits on you" only from a read that worked: before the first read, or while the last one failed, nothing is said
  const read = useApprovalsRead();
  const loaded = !!read.data;
  const empty = loaded && !read.isError && count === 0;
  return (
    <span className="relative grid h-8 shrink-0 @max-[480px]/titlebar:w-16">
      {/* one always-exposed live region whose words change, so a screen reader hears the inbox become empty at any width;
          the visible words below are for the eye only */}
      <span role="status" className="sr-only">
        {empty ? "Nothing waits on you" : ""}
      </span>
      <span
        aria-hidden="true"
        data-blockers={empty ? 0 : undefined}
        className={cn(
          "flex items-center gap-1.5 whitespace-nowrap px-2 text-xs text-muted-foreground @max-[480px]/titlebar:hidden",
          !empty && "invisible",
        )}
      >
        <Check
          weight="bold"
          className="size-[var(--fd-icon)] text-emerald-500"
          aria-hidden="true"
        />
        Nothing waits on you
      </span>
      {loaded && count > 0 ? (
        <ShortcutTip
          label="Approvals"
          keys={["⌥", "A"]}
          className="absolute inset-y-0 right-0 flex"
        >
          <Button
            type="button"
            variant="ghost"
            size="sm"
            aria-label={`Approvals, ${count} waiting`}
            onClick={onOpen}
            data-blockers={count}
            className="gap-1.5 rounded-[var(--fd-radius-sm)] px-2 text-foreground hover:text-foreground [&_svg]:size-[var(--fd-icon)]"
          >
            <NAV_ICON.inbox aria-hidden />
            <span>
              <span className="tabular-nums">{count}</span>
              <span className="@max-[480px]/titlebar:hidden">
                {" "}
                waiting on you
              </span>
            </span>
          </Button>
        </ShortcutTip>
      ) : null}
    </span>
  );
}

/** Desktop Approvals: every open card in one large dialog, one at a time, the artifact above a single bar. ← → move, the
 * ⌥⇧ and a number answer, ⌘↵ takes the recommendation and Esc closes; after an answer the next card comes up, and the last one
 * closes the dialog. */
export function ApprovalsWindow({
  approvals,
  initialCard,
  initialChat = false,
  viewer,
  open,
  onOpenChange,
  inPanel = false,
  onShow,
  onReply,
}: {
  approvals: Approval[];
  /** Beside the chat: the open card on screen, or none, so the panel reopens on it. It never names the card in the
   * chat's box; only Reply does. */
  onShow?: (card: Approval | undefined) => void;
  /** Beside the chat: Reply on a card names it in the main chat's box. */
  onReply?: (card: Approval) => void;
  /** In the File viewer beside the chat, not a dialog: the same cards, answers and keys, the chat under the card. */
  inPanel?: boolean;
  /** The card to show first, from the link that opened it. */
  initialCard?: string;
  /** Open the chat beside that card from another panel. */
  initialChat?: boolean;
  /** Who is looking, so an answer of theirs says "You". */
  viewer?: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  // Only the open cards show. A link to a card that isn't open shows that one card, read only, once it is read among every
  // card sent; a link to an open one shows it among the open ones.
  const openFor = (id?: string) =>
    approvals.find((a) => a.id === id || a.versions?.some((v) => v.id === id));
  const isOpen = (id: string) => !!openFor(id);
  const [linkedId, setLinkedId] = useState(() =>
    initialCard && !isOpen(initialCard) ? initialCard : undefined,
  );
  const history = useCardHistory(open && !!linkedId);
  // a link may name a report (an --fyi or a report line) rather than a card: asked about at once, so it opens its report
  // without waiting for every card ever sent to be read (thousands on an admin's desk)
  const linkReport = useQuery({
    queryKey: ["front-desk-link-report", linkedId],
    queryFn: () => apiService.getFrontDeskReport(linkedId ?? ""),
    enabled: open && !!linkedId,
    retry: false,
    staleTime: Number.POSITIVE_INFINITY,
  });
  const openRead = useApprovalsRead();
  const linkedRead = linkedId
    ? history.data?.approvals.find((c) => c.id === linkedId)
    : undefined;
  const linked = linkedRead?.answer ? linkedRead : undefined;
  const list = linked ? [linked] : approvals;
  // every open card's files are read ahead and stay cached while it is open, so opening and moving are instant
  useQueries({
    queries: approvals
      .flatMap((a) => a.images)
      .filter((i) => i.media !== "video" && i.media !== "pdf")
      .map((i) =>
        i.media === "html"
          ? htmlFileQuery(taskImageUrl(i.id))
          : pictureFileQuery(taskImageUrl(i.id)),
      ),
  });
  const last = list.length - 1;
  // followed by id like the phone deck, so an answered card's place goes to the next one
  const [selected, setSelected] = useState(initialCard);
  const place = useRef(0);
  // a card's new version takes its place among the open ones
  const found = list.findIndex(
    (a) => a.id === selected || a.versions?.some((v) => v.id === selected),
  );
  const at = found >= 0 ? found : Math.max(0, Math.min(place.current, last));
  place.current = at;
  // a linked card not read yet shows nothing, never another card in its place
  const linkPending = !!linkedId && !linked;
  const card = linkPending ? undefined : list[at];
  const answered = !!card?.answer;
  // the card on screen stays put when a new one arrives above it
  useEffect(() => {
    if (card && card.id !== selected) setSelected(card.id);
  }, [card, selected]);
  // the card whose text box or chat is open, by what stays the same from one of its versions to the next; a reply the
  // bell led here shows at once
  const [changing, setChanging] = useState(() => {
    const first = openFor(initialCard);
    // beside the chat a card has no chat of its own: changes go in the main chat
    return !inPanel && first && (initialChat || chatUnread(first))
      ? chatRoot(first)
      : undefined;
  });
  const box = useRef<HTMLDivElement>(null);
  const focused = () => document.activeElement === box.current;
  // a link to a card that turns out to be open shows it among the open ones, as Approvals does, with an unread chat open
  const linkedOpen = !!linkedId && isOpen(linkedId);
  useEffect(() => {
    if (!linkedOpen) return;
    const first = openFor(linkedId);
    setLinkedId(undefined);
    setSelected(linkedId);
    if (first && !inPanel && chatUnread(first)) setChanging(chatRoot(first));
  }, [linkedOpen, linkedId, approvals, inPanel]);
  const step = (to: number) => {
    const next = list[wrapCard(to, list.length)];
    if (next) setSelected(next.id);
    // not left on an arrow, where Enter would press it too
    box.current?.focus();
  };
  useHotkeys(
    [
      { hotkey: "ArrowLeft", callback: () => focused() && step(at - 1) },
      { hotkey: "ArrowRight", callback: () => focused() && step(at + 1) },
    ],
    { enabled: open, ignoreInputs: true, target: inPanel ? box : undefined },
  );
  // the answered card's button or the closed text box is gone, so the window takes focus back
  const isChanging = !!card && !answered && changing === chatRoot(card);
  // an answered card shows what was said beside it, read only
  const readChat = answered && !!card.chat_at;
  const chatting = isChanging || readChat;
  const shown = isChanging ? undefined : card?.id;
  const showing = card && !answered ? card : undefined;
  const onShowRef = useRef(onShow);
  onShowRef.current = onShow;
  useEffect(() => {
    onShowRef.current?.(showing);
  }, [showing]);
  useEffect(() => () => onShowRef.current?.(undefined), []);
  useEffect(() => {
    const el = box.current;
    if (shown && el && !el.contains(document.activeElement)) el.focus();
  }, [shown]);
  useKeysBackFromFrame(box);
  // a failed answer brings its card back, so the window closes only once nothing is on its way; it closes after the last
  // card on screen is answered, and opened with none it says nothing waits
  const sending = useIsMutating({ mutationKey: ["front-desk-answer"] });
  const hadCard = useRef(false);
  if (card) hadCard.current = true;
  useEffect(() => {
    if (open && !card && !sending && hadCard.current && !linkPending)
      onOpenChange(false);
  }, [open, card, sending, linkPending, onOpenChange]);
  // a link to a card that isn't there, once the cards are read afresh, opens the open ones as usual
  const linkMissing =
    linkPending &&
    !linkedOpen &&
    (linkReport.isSuccess ||
      // the card history decides only once the report lookup has answered too, so a failed history read never beats a
      // report still on its way
      (!linkReport.isPending &&
        history.isFetchedAfterMount &&
        (history.isError || !!openRead.data)));
  const dropCardLink = useDropCardLink();
  useEffect(() => {
    if (!linkMissing) return;
    setLinkedId(undefined);
    setSelected(undefined);
    // a failed read keeps the link, so a reload tries it again
    if (history.isError && !linkReport.isSuccess)
      toast("Couldn't read the cards. Try again.");
    else dropCardLink(linkedId);
  }, [
    linkMissing,
    linkedId,
    history.isError,
    linkReport.isSuccess,
    dropCardLink,
  ]);
  // a card link opens its card once: as soon as the card it names shows, the address lets go of it, so a reload (after
  // answering it, say) shows the waiting cards rather than that card again
  const linkShown = useRef(false);
  useEffect(() => {
    if (linkShown.current || !initialCard || !card) return;
    if (
      card.id !== initialCard &&
      !card.versions?.some((v) => v.id === initialCard)
    )
      return;
    linkShown.current = true;
    dropCardLink();
  }, [card, initialCard, dropCardLink]);
  const nav = (
    <>
      <CardArrows
        at={at}
        count={list.length}
        onStep={step}
        className="size-8"
      />
    </>
  );
  const closeX = (
    <Button
      variant="ghost"
      size="icon"
      aria-label="Close"
      onClick={inPanel ? () => onOpenChange(false) : undefined}
      className="size-8 text-muted-foreground"
    >
      <X />
    </Button>
  );
  const closeButton = (
    <>
      <Kbd>Esc</Kbd>
      {inPanel ? closeX : <ResponsiveDialogClose render={closeX} />}
    </>
  );
  // in the File viewer, Esc in the text box or the chat closes that, as in the dialog; anywhere else in the cards it closes them
  useHotkeys(
    [
      {
        hotkey: "Escape",
        callback: () => {
          if (isChanging) setChanging(undefined);
          else onOpenChange(false);
        },
      },
    ],
    { enabled: inPanel && open, ignoreInputs: false, target: box },
  );
  const body = (
    <Collapsible
      className="contents"
      open={chatting}
      onOpenChange={(next) =>
        setChanging(next && card ? chatRoot(card) : undefined)
      }
    >
      {card && answered ? (
        <div className="flex min-h-0 min-w-0 flex-1 flex-col">
          <AnsweredWindowCard
            key={card.id}
            card={card}
            cards={history.data?.approvals ?? list}
            viewer={viewer}
            onOpen={(id) => {
              // another version: read only when answered, among the open ones when it still waits
              setLinkedId(id);
              setSelected(id);
              box.current?.focus();
            }}
            nav={nav}
            close={readChat ? null : closeButton}
          />
        </div>
      ) : card ? (
        <div className="flex min-h-0 min-w-0 flex-1 flex-col">
          <WindowCard
            key={card.id}
            approval={card}
            changing={isChanging}
            onChanging={(on) => setChanging(on ? chatRoot(card) : undefined)}
            onReply={inPanel ? onReply : undefined}
            focused={focused}
            nav={nav}
            close={chatting ? null : closeButton}
          />
        </div>
      ) : linkPending ? (
        <p className="flex flex-1 items-center justify-center pb-12 text-sm text-muted-foreground">
          Opening the link…
        </p>
      ) : (
        <div className="flex min-h-0 flex-1 flex-col">
          <div className="flex shrink-0 items-center gap-1 px-2 py-2">
            <CardHeading className="sr-only">Approvals</CardHeading>
            <div className="ml-auto flex items-center gap-1">{closeButton}</div>
          </div>
          <p
            data-approvals-empty
            className="flex flex-1 items-center justify-center pb-12 text-sm text-muted-foreground"
          >
            {openRead.data
              ? "Nothing waiting."
              : openRead.isError
                ? "Couldn't read the cards. Try again."
                : null}
          </p>
        </div>
      )}
      {card ? (
        <CollapsibleContent
          data-card-chat
          className={
            inPanel
              ? "h-[45%] shrink-0 border-t border-border"
              : "w-[var(--fd-card-chat)] shrink-0 border-l border-border max-lg:h-2/5 max-lg:w-full max-lg:border-l-0 max-lg:border-t"
          }
        >
          <CardChatPanel
            key={readChat ? card.id : chatRoot(card)}
            approval={card}
            autoFocus={!readChat}
            readOnly={readChat}
            head={
              <div className="flex shrink-0 items-center gap-2.5 border-b border-border py-3 pl-5 pr-3">
                <div className="min-w-0 flex-1">
                  <p className="text-[length:var(--fd-t-15)] font-medium leading-5">
                    Changes
                  </p>
                  <p className="truncate text-xs text-muted-foreground">
                    {readChat ? "Read only." : "With the worker on this card"}
                  </p>
                </div>
                {readChat ? (
                  closeButton
                ) : (
                  <>
                    <Kbd>Esc</Kbd>
                    <Button
                      variant="ghost"
                      size="icon"
                      aria-label="Close chat"
                      onClick={() => setChanging(undefined)}
                      className="size-8 text-muted-foreground"
                    >
                      <X />
                    </Button>
                  </>
                )}
              </div>
            }
          />
        </CollapsibleContent>
      ) : null}
    </Collapsible>
  );
  if (inPanel)
    return (
      <InPanel.Provider value={box}>
        <section aria-label="Approvals" className="contents">
          <div
            ref={box}
            tabIndex={-1}
            data-approvals
            aria-describedby="approvals-keys"
            className="flex h-full min-h-0 flex-col outline-none"
          >
            <p id="approvals-keys" className="sr-only">
              One card at a time: arrows move, ⌥⇧ and a number answer, ⌘↵ takes
              the recommendation.
            </p>
            {body}
          </div>
        </section>
      </InPanel.Provider>
    );
  return (
    <ResponsiveDialog
      open={open && !linkPending}
      onOpenChange={(next, details) => {
        if (details.reason === "escape-key" && isChanging) {
          details.cancel();
          setChanging(undefined);
          return;
        }
        onOpenChange(next);
      }}
    >
      <ResponsiveDialogContent
        ref={box}
        initialFocus="content"
        className={cn(
          "flex h-[var(--fd-approvals-height)] max-w-none gap-0 overflow-hidden rounded-[var(--fd-radius-lg)] border-0 p-0 outline-none sm:rounded-[var(--fd-radius-lg)] [&>button:last-child]:hidden",
          // the window widens for the chat, so the proposal stays readable
          chatting
            ? "w-[var(--fd-approvals-chat-width)] flex-row max-lg:flex-col"
            : "w-[var(--fd-approvals-width)] flex-col",
        )}
        drawerClassName={chatting ? "flex-row max-lg:flex-col" : undefined}
      >
        <ResponsiveDialogDescription className="sr-only">
          One card at a time: arrows move, ⌥⇧ and a number answer, ⌘↵ takes the
          recommendation.
        </ResponsiveDialogDescription>
        {body}
      </ResponsiveDialogContent>
    </ResponsiveDialog>
  );
}

const SHEET_HEIGHT = 340;
const SHEET_LOW = 230;
const SHEET_MIN = 180;
const sheetMax = () => window.innerHeight * 0.8;

/** Card chat on a phone: the proposal stays above, the chat is a sheet below it that drags up and down, and the answers are at
 * the top. A new version lowers the sheet, so it can be read. */
function PhoneCardChatBody({ approval: a }: { approval: Approval }) {
  const answer = useAnswer(a);
  const stepUp = useStepUp(a);
  const [viewing, setViewing] = useState<string>();
  const old = a.versions?.find((v) => v.id === viewing);
  const [height, setHeight] = useState(SHEET_HEIGHT);
  // a drag only moves the sheet (a transform); on release it takes the nearest rest, or the next one a flick points to,
  // and springs there
  const sheet = useRef<HTMLDivElement>(null);
  const frame = useRef(0);
  useEffect(() => () => cancelAnimationFrame(frame.current), []);
  const drag = useRef<{
    y: number;
    /** the sheet's drawn height when grabbed; the transform is measured from it */
    base: number;
    from: number;
    to: number;
    at: number;
    speed: number;
  }>(undefined);
  const still = () => {
    drag.current = undefined;
    cancelAnimationFrame(frame.current);
    if (sheet.current) {
      sheet.current.style.transition = "";
      sheet.current.style.translate = "";
    }
  };
  const grab = (e: ReactPointerEvent<HTMLDivElement>) => {
    const el = sheet.current;
    if (!el) return;
    e.currentTarget.setPointerCapture(e.pointerId);
    cancelAnimationFrame(frame.current);
    // caught mid-spring: from where it shows, not where it is going
    const offset =
      Number.parseFloat(getComputedStyle(el).translate.split(" ")[1]) || 0;
    el.style.transition = "";
    el.style.translate = `0 ${offset}px`;
    // its drawn height, which 80dvh can hold below the one asked for on a short screen
    const base = el.offsetHeight;
    const from = base - offset;
    drag.current = {
      y: e.clientY,
      base,
      from,
      to: from,
      at: e.timeStamp,
      speed: 0,
    };
  };
  const move = (e: ReactPointerEvent<HTMLDivElement>) => {
    const d = drag.current;
    if (!d || !sheet.current) return;
    const to = Math.max(
      SHEET_MIN,
      Math.min(sheetMax(), d.from + d.y - e.clientY),
    );
    d.speed = (to - d.to) / Math.max(1, e.timeStamp - d.at);
    d.to = to;
    d.at = e.timeStamp;
    sheet.current.style.translate = `0 ${d.base - to}px`;
  };
  const settle = (e: ReactPointerEvent<HTMLDivElement>) => {
    const d = drag.current;
    const el = sheet.current;
    drag.current = undefined;
    if (!d || !el) return;
    const max = sheetMax();
    const rests = [...new Set([SHEET_LOW, SHEET_HEIGHT, max])]
      .map((r) => Math.min(r, max))
      .sort((x, y) => x - y);
    const nearest = rests.reduce((x, y) =>
      Math.abs(y - d.to) < Math.abs(x - d.to) ? y : x,
    );
    // a flick is the speed of its last moves, not of one that stopped before the release
    const speed = e.timeStamp - d.at > 100 ? 0 : d.speed;
    const flick =
      Math.abs(speed) > 0.5
        ? speed > 0
          ? rests.find((r) => r > d.to)
          : rests.findLast((r) => r < d.to)
        : undefined;
    const rest = flick ?? nearest;
    // the new height in place where the sheet was let go, then back to rest on the spring
    el.style.translate = `0 ${rest - d.to}px`;
    setHeight(rest);
    frame.current = requestAnimationFrame(() => {
      void el.offsetHeight;
      el.style.transition = matchMedia("(prefers-reduced-motion: reduce)")
        .matches
        ? ""
        : "translate var(--spring-time) var(--spring)";
      el.style.translate = "";
    });
  };
  const lastId = useRef(a.id);
  useEffect(() => {
    if (lastId.current !== a.id) {
      lastId.current = a.id;
      setViewing(undefined);
      // a drag under way gives way to the new version
      still();
      setHeight(SHEET_LOW);
    }
  }, [a.id]);
  const title = cardTitle(a);
  const off = answer.isPending || !!old;
  return (
    <div data-drawer-no-drag className="flex min-h-0 flex-1 flex-col">
      <DrawerHead
        title={title}
        actions={
          <VersionMenu approval={a} viewing={viewing} onView={setViewing} />
        }
        className="pb-2.5 pt-1"
      />
      <div className="flex shrink-0 gap-2 overflow-x-auto px-[var(--phone-gutter)] pb-2.5">
        {a.changes_requested ? (
          <Badge variant="outline" className="shrink-0 gap-1 font-normal">
            <Clock className="h-3 w-3" aria-hidden="true" />
            Changes requested
          </Badge>
        ) : null}
        {stepUp && (stepUp.waiting || stepUp.pending) ? (
          <StepUpStatus
            open={stepUp.open}
            disabled={off}
            pending={stepUp.pending}
          />
        ) : (
          cardOptions(a).map((o) => (
            <Button
              key={o.key}
              size="sm"
              aria-label={o.n ? `${o.n}: ${o.label}` : undefined}
              disabled={off}
              onClick={() => {
                if (stepUp) stepUp.open();
                else answer.mutate(o.answer);
              }}
              className={cn(
                "h-[var(--phone-btn-lg)] shrink-0 rounded-full px-4 text-[length:var(--phone-ui)] font-medium",
                o.n ? "gap-2" : "gap-1.5",
                o.primary ? PHONE_PRIMARY : PHONE_SOFT,
              )}
            >
              {o.n ? (
                <span aria-hidden="true" className="font-semibold">
                  {o.n}
                </span>
              ) : (
                <Check className="size-4" aria-hidden="true" />
              )}
              {o.label}
            </Button>
          ))
        )}
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto bg-white">
        <CardArtifact
          approval={old ? { ...a, images: old.images, drawn: undefined } : a}
        />
      </div>
      <div
        ref={sheet}
        style={{ height }}
        className="relative z-10 -mt-[22px] flex max-h-[80dvh] shrink-0 flex-col rounded-t-[22px] bg-background shadow-[0_-6px_24px_rgba(0,0,0,.35)]"
      >
        {/* under the sheet while a drag lifts it above its height */}
        <div
          aria-hidden
          className="pointer-events-none absolute inset-x-0 top-full h-[100dvh] bg-background"
        />
        <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-t-[22px]">
          <CardChatPanel
            approval={a}
            head={
              <div
                data-testid="card-chat-grab"
                onPointerDown={grab}
                onPointerMove={move}
                onPointerUp={settle}
                onPointerCancel={settle}
                className="shrink-0 cursor-grab touch-none select-none px-[var(--phone-gutter)] pb-2"
              >
                <div className="mx-auto mb-1.5 mt-2 h-1.5 w-12 rounded-full bg-muted-foreground/40" />
                <p className="text-[length:var(--phone-ui)] font-semibold leading-tight">
                  Changes
                </p>
                <p className="truncate text-[length:var(--phone-small)] leading-tight text-muted-foreground">
                  {height <= SHEET_LOW
                    ? "Drag up for the chat"
                    : "With the worker on this card"}
                </p>
              </div>
            }
          />
        </div>
      </div>
    </div>
  );
}

/** The chat beside a card on a phone, for as long as the card is open; a card answered from here closes it. */
export function PhoneCardChat({
  approval,
  onClose,
}: {
  approval?: Approval;
  onClose: () => void;
}) {
  return (
    <Drawer open={!!approval} onOpenChange={(o) => !o && onClose()}>
      <DrawerContent className={PHONE_SHEET}>
        {approval ? (
          <PhoneCardChatBody key={chatRoot(approval)} approval={approval} />
        ) : null}
      </DrawerContent>
    </Drawer>
  );
}

/** One answer a card's line in the chat offers: a choice, Approve, or Done on a to-do. */
type CardOption = {
  key: string;
  label: string;
  /** A choice's number, as the card names it. */
  n?: number;
  primary: boolean;
  answer: ApprovalAnswer;
};

export function cardOptions(a: Approval): CardOption[] {
  if (a.changes_requested) return [];
  const choices = (a.choices ?? []).map(
    (c, i): CardOption => ({
      key: `choose-${c.letter}`,
      label: c.label,
      n: i + 1,
      primary: a.recommend === c.letter,
      answer: { kind: "choose", choice: c.letter },
    }),
  );
  if (choices.length) return choices;
  if (a.todo)
    return [
      {
        key: "done",
        label: a.step_up ? STEP_UP_LABEL : "Done",
        primary: true,
        answer: { kind: "done" },
      },
    ];
  return [
    {
      key: "approve",
      label: approveLabel(a),
      primary: true,
      answer: { kind: "approve" },
    },
  ];
}

/** A card's answers on its one line in the chat, as named pills, the recommended one filled. Replies go in the chat; Backlog, Close and Share stay on the card page.
 * An answered card, or one waiting on changes, offers none. */
export function CardOptions({ approval: a }: { approval: Approval }) {
  const answer = useAnswer(a);
  // a Close or File as an issue held on the card page takes these away until it is sent or undone
  const held = useCardLeaving(a.id);
  const busy = answer.isPending || held;
  if (!a.answer && a.step_up) return <StepUpRow card={a} />;
  if (!a.answer && a.changes_requested)
    return (
      <Badge variant="outline" className="mt-2 w-fit gap-1 font-normal">
        <Clock className="h-3 w-3" aria-hidden="true" />
        Changes requested
      </Badge>
    );
  const options = a.answer ? [] : cardOptions(a);
  if (!options.length) return null;
  return (
    <div className="mt-2 flex flex-wrap gap-1.5">
      {options.map((o) => (
        <Button
          key={o.key}
          variant="ghost"
          disabled={busy}
          onClick={() => answer.mutate(o.answer)}
          aria-label={
            o.n
              ? `${o.n}: ${o.label}${o.primary ? ", recommended" : ""}`
              : o.label
          }
          className={cn(
            "h-auto min-h-7 max-w-full justify-start gap-1.5 whitespace-normal rounded-full px-3 py-1 text-left text-xs font-medium [overflow-wrap:anywhere] max-md:min-h-[var(--phone-btn)] max-md:text-[length:var(--phone-ui)]",
            o.primary
              ? "bg-foreground text-background hover:bg-foreground/90 hover:text-background"
              : "border border-border bg-transparent hover:bg-foreground/[.06]",
          )}
        >
          {o.n ? (
            <span aria-hidden="true" className="tabular-nums opacity-60">
              {o.n}
            </span>
          ) : null}
          {o.label}
        </Button>
      ))}
    </div>
  );
}

/** The chat row's one height, so its buttons, its answer and its Changes requested sit in the same place. */
const ROW =
  "mt-2 flex h-7 min-w-0 items-center gap-1.5 max-md:h-[var(--phone-btn)]";
const ROW_BUTTON =
  "h-7 min-w-0 gap-1.5 rounded-full px-3 text-xs font-medium max-md:h-[var(--phone-btn)] max-md:text-[length:var(--phone-ui)]";

function StepUpStatus({
  text = "Waiting for exe.dev…",
  open,
  disabled,
  pending,
}: {
  text?: string;
  open?: () => void;
  disabled?: boolean;
  pending?: boolean;
}) {
  return (
    <div
      role="status"
      className={cn(
        ROW,
        "text-xs text-muted-foreground max-md:text-[length:var(--phone-ui)]",
      )}
    >
      {text === "Approved on exe.dev" ? (
        // the same mark as an answer given from the row
        <Check
          weight="bold"
          className="size-3.5 shrink-0 text-emerald-500"
          aria-hidden="true"
        />
      ) : null}
      {!pending ? <span className="truncate">{text}</span> : null}
      {open ? (
        <Button
          type="button"
          variant="ghost"
          className={cn(ROW_BUTTON, "shrink-0 px-2")}
          disabled={disabled || pending}
          onClick={open}
        >
          {pending ? STEP_UP_PENDING : "Open again"}
        </Button>
      ) : null}
    </div>
  );
}

function StepUpRow({ card }: { card: Approval }) {
  const stepUp = useStepUp(card);
  if (!stepUp) return null;
  if (stepUp.waiting || stepUp.pending)
    return <StepUpStatus open={stepUp.open} pending={stepUp.pending} />;
  return (
    <Toolbar aria-label="Answer this card" className={ROW}>
      <ToolbarButton
        render={<Button variant="ghost" />}
        onClick={stepUp.open}
        className={cn(
          ROW_BUTTON,
          "bg-foreground text-background hover:bg-foreground/90 hover:text-background",
        )}
      >
        {STEP_UP_LABEL}
        <ArrowUpRight className="size-3.5" aria-hidden="true" />
      </ToolbarButton>
    </Toolbar>
  );
}

function ClosedStepUpRow({ id }: { id: string }) {
  const history = useCardHistory();
  const answer = history.data?.approvals.find((card) => card.id === id)?.answer;
  const text =
    answer === "done"
      ? "Approved on exe.dev"
      : answer === "resolved" || answer === "cancelled"
        ? "Closed"
        : answer === "backlogged"
          ? "Filed as an issue"
          : undefined;
  return <StepUpStatus text={text} />;
}

/** A card's one row of answers on its chat line, while the card and its answer bar stay as they are: one answer is its own button; several are the recommended one and More…, which opens the card. A press records
 * the same answer as the card's own buttons; then, or once it is answered in the card, the row says what was answered, at
 * the same height. A passkey card opens until the Factory signs in through the gate, after which the row answers it
 * and the answer call asks for the passkey itself (withPasskeyStepUp in useAnswer). */
export function CardRow({
  id,
  card,
  onOpen,
}: {
  id: string;
  card?: Approval;
  onOpen: () => void;
}) {
  const said = useAnswersSaid().get(id);
  // sent and not yet read back, or a Close or File as an issue held for its Undo: the row stays, so nothing moves
  const answered = useAnsweredCards();
  const held = useHeldIds();
  const openedStepUps = useOpenedStepUps();
  const sending = answered.includes(id);
  const waiting = held.includes(id);
  if (card?.step_up && !card.answer && !card.changes_requested)
    return <StepUpRow card={card} />;
  // once the card has left the open list; an open one shows its own state (waiting, or Changes requested)
  if (openedStepUps.has(id) && !(card && !card.answer))
    return <ClosedStepUpRow id={id} />;
  if (card && !card.answer)
    return card.changes_requested ? (
      <div className={ROW}>
        <Badge variant="outline" className="gap-1 font-normal">
          <Clock className="h-3 w-3" aria-hidden="true" />
          Changes requested
        </Badge>
      </div>
    ) : (
      <CardRowButtons card={card} onOpen={onOpen} />
    );
  if (!said && !sending && !waiting) return null;
  return (
    <div
      role="status"
      className={cn(
        ROW,
        "text-xs text-muted-foreground max-md:text-[length:var(--phone-ui)]",
      )}
    >
      {said ? (
        <Check
          weight="bold"
          className="size-3.5 shrink-0 text-emerald-500"
          aria-hidden="true"
        />
      ) : null}
      <span className="truncate">
        {said ?? (sending ? "Sending…" : "Waiting for Undo…")}
      </span>
    </div>
  );
}

function CardRowButtons({
  card,
  onOpen,
}: {
  card: Approval;
  onOpen: () => void;
}) {
  const answer = useAnswer(card);
  const held = useCardLeaving(card.id);
  const busy = answer.isPending || held;
  const options = cardOptions(card);
  if (!options.length) return null;
  const passkey = !!card.passkey;
  const first =
    options.length === 1 ? options[0] : options.find((o) => o.primary);
  const more =
    options.length === 1
      ? undefined
      : first
        ? "More…"
        : `Choose from ${options.length} options`;
  return (
    <Toolbar aria-label="Answer this card" className={ROW}>
      {first ? (
        <ToolbarButton
          render={<Button variant="ghost" />}
          disabled={busy}
          onClick={() => answer.mutate(first.answer)}
          aria-label={`${
            first.n
              ? `${first.n}: ${first.label}${options.length > 1 ? ", recommended" : ""}`
              : first.label
          }${passkey ? ", with your passkey" : ""}`}
          title={first.label}
          className={cn(
            ROW_BUTTON,
            "justify-start bg-foreground text-background hover:bg-foreground/90 hover:text-background",
          )}
        >
          {passkey ? (
            <KeyRound className="size-3.5 shrink-0" aria-hidden="true" />
          ) : null}
          {first.n ? (
            <span aria-hidden="true" className="tabular-nums opacity-60">
              {first.n}
            </span>
          ) : null}
          <span className="truncate">{first.label}</span>
        </ToolbarButton>
      ) : null}
      {more ? (
        <ToolbarButton
          render={<Button variant="ghost" />}
          onClick={onOpen}
          className={cn(
            ROW_BUTTON,
            "shrink-0 border border-border bg-transparent hover:bg-foreground/[.06]",
            !first &&
              "bg-foreground text-background hover:bg-foreground/90 hover:text-background",
          )}
        >
          {more}
        </ToolbarButton>
      ) : null}
    </Toolbar>
  );
}
