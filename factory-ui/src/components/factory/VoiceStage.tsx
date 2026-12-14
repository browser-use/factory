// Front desk, centre stage, during a voice call with Front desk:
// its face says what it is doing, its mouth light opens with its voice, and its words show as a large caption with
// the person's last request under it. The chat stays one tap away; every turn is written there as usual.
import {
  MessageSquare,
  Mic,
  MicOff,
  RotateCcw,
  ScreenShare,
  X,
} from "lucide-react";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import {
  AgentFace,
  type AgentKind,
  AGENTS,
  VOICE_FACES,
  type VoiceFace,
} from "./Agent";
import type { useVoiceCall } from "./useVoiceCall";
import {
  type CallState,
  canSnapshot,
  SOUND_FLOOR,
  type VoicePending,
} from "./voiceCall";
import { VOICE_PROBLEMS } from "./VoiceStrip";

/** Front desk counts as speaking for this long after its voice was last heard, in ms: the gaps between words. */
const SPEAKING_HOLD_MS = 350;
/** The caption keeps the end of a long turn, the part being said. */
const CAPTION_MAX = 220;

/** The face for a call's state; speaking comes from the sound of Front desk's voice. */
export function voiceFace(state: CallState, speaking: boolean): VoiceFace {
  if (state.problem === "silence") return "listening";
  if (state.problem) return "error";
  if (state.talk === "interrupted") return "interrupted";
  if (speaking) return "speaking";
  if (state.phase === "connecting") return "thinking";
  return state.talk;
}

export const caption = (said: string) =>
  said.length <= CAPTION_MAX
    ? said
    : `…${said.slice(-CAPTION_MAX).replace(/^\S*\s/, "")}`;

/** The prompt to say "confirm" runs from SPEAK_FROM to SPEAK_UNTIL seconds after the page armed the read-back
 * (voice_cards.go takes transcripts reaching the page 10 to 25 s after it): a
 * transcript can arrive up to 7.7 s after the words began, so only one arriving 10 s on was begun after the arm. */
export const SPEAK_FROM = 10;
/** Words begun by then arrive within the service's 25 s even with the slowest transcript measured (7.7 s). */
export const SPEAK_UNTIL = 17;

const ACTIONS: Record<VoicePending["kind"], string> = {
  approve: "Approve",
  choose: "Pick option",
  changes: "Ask for changes",
  backlog: "File as an issue",
  cancelled: "Close",
  done: "Mark done",
};

export const readbackAction = (p: VoicePending) =>
  p.kind === "choose"
    ? `${ACTIONS.choose} ${p.choice ?? ""}`.trim()
    : ACTIONS[p.kind];

/** The card counts as wholly in view at this share of it on screen: a card with fractional pixel sizes, fully on screen,
 * is often reported at 0.995 to 0.999 by IntersectionObserver, so 1 would never arm; 0.99 leaves at most 1% (a pixel
 * or two of its border) off screen. */
export const FULL_VIEW = 0.99;

/** Seconds a read-back is on screen before a spoken "confirm" counts. */
export const SHOWN_SECONDS = 2;

/** Where the spoken confirm stands, from when this page armed the read-back (its own clock, as the service's check): waiting out the countdown, open to say
 * "confirm" (with whole seconds left), or over (only the tap answers then). */
export const confirmPhase = (
  armedAt: number | undefined,
  now: number,
): { phase: "wait" | "say" | "over"; left: number } => {
  if (armedAt === undefined) return { phase: "wait", left: SPEAK_FROM };
  const t = (now - armedAt) / 1000;
  if (t >= SPEAK_UNTIL) return { phase: "over", left: 0 };
  if (t < SPEAK_FROM) return { phase: "wait", left: Math.ceil(SPEAK_FROM - t) };
  if (t <= SPEAK_UNTIL)
    return { phase: "say", left: Math.max(1, Math.ceil(SPEAK_UNTIL - t)) };
  return { phase: "over", left: 0 };
};

/** The card action asked for by voice, shown with a big Confirm: a tap carries it out at any time; after 2 s on screen it
 * is armed, and once a 10 s countdown ends "confirm" said alone within the next 10 s carries it out too (on the
 * service, which keeps the clock). */
