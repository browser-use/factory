import { useMutation, useQueryClient } from "@tanstack/react-query";
import { MessageSquarePlus } from "lucide-react";
import { createContext, useMemo, useState } from "react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { ApiError, apiService } from "@/lib/api";
import { type CommentPick, commentLine, pinLabel } from "@/lib/card-comment";
import { useDashboardScope } from "@/lib/dashboard-scope";
import {
  type Approval,
  approvalsKey,
  MAX_TEXT_BYTES,
  utf8Bytes,
} from "@/lib/front-desk";
import { cn } from "@/lib/utils";

/** What a card's page frame needs in Comment mode (HtmlPage): whether it is on, the pins to draw, and where a pick or an
 * Esc goes. Only the card window and the phone card provide it, so no other page runs FRAME_COMMENT. */
export type CardComments = {
  on: boolean;
  /** Each pin names the frame (HtmlPage's nonce) whose page it points at; a card can carry several pages. */
  pins: { id: string; n: number; sent: boolean; frame: string }[];
  pick: (frame: string, p: CommentPick) => void;
  stop: () => void;
  /** A frame runs FRAME_COMMENT (a page that could move its frame gets no scripts, so it never says so). */
  ready: (frame: string) => void;
  /** A frame's document went (a new load, a page that can't draw, the page closed): its pins pointed at the old one, and a
   * new one says again whether it takes comments. */
  gone: (frame: string) => void;
};

export const CardCommentContext = createContext<CardComments | null>(null);

type Pin = CommentPick & {
  n: number;
  note: string;
  sent: boolean;
  frame: string;
};

/** A new pin's number: one past the highest, so a number never names two pins, also after one was removed. */
export const nextNumber = (pins: { n: number }[]) =>
  Math.max(0, ...pins.map((p) => p.n)) + 1;

/** Posts one card chat line per pin, in order, each after the last arrived; a failure stops there, so the pins already
 * sent stay marked sent and the rest wait for the next Send. */
export async function sendPins(
  card: string,
  pins: (CommentPick & { note: string })[],
  onSent: (id: string) => void,
  post: (card: string, text: string) => Promise<unknown> = (c, t) =>
    apiService.sendCardChat(c, t),
) {
  for (const p of pins) {
    await post(card, commentLine(p, p.note));
    onSent(p.id);
  }
}

/** Whether a card shows a page a person can point at: its own HTML page or the one the service draws. Answered cards
 * take no more changes. */
export const commentable = (a: Approval) =>
  !a.answer && (!!a.drawn || a.images.some((i) => i.media === "html"));

/** Comment mode on one card: pins picked on its page, a note on each, and Send, which posts one card chat line per pin
 * (commentLine), in order, through the card chat: the worker gets it as words in the chat, never an approval. */
export function useCardComments(a: Approval, onSent?: () => void) {
  const [on, setOn] = useState(false);
  // the frames that said they take comments
  const [frames, setFrames] = useState<string[]>([]);
  const [pins, setPins] = useState<Pin[]>([]);
  const [open, setOpen] = useState<string>();
  const qc = useQueryClient();
  const scope = useDashboardScope();
  const send = useMutation({
    mutationFn: (ready: Pin[]) =>
      sendPins(a.id, ready, (id) =>
        setPins((ps) =>
          ps.map((q) => (q.id === id ? { ...q, sent: true } : q)),
        ),
      ),
    onSuccess: () => onSent?.(),
    onError: (err) =>
      toast(
        err instanceof ApiError && err.status === 409
          ? "Already answered, for example in Slack."
          : "Couldn't send every comment. Try again.",
      ),
    onSettled: () =>
      Promise.all([
        qc.invalidateQueries({
          queryKey: [...scope.key, "front-desk-card-chat", a.id],
        }),
        qc.invalidateQueries({ queryKey: [...scope.key, ...approvalsKey] }),
      ]),
  });
  const shown = useMemo(
    () => pins.map(({ id, n, sent, frame }) => ({ id, n, sent, frame })),
    [pins],
  );
  const takes = frames.length > 0;
  // an answered card takes no more changes, wherever it was answered
  const active = on && takes && !a.answer;
  const context = useMemo<CardComments>(
    () => ({
      on: active,
      pins: shown,
      pick: (frame, p) => {
        // numbers never repeat, also after a pin was removed
        setPins((ps) => [
          ...ps,
          {
            ...p,
            frame,
            n: nextNumber(ps),
            note: "",
            sent: false,
          },
        ]);
        setOpen(p.id);
      },
      stop: () => setOn(false),
      ready: (frame) =>
        setFrames((fs) => (fs.includes(frame) ? fs : [...fs, frame])),
      gone: (frame) => {
        setFrames((fs) =>
          fs.includes(frame) ? fs.filter((f) => f !== frame) : fs,
        );
        setPins((ps) =>
          ps.some((p) => p.frame === frame)
            ? ps.filter((p) => p.frame !== frame)
            : ps,
        );
      },
    }),
    [active, shown],
  );
  const waiting = pins.filter((p) => !p.sent);
  const ready = waiting.filter((p) => p.note.trim());
  // the card chat takes at most MAX_TEXT_BYTES a message, the element's description included
  const tooLong = ready.find(
    (p) => utf8Bytes(commentLine(p, p.note)) > MAX_TEXT_BYTES,
  );
  return {
    on: active,
    /** The page takes comments: the Comment button shows. */
    ready: takes,
    context,
    toggle: () => setOn((o) => !o),
    tray: active ? (
      <CommentTray
        pins={waiting}
        open={pins.find((p) => p.id === open && !p.sent)}
        onOpen={setOpen}
        onNote={(id, note) =>
          setPins((ps) => ps.map((p) => (p.id === id ? { ...p, note } : p)))
        }
        onRemove={(id) => {
          setPins((ps) => ps.filter((p) => p.id !== id));
          setOpen(undefined);
        }}
        ready={ready.length}
        tooLong={tooLong?.n}
        sending={send.isPending}
        onSend={() => {
          setOpen(undefined);
          send.mutate(ready);
        }}
      />
    ) : null,
  };
}

