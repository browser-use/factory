import {
  useIsMutating,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { CornerDownRight, Lock } from "lucide-react";
import {
  type ReactNode,
  useEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { toast } from "sonner";
import { EmptyLine, ErrorLine } from "@/components/factory/Card";
import { Attachment, Shimmer, UserBubble } from "@/components/factory/ChatBits";
import { MessageMarkdown } from "@/components/factory/MessageMarkdown";
import {
  Composer,
  chosenKey,
  FileDrop,
  LocalImage,
} from "@/components/factory/Composer";
import { ApiError, apiService } from "@/lib/api";
import { useDashboardScope } from "@/lib/dashboard-scope";
import {
  type Approval,
  approvalsKey,
  type CardChat,
  cardChatKey,
  cardTitle,
  chatRoot,
  fileProblem,
  isInlineImage,
  MAX_TEXT_BYTES,
  utf8Bytes,
} from "@/lib/front-desk";
import {
  type CardDraft as Draft,
  cardDraft,
  emptyCardDraft as emptyDraft,
  subscribeCardDrafts,
  updateCardDraft as updateDraft,
} from "@/lib/card-drafts";
import { cn } from "@/lib/utils";
import { EndPill, useStickToEnd } from "./StickToEnd";
import { localTime } from "@/lib/time-zone";

/** The last worker reply seen on each card this visit; a reload only shows the dot once more. */
const seen = new Map<string, string>();

/** Whether the worker has said something since this chat was last on screen. */
export const chatUnread = (a: Approval) =>
  a.chat_from === "worker" && seen.get(chatRoot(a)) !== a.chat_at;

/** One line for what happens to the words just sent. */
function waitingLine(worker: CardChat["worker"]) {
  if (worker === "none") return "The worker isn't running; Front desk has it.";
  return "Sent to the worker. It is reading.";
}

/** A card's unsent words and files and their send to the card's chat: one draft per card this visit, shared by the chat
 * beside the card and the box under its file, so either shows what the other took. */
function useCardDraft(a: Approval, readOnly: boolean, onSent?: () => void) {
  const root = chatRoot(a);
  // the map is the draft, so words and files given back after the chat closed are there when it opens again
  const read = () => cardDraft(root);
  const draft = useSyncExternalStore(
    subscribeCardDrafts,
    read,
    () => emptyDraft,
  );
  const [problem, setProblem] = useState<string | null>(null);
  const onDraft = (update: (d: Draft) => Draft) => updateDraft(root, update);
  const qc = useQueryClient();
  const scope = useDashboardScope();
  const key = [...scope.key, ...cardChatKey, a.id];
  // each send carries its own card, so a box that has moved on to another card while it was out settles on the one it went to
  const sendKey = ["front-desk-card-chat-send", root];
  const send = useMutation({
    mutationKey: sendKey,
    mutationFn: (m: Draft & { id: string; root: string }) =>
      apiService.sendCardChat(m.id, m.text, m.files),
    onSuccess: () => onSent?.(),
    onError: (err, m) => {
      // what was typed since stays, after the words that failed, and the files go back
      updateDraft(m.root, (now) => ({
        text: now.text.trim() ? `${m.text}\n${now.text}` : m.text,
        files: [...m.files, ...now.files],
      }));
      toast(
        err instanceof ApiError && err.status === 409
          ? "Already answered, for example in Slack."
          : "Couldn't send that. Try again.",
      );
    },
    onSettled: (_data, _err, m) =>
      Promise.all([
        qc.invalidateQueries({
          queryKey: [...scope.key, "front-desk-card-chat", m.id],
        }),
        qc.invalidateQueries({ queryKey: [...scope.key, ...approvalsKey] }),
      ]),
  });
  // a send from any box for this card, the Inbox's or the chat beside it, is still out
  const sending = useIsMutating({ mutationKey: sendKey }) > 0;
  const tooLong = utf8Bytes(draft.text) > MAX_TEXT_BYTES;
  // files given back after a failed send can, with ones added since, pass a limit
  const filesProblem = fileProblem([], draft.files);
  const canSend =
    !readOnly &&
    !filesProblem &&
    (!!draft.text.trim() || draft.files.length > 0) &&
    !tooLong &&
    !sending;
  const submit = () => {
    if (!canSend) return;
    send.mutate({
      id: a.id,
      root,
      text: draft.text.trim(),
      files: draft.files,
    });
    onDraft(() => emptyDraft);
    setProblem(null);
  };
  const addFiles = (chosen: File[]) => {
    if (chosen.length === 0) return;
    const error = fileProblem(draft.files, chosen);
    setProblem(error);
    if (!error) onDraft((d) => ({ ...d, files: [...d.files, ...chosen] }));
  };
  const status =
    problem || filesProblem ? (
      <span className="text-destructive">{problem ?? filesProblem}</span>
    ) : null;
  return {
    key,
    send,
    draft,
    canSend,
    submit,
    addFiles,
    status,
    onText: (text: string) => {
      onDraft((d) => ({ ...d, text }));
      setProblem(null);
    },
    onRemoveFile: (i: number) => {
      onDraft((d) => ({ ...d, files: d.files.filter((_, n) => n !== i) }));
      setProblem(null);
    },
    onReplaceFile: (old: File, next: File) =>
      onDraft((d) => ({
        ...d,
        files: d.files.map((f) => (f === old ? next : f)),
      })),
  };
}

/** The chat beside a card: what was said, the worker's answers and the box. Words here are change requests under the signed-in
 * name; only Approve approves. An answered card's chat is read only: it has no box. */
export function CardChatPanel({
  approval: a,
  head,
  autoFocus = false,
  readOnly = false,
}: {
  approval: Approval;
  /** The title row, which differs between the dialog and the phone's sheet. */
  head: ReactNode;
  autoFocus?: boolean;
  readOnly?: boolean;
}) {
  const scope = useDashboardScope();
  const box = useCardDraft(a, readOnly);
  const { key, send, addFiles } = box;
  const q = useQuery({
    queryKey: key,
    queryFn: ({ signal }) => apiService.getCardChat(a.id, signal),
    enabled: scope.enabled,
    // the new version's read starts from what the old one showed: the chat is the same chat
    placeholderData: (previous) => previous,
  });
  const messages = q.data?.messages ?? [];
  const view = useRef<HTMLDivElement>(null);
  // the chat opens at its end once its messages have loaded, however long that took, and after each send
  const stick = useStickToEnd(
    view,
    send.isPending ? send.submittedAt : q.data ? "loaded" : undefined,
  );
  useEffect(() => {
    if (a.chat_at) seen.set(chatRoot(a), a.chat_at);
  }, [a]);
  const waiting =
    send.isPending || q.data?.waiting ? waitingLine(q.data?.worker) : undefined;
  const empty = !messages.length && !send.isPending;
  return (
    <FileDrop
      onFiles={readOnly ? () => {} : addFiles}
      className="flex size-full min-h-0 flex-col bg-background"
    >
      {head}
      <div className="relative min-h-0 flex-1">
        <div
          ref={view}
          data-jump-end="card"
          className={cn(
            "h-full overflow-y-auto px-5 py-4 text-[length:var(--fd-text-base)] max-md:px-[var(--phone-gutter)] max-md:text-[length:var(--phone-body)]",
            empty
              ? "flex flex-col items-center justify-center gap-1.5 text-center"
              : "space-y-4",
          )}
        >
          {empty && q.isError ? (
            <ErrorLine what="The chat" onRetry={q.refetch} />
          ) : empty && readOnly ? (
            <EmptyLine>
              {q.isPending
                ? "Reading the chat"
                : "Nothing was said beside this card."}
            </EmptyLine>
          ) : empty ? (
            <>
              <p className="font-medium">
                Say what should change, or ask anything.
              </p>
              <EmptyLine>The worker on this card answers here.</EmptyLine>
            </>
          ) : null}
          {messages.map((m) =>
            m.from === "person" ? (
              <div key={m.id} className="flex flex-col items-end gap-1">
                {m.files?.length ? (
                  <div className="flex max-w-[85%] flex-wrap justify-end gap-2">
                    {m.files.map((f, i) => (
                      <Attachment
                        // biome-ignore lint/suspicious/noArrayIndexKey: a message's files never change order
                        key={i}
                        id={`chat-${m.id}`}
                        position={i}
                        file={f}
                      />
                    ))}
                  </div>
                ) : null}
                {m.text ? (
                  <UserBubble>
                    <MessageMarkdown text={m.text} />
                  </UserBubble>
                ) : null}
                <time className="text-[length:var(--fd-text-xs)] text-muted-foreground">
                  {localTime(m.at)}
                </time>
              </div>
            ) : (
              <div key={m.id} className="flex flex-col gap-1">
                <span className="text-[length:var(--fd-text-xs)] text-muted-foreground">
                  Worker
                </span>
                <div className="whitespace-pre-wrap break-words">{m.text}</div>
                <time className="text-[length:var(--fd-text-xs)] text-muted-foreground">
                  {localTime(m.at)}
                </time>
              </div>
            ),
          )}
          {send.isPending && send.variables ? (
            <div className="flex flex-col items-end gap-1 opacity-70">
              {send.variables.files.map((f) =>
                isInlineImage(f.type) ? (
                  <LocalImage
                    key={chosenKey(f)}
                    file={f}
                    className="max-h-48 max-w-[85%] rounded-xl border border-border object-cover"
                  />
                ) : (
                  <span
                    key={chosenKey(f)}
                    className="text-[length:var(--fd-text-sm)] text-muted-foreground"
                  >
                    {f.name}
                  </span>
                ),
              )}
              {send.variables.text ? (
                <UserBubble>
                  <MessageMarkdown text={send.variables.text} />
                </UserBubble>
              ) : null}
            </div>
          ) : null}
          {readOnly ? null : waiting ? (
            <Shimmer>{waiting}</Shimmer>
          ) : q.data?.revising ? (
            <Shimmer>Making version {(a.version ?? 1) + 1}</Shimmer>
          ) : null}
        </div>
        <EndPill stick={stick} />
      </div>
      {readOnly ? (
        <p className="flex shrink-0 items-center gap-2 border-t border-border px-5 py-3 text-[length:var(--fd-text-sm)] text-muted-foreground max-md:px-[var(--phone-gutter)] max-md:pb-[max(0.75rem,env(safe-area-inset-bottom))] max-md:text-[length:var(--phone-small)]">
          <Lock className="size-3.5 shrink-0" aria-hidden="true" />
          This card is answered. Nothing typed here.
        </p>
      ) : (
        <Composer
          text={box.draft.text}
          onText={box.onText}
          files={box.draft.files}
          onAddFiles={addFiles}
          onRemoveFile={box.onRemoveFile}
          onReplaceFile={box.onReplaceFile}
          onSubmit={box.submit}
          canSend={box.canSend}
          autoFocus={autoFocus}
          label="What should change"
          placeholder="What should change?"
          className="pb-3 md:px-3 max-md:pb-[max(0.75rem,env(safe-area-inset-bottom))]"
          status={box.status}
        />
      )}
    </FileDrop>
  );
}

/** Feedback under a card's file goes to the card's chat, as it does from the Changes sheet. */
export function CardBox({ approval: a }: { approval: Approval }) {
  const box = useCardDraft(a, false, () => toast("Sent to the card's chat."));
  return (
    <FileDrop onFiles={box.addFiles} className="shrink-0">
      <Composer
        text={box.draft.text}
        onText={box.onText}
        files={box.draft.files}
        onAddFiles={box.addFiles}
        onRemoveFile={box.onRemoveFile}
        onReplaceFile={box.onReplaceFile}
        onSubmit={box.submit}
        canSend={box.canSend}
        stopDictation={chatRoot(a)}
        label={`Feedback on ${cardTitle(a)}`}
        placeholder="Feedback on this card"
        above={
          <p className="mb-1.5 flex min-w-0 items-center gap-1.5 px-1 text-[length:var(--phone-small)] text-muted-foreground">
            <CornerDownRight className="size-3.5 shrink-0" aria-hidden="true" />
            <span className="shrink-0">To</span>
            <span className="truncate font-medium text-foreground">
              {cardTitle(a)}
            </span>
          </p>
        }
        status={box.status}
        className="max-md:pb-[max(0.75rem,env(safe-area-inset-bottom))]"
      />
    </FileDrop>
  );
}