function VoiceReadback({
  pending,
  armedAt,
  spokenEnded,
  onArm,
  onHide,
  onConfirm,
  onCancel,
}: {
  pending: VoicePending;
  armedAt: (id: string) => number | undefined;
  spokenEnded: (id: string) => boolean;
  onArm: (id: string) => void;
  onHide: () => void;
  onConfirm: (id: string) => void;
  onCancel: () => void;
}) {
  const [now, setNow] = useState(() => Date.now());
  const box = useRef<HTMLElement>(null);
  // in view: the whole panel inside the viewport, and the page in front
  const [inView, setInView] = useState(false);
  const hide = useRef(onHide);
  hide.current = onHide;
  // what the browser last reported, read by the arm timer at the moment it fires
  const visible = useRef(false);
  // since when it has been in view without a break, set with each report
  const visibleSince = useRef(0);
  // counts exits, so the 2 s on screen start over even when an exit and a return come in one report
  const [exits, setExits] = useState(0);
  useEffect(() => {
    const el = box.current;
    if (!el || typeof IntersectionObserver === "undefined") return;
    let whole = false;
    // callbacks queued before cleanup must never touch a later read-back
    let alive = true;
    const update = (leftMeanwhile = false) => {
      if (!alive) return;
      const on = whole && document.visibilityState === "visible";
      // left view at any point since the last report: hide, even if it is back now, and start the 2 s over
      if (leftMeanwhile) {
        hide.current();
        setExits((n) => n + 1);
      }
      if (on && (!visible.current || leftMeanwhile))
        visibleSince.current = Date.now();
      visible.current = on;
      // out of view: spoken words confirm nothing from this moment, before React re-renders
      if (!on) hide.current();
      setInView(on);
    };
    const io = new IntersectionObserver(
      (entries) => {
        // several reports can come at once: any exit among them hides it; the latest says where it is now
        const left = entries.some((e) => e.intersectionRatio < FULL_VIEW);
        whole = entries[entries.length - 1].intersectionRatio >= FULL_VIEW;
        update(left);
      },
      { threshold: [0, FULL_VIEW, 1] },
    );
    const onVisibility = () => update();
    io.observe(el);
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      alive = false;
      io.disconnect();
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, []);
  // armed in this view: until then spoken words confirm nothing, so the panel asks for a tap
  const [viewArmed, setViewArmed] = useState(false);
  useEffect(() => {
    setViewArmed(false);
    if (!inView) {
      // out of view: spoken words confirm nothing until it is back and shown again
      onHide();
      return;
    }
    const id = setTimeout(() => {
      // the browser may have reported it gone since this render: never arm it out of view
      // in view without a break for the whole 2 s, by the browser's latest reports
      if (
        !visible.current ||
        Date.now() - visibleSince.current < SHOWN_SECONDS * 1000
      )
        return;
      onArm(pending.id);
      setViewArmed(true);
    }, SHOWN_SECONDS * 1000);
    return () => clearTimeout(id);
    // exits restarts the 2 s after an exit and return in one report
  }, [inView, pending.id, onArm, onHide, exits]);
  // leaving the screen: the call goes on, but nothing spoken confirms it
  useEffect(() => () => onHide(), [onHide]);
  useEffect(() => {
    if (!pending.armed) return;
    const id = setInterval(() => setNow(Date.now()), 250);
    return () => clearInterval(id);
  }, [pending.armed]);
  // the call keeps the first arm on the page's clock (the service's armed_at is on another clock), across views
  const { phase, left } = confirmPhase(
    pending.armed ? armedAt(pending.id) : undefined,
    now,
  );
  return (
    <section
      ref={box}
      aria-label={`${readbackAction(pending)}: ${pending.title}`}
      className="fd-voice-readback mt-6 w-full max-w-md rounded-2xl border-2 border-primary/70 bg-card px-4 py-3.5 text-left"
    >
      <p className="text-[length:var(--fd-t-13-5)] text-muted-foreground">
        {readbackAction(pending)} · by voice
      </p>
      <p className="mt-1 text-[length:var(--fd-t-17)] font-medium leading-snug [overflow-wrap:anywhere]">
        {pending.title}
      </p>
      <p className="mt-1 text-[length:var(--fd-t-15)] leading-snug text-muted-foreground [overflow-wrap:anywhere]">
        {pending.readback}
      </p>
      <div className="mt-3.5 flex items-center gap-3">
        {pending.face_id ? (
          <p className="flex-1 text-[length:var(--fd-t-15)] font-medium leading-snug">
            Open the card to confirm this action.
          </p>
        ) : (
          <Button
            type="button"
            onClick={() => onConfirm(pending.id)}
            className="fd-hit h-12 flex-1 rounded-xl text-[length:var(--fd-t-17)] font-semibold"
          >
            Confirm
          </Button>
        )}
        <Button
          type="button"
          variant="ghost"
          onClick={onCancel}
          className="fd-hit h-12 rounded-xl bg-muted px-5 text-[length:var(--fd-t-15)]"
        >
          Cancel
        </Button>
      </div>
      <p
        aria-live="polite"
        hidden={pending.face_id}
        className="mt-2.5 text-[length:var(--fd-t-15)] font-medium text-primary"
      >
        {!pending.spoken ||
        pending.spent ||
        spokenEnded(pending.id) ||
        (pending.armed && !viewArmed)
          ? "Tap Confirm to answer it"
          : !pending.armed
            ? "Tap Confirm, or wait to say “confirm”"
            : phase === "wait"
              ? `Tap Confirm, or say “confirm” in ${left} s…`
              : phase === "say"
                ? `Say “confirm” now · ${left} s`
                : "Time to speak ran out: tap Confirm"}
      </p>
    </section>
  );
}

/** Reads the call's levels each frame onto the face (--lvl, --you) without re-rendering, and says when Front desk speaks. */
function useVoiceLevels(
  face: React.RefObject<HTMLSpanElement | null>,
  levels: () => { you: number; post: number },
  on: boolean,
) {
  const [speaking, setSpeaking] = useState(false);
  useEffect(() => {
    if (!on) {
      setSpeaking(false);
      return;
    }
    const still = matchMedia("(prefers-reduced-motion: reduce)").matches;
    let lvl = 0;
    let you = 0;
    let heard = 0;
    let was = false;
    let frame = 0;
    const step = (t: number) => {
      const now = levels();
      // quick to open, slow to close, so the mouth follows syllables without flicker
      lvl += (now.post - lvl) * (now.post > lvl ? 0.6 : 0.18);
      you += (now.you - you) * (now.you > you ? 0.5 : 0.12);
      if (now.post > SOUND_FLOOR) heard = t;
      const is = t - heard < SPEAKING_HOLD_MS;
      if (is !== was) {
        was = is;
        setSpeaking(is);
      }
      const el = face.current;
      if (el) {
        // Reduce motion: the faces still change, the mouth and glow hold one size
        el.style.setProperty("--lvl", still ? "0.5" : lvl.toFixed(3));
        el.style.setProperty("--you", still ? "0.5" : you.toFixed(3));
      }
      frame = requestAnimationFrame(step);
    };
    frame = requestAnimationFrame(step);
    return () => cancelAnimationFrame(frame);
  }, [face, levels, on]);
  return speaking;
}

/** The screen picture the person took, with where it goes: sent only on their tap, or dropped. */
function SnapshotWaiting({
  file,
  sending,
  onSend,
  onDrop,
}: {
  file: File;
  sending: boolean;
  onSend: (file: File) => void;
  onDrop: () => void;
}) {
  const [url, setUrl] = useState("");
  useEffect(() => {
    const u = URL.createObjectURL(file);
    setUrl(u);
    return () => URL.revokeObjectURL(u);
  }, [file]);
  return (
    <div className="mt-5 flex w-full flex-col gap-3 rounded-2xl border border-border bg-card p-3 text-left">
      <div className="flex flex-col gap-3">
        {url ? (
          <img
            src={url}
            alt="Your screen, as it will be sent"
            className="max-h-40 w-full rounded-lg border border-border bg-muted object-contain"
          />
        ) : null}
        <p className="min-w-0 flex-1 text-[length:var(--fd-t-15)] text-muted-foreground">
          The whole picture, as it will be sent. It goes only to the Front desk
          on this call, when you tap Send.
        </p>
      </div>
      <div className="flex gap-2">
        <Button
          type="button"
          onClick={() => onSend(file)}
          disabled={sending}
          className="fd-hit h-10 flex-1 rounded-xl"
        >
          {sending ? "Sending…" : "Send to Front desk"}
        </Button>
        <Button
          type="button"
          variant="ghost"
          onClick={onDrop}
          disabled={sending}
          className="fd-hit h-10 rounded-xl px-4"
        >
          Don't send
        </Button>
      </div>
    </div>
  );
}

export function VoiceStage({
  voice,
  agent,
  phone,
  onChat,
  onClose,
  visual,
}: {
  voice: ReturnType<typeof useVoiceCall>;
  /** The desk's latest sent files, linked files or web link; a card read-back hides them. */
  visual?: ReactNode;
  agent: AgentKind;
  phone: boolean;
  /** Back to the chat, the call still on in the box. */
  onChat: () => void;
  /** After a call that failed: back to the chat. */
  onClose: () => void;
}) {
  const { state } = voice;
  const face = useRef<HTMLSpanElement>(null);
  const live = state.phase === "live";
  const speaking = useVoiceLevels(face, voice.levels, live);
  const shown = voiceFace(state, speaking);
  const label =
    state.problem === "silence"
      ? "Call ended"
      : state.phase === "connecting"
        ? "Connecting…"
        : state.muted && shown === "listening"
          ? "Muted"
          : VOICE_FACES[shown];
  const said = state.problem
    ? VOICE_PROBLEMS[state.problem]
    : state.phase === "connecting"
      ? `Calling ${AGENTS[agent].name}`
      : caption(state.said);
  const you = state.heard || state.asked;
  return (
    <section
      aria-label={`Voice call with ${AGENTS[agent].name}`}
      className="fd-voice-stage flex min-h-0 flex-1 flex-col items-center overflow-y-auto px-6 text-center"
    >
      <div className="flex w-full max-w-xl flex-1 flex-col items-center justify-center py-6">
        <AgentFace
          ref={face}
          kind={agent}
          voice={shown}
          size={phone ? 168 : 208}
          decorative
          className="mb-6 shrink-0"
        />
        <p
          className={cn(
            "flex items-center gap-2 text-sm font-medium",
            shown === "error" ? "text-destructive" : "text-primary",
          )}
        >
          {label}
        </p>
        <p
          aria-live="polite"
          className="mt-3 min-h-[2lh] text-[length:var(--fd-t-20)] font-medium leading-snug [overflow-wrap:anywhere]"
        >
          {said || (live ? "Say anything to your Front desk" : "")}
        </p>
        {you && !state.problem ? (
          <p className="mt-4 line-clamp-2 max-w-md text-[length:var(--fd-t-15)] text-muted-foreground">
            You: “{you}”
          </p>
        ) : null}
        {voice.result ? (
          <p
            role="status"
            className="mt-4 max-w-md text-[length:var(--fd-t-15)] text-muted-foreground"
          >
            {voice.result}
          </p>
        ) : null}
        {visual && live && !state.problem && !voice.pending ? (
          <div className="mt-5 w-full rounded-2xl border border-border bg-card p-4 text-left">
            {visual}
          </div>
        ) : null}
        {voice.snapshot && live && !state.problem && !voice.pending ? (
          <SnapshotWaiting
            file={voice.snapshot}
            sending={voice.sending}
            onSend={voice.sendSnapshot}
            onDrop={voice.dropSnapshot}
          />
        ) : null}
        {voice.pending && live && !state.problem ? (
          <VoiceReadback
            pending={voice.pending}
            armedAt={voice.armedAt}
            spokenEnded={voice.spokenEnded}
            onArm={voice.armPending}
            onHide={voice.hidePending}
            onConfirm={voice.confirmPending}
            onCancel={voice.cancelPending}
          />
        ) : null}
      </div>
      <div className="flex shrink-0 items-center justify-center gap-3.5 pt-3 pb-6 max-md:pb-[max(1.5rem,env(safe-area-inset-bottom))]">
        {state.problem ? (
          <>
            <Button
              type="button"
              variant="ghost"
              onClick={voice.start}
              className="fd-hit h-12 gap-2 rounded-full bg-muted px-5 text-[length:var(--fd-t-15)]"
            >
              <RotateCcw strokeWidth={1.5} className="size-4" />
              Try again
            </Button>
            <Button
              type="button"
              variant="ghost"
              onClick={onClose}
              className="fd-hit h-12 gap-2 rounded-full bg-muted px-5 text-[length:var(--fd-t-15)]"
            >
              <X strokeWidth={1.5} className="size-4" />
              Close
            </Button>
          </>
        ) : (
          <>
            <Button
              type="button"
              variant="ghost"
              size="icon"
              aria-label={state.muted ? "Unmute" : "Mute"}
              aria-pressed={state.muted}
              disabled={!live}
              onClick={() => voice.mute(!state.muted)}
              className="fd-hit size-12 rounded-full bg-muted"
            >
              {state.muted ? (
                <MicOff strokeWidth={1.5} className="size-5" />
              ) : (
                <Mic strokeWidth={1.5} className="size-5" />
              )}
            </Button>
            {canSnapshot() && !phone ? (
              <Button
                type="button"
                variant="ghost"
                size="icon"
                aria-label="Show my screen"
                title="Pick a screen or window: you see the picture first, and it goes to the Front desk on this call only when you tap Send"
                aria-pressed={voice.snapshot !== null}
                disabled={!live || voice.sending}
                onClick={() => void voice.takeSnapshot()}
                className={cn(
                  "fd-hit size-12 rounded-full bg-muted",
                  voice.snapshot && "bg-primary/15 text-primary",
                )}
              >
                <ScreenShare strokeWidth={1.5} className="size-5" />
              </Button>
            ) : null}
            <Button
              type="button"
              variant="ghost"
              size="icon"
              aria-label="Show the chat"
              title="Show the chat; the call stays on"
              onClick={onChat}
              className="fd-hit size-12 rounded-full bg-muted"
            >
              <MessageSquare strokeWidth={1.5} className="size-5" />
            </Button>
            <Button
              type="button"
              variant="ghost"
              onClick={voice.end}
              className="fd-hit h-12 gap-1.5 rounded-full bg-destructive/15 px-6 text-[length:var(--fd-t-15)] text-destructive hover:bg-destructive/25 hover:text-destructive"
            >
              <X strokeWidth={1.5} className="size-4" />
              End
            </Button>
          </>
        )}
      </div>
    </section>
  );
}