/** The Comment button: on, a click on the card's page pins what was clicked. */
export function CommentToggle({
  on,
  onToggle,
  phone = false,
}: {
  on: boolean;
  onToggle: () => void;
  phone?: boolean;
}) {
  if (phone)
    return (
      <button
        type="button"
        aria-label={on ? "Stop commenting" : "Comment on the page"}
        aria-pressed={on}
        onClick={onToggle}
        className={cn(
          "fd-press flex size-11 items-center justify-center rounded-full border border-border bg-muted text-foreground",
          on && "border-ring bg-accent",
        )}
      >
        <MessageSquarePlus className="size-[18px]" aria-hidden="true" />
      </button>
    );
  return (
    <Button
      variant="outline"
      size="sm"
      aria-pressed={on}
      onClick={onToggle}
      className={cn(
        "h-7 shrink-0 gap-1.5 rounded-lg px-2.5 text-[13px]",
        on && "border-ring bg-accent",
      )}
    >
      <MessageSquarePlus className="size-4" aria-hidden="true" />
      {on ? "Commenting" : "Comment"}
    </Button>
  );
}

function PinNumber({ n }: { n: number }) {
  return (
    <span className="inline-flex size-5 shrink-0 items-center justify-center rounded-full bg-primary text-xs font-semibold text-primary-foreground">
      {n}
    </span>
  );
}

/** Under the page while commenting: the note of the pin just picked (or picked again from its chip), the other pins
 * waiting, and Send. */
function CommentTray({
  pins,
  open,
  onOpen,
  onNote,
  onRemove,
  ready,
  tooLong,
  sending,
  onSend,
}: {
  pins: Pin[];
  open?: Pin;
  onOpen: (id: string | undefined) => void;
  onNote: (id: string, note: string) => void;
  onRemove: (id: string) => void;
  ready: number;
  /** The number of a pin whose line is too long for the card chat. */
  tooLong?: number;
  sending: boolean;
  onSend: () => void;
}) {
  return (
    <div
      data-comment-tray
      className="flex shrink-0 flex-col gap-2 border-t border-border bg-background px-3 py-2.5"
    >
      {/* a note can't change while its line is on the way */}
      {open && !sending ? (
        <div className="flex flex-col gap-2">
          <p className="flex min-w-0 items-center gap-2 text-[length:var(--fd-text-sm)] text-muted-foreground">
            <PinNumber n={open.n} />
            <span className="truncate">On {pinLabel(open)}</span>
          </p>
          <Textarea
            // a new pin's note takes the keys at once
            key={open.id}
            autoFocus
            rows={2}
            value={open.note}
            placeholder="What should change here?"
            aria-label={`Comment ${open.n}`}
            onChange={(e) => onNote(open.id, e.target.value)}
            onKeyDown={(e) => {
              if (
                e.key === "Enter" &&
                !e.shiftKey &&
                !e.nativeEvent.isComposing
              ) {
                e.preventDefault();
                onOpen(undefined);
              }
              if (e.key === "Escape") {
                e.preventDefault();
                e.stopPropagation();
                onOpen(undefined);
              }
            }}
            className="min-h-0 resize-none text-[length:var(--fd-text-base)]"
          />
          <div className="flex justify-end gap-1.5">
            <Button variant="ghost" size="sm" onClick={() => onRemove(open.id)}>
              Remove
            </Button>
            <Button size="sm" onClick={() => onOpen(undefined)}>
              Done
            </Button>
          </div>
        </div>
      ) : null}
      <div className="flex flex-wrap items-center gap-2">
        {pins.length === 0 ? (
          <p className="text-[length:var(--fd-text-sm)] text-muted-foreground">
            Click a part of the page to comment on it.
          </p>
        ) : (
          pins
            .filter((p) => p.id !== open?.id)
            .map((p) => (
              <button
                key={p.id}
                type="button"
                disabled={sending}
                onClick={() => onOpen(p.id)}
                className="fd-press inline-flex max-w-full items-center gap-1.5 rounded-full border border-border bg-card py-0.5 pl-0.5 pr-2.5 text-[length:var(--fd-text-sm)]"
              >
                <PinNumber n={p.n} />
                <span className="truncate">
                  {p.note.trim() || (
                    <i className="text-muted-foreground">No note yet</i>
                  )}
                </span>
              </button>
            ))
        )}
        <span className="ml-auto" />
        {tooLong ? (
          <span className="text-[length:var(--fd-text-sm)] text-destructive">
            Comment {tooLong} is too long to send.
          </span>
        ) : ready > 0 ? (
          <span className="text-[length:var(--fd-text-sm)] text-muted-foreground max-sm:hidden">
            Goes to the worker on this card
          </span>
        ) : null}
        <Button
          size="sm"
          disabled={ready === 0 || !!tooLong || sending}
          onClick={onSend}
        >
          {sending
            ? "Sending…"
            : ready === 0
              ? "Send"
              : `Send ${ready} comment${ready === 1 ? "" : "s"}`}
        </Button>
      </div>
    </div>
  );
}
