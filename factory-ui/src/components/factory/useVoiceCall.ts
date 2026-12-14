import { useCallback, useEffect, useRef, useState } from "react";
import { apiService } from "@/lib/api";
import {
  boolOption,
  CATCH_UP,
  DEFAULT_LAYOUT,
  stringOption,
  VOICE_CHAT_CONTEXT,
  VOICE_ENGINE_OPTION,
  withOption,
} from "@/lib/front-desk-layout";
import {
  useFrontDeskLayoutState,
  useSaveFrontDeskLayout,
} from "@/lib/use-front-desk-layout";
import { browserDeps } from "./liveDictation";
import {
  browserPeer,
  browserSpeaker,
  type CallState,
  type CallVisual,
  DEFAULT_VOICE_ENGINE,
  deskBridge,
  isVoiceEngine,
  IDLE_CALL,
  streamMeter,
  type VoiceCallStart,
  type VoiceEngine,
  type VoiceOpening,
  shownWhenHeard,
  screenSnapshot,
  type VoicePending,
  voiceCall,
} from "./voiceCall";

/** The words that go with a screen picture sent from a voice call. */
export const SNAPSHOT_WORDS =
  "A picture of my screen, from the voice call. I'll ask about it out loud.";

/** How often a live call looks for a read-back waiting on the person's "confirm", in ms. */
const PENDING_POLL_MS = 1000;

/** The voice engine the person picked (Settings › General), kept in their layout so it follows them; GPT-Live unless set. */
export function useVoiceEngine() {
  const { saved, pending, failed } = useFrontDeskLayoutState();
  const fallback = DEFAULT_LAYOUT;
  const { save } = useSaveFrontDeskLayout(fallback);
  const picked = stringOption(saved ?? fallback, "chat", VOICE_ENGINE_OPTION);
  const engine: VoiceEngine = isVoiceEngine(picked)
    ? picked
    : DEFAULT_VOICE_ENGINE;
  const ready = !pending && !failed;
  const pick = (next: VoiceEngine) =>
    save((current) => withOption(current, "chat", VOICE_ENGINE_OPTION, next));
  return [engine, pick, ready] as const;
}

/** The disclosure beside Settings › General › Use recent chat as context. */
export const CHAT_CONTEXT_LINE =
  "Sends the last 20 turns of this chat (your messages and the desk's replies, text only) and a brief of your waiting cards, running tasks and tasks finished today to the voice engine you picked, OpenAI or Google, at the start of each call. A question the brief doesn't answer goes with the matching task records to OpenAI, whichever engine you picked. It can include customer names and amounts.";

/** Whether the person's voice calls start with the recent chat (on) or the earlier voice turns alone (off), kept in their
 * layout: on for the user, who approved it, and off for everyone else until they turn it on. */
export function useVoiceChatContext() {
  const { saved, pending, failed } = useFrontDeskLayoutState();
  const fallback = DEFAULT_LAYOUT;
  const { save } = useSaveFrontDeskLayout(fallback);
  const on = boolOption(saved ?? fallback, "chat", VOICE_CHAT_CONTEXT) ?? false;
  const pick = (next: boolean) =>
    save((current) => withOption(current, "chat", VOICE_CHAT_CONTEXT, next));
  return [on, pick, !pending && !failed] as const;
}

export function useCatchUpOption() {
  const { saved, pending, failed } = useFrontDeskLayoutState();
  const fallback = DEFAULT_LAYOUT;
  const { save } = useSaveFrontDeskLayout(fallback);
  const on = boolOption(saved ?? fallback, "chat", CATCH_UP) ?? true;
  const pick = (next: boolean) =>
    save((current) => withOption(current, "chat", CATCH_UP, next));
  return [on, pick, !pending && !failed] as const;
}

/** One voice call with the desk shown on the page; it ends when the page leaves. */
export function useVoiceCall(deskId?: string) {
  // the card read-back on screen, armed and fully in view, and since when (VoiceStage): a spoken confirm counts only for it
  const shown = useRef<{ id: string; since: number } | null>(null);
  // the first arm of each read-back on the page's clock, and the read-back that has left view since its arm: from then
  // on only the tap answers it (words said while it was hidden must never count)
  const firstArm = useRef<{ id: string; since: number } | null>(null);
  const leftView = useRef<string | null>(null);
  const [state, setState] = useState<CallState>(IDLE_CALL);
  // the files and link of the desk's latest reply in this call, shown under the caption
  const [visual, setVisual] = useState<CallVisual | null>(null);
  // the screen picture the person took, shown until they send it to their Front desk or drop it
  const [snapshot, setSnapshot] = useState<File | null>(null);
  // when the live call began (none when not live): a picture whose picker closes after its call ended is dropped
  const callStart = useRef<number | null>(null);
  callStart.current = state.phase === "live" ? state.since : null;
  // until the saved engine is read, a call would start on the default one, so the button waits for it
  const [engine, , engineReady] = useVoiceEngine();
  const [chatContext, , contextReady] = useVoiceChatContext();
  const ready = engineReady && contextReady;
  // read when a call starts: the call below is made once
  const withChat = useRef(chatContext);
  withChat.current = chatContext;
  const [call] = useState(() => {
    const dictation = browserDeps(() => apiService.voiceSession());
    return voiceCall(
      {
        start: (e, sdp, id, opening) =>
          apiService.voiceCall(
            e,
            sdp,
            deskId,
            withChat.current,
            id,
            opening,
          ) as Promise<VoiceCallStart>,
        // the call log's end; a lost one leaves the call shown until its engine's limit
        ended: (id, reason) =>
          void apiService.voiceEnd(id, reason, deskId).catch(() => {}),
        mic: dictation.mic,
        capture: (stream, onPcm, rate) =>
          dictation.capture(stream, onPcm, rate),
        peer: browserPeer,
        speaker: browserSpeaker,
        // a browser that can't meter the mic still talks; Front desk's glow just stays still
        meter: (stream) => {
          try {
            return streamMeter(stream);
          } catch {
            return { level: () => 0, close: () => {} };
          }
        },
        socket: (url) =>
          new WebSocket(url) as unknown as ReturnType<typeof dictation.socket>,
        desk: deskBridge({
          send: (words, heardAt) => {
            return apiService.sendFrontDeskMessage(
              words,
              [],
              deskId,
              undefined,
              false,
              undefined,
              true,
              shownWhenHeard(shown.current, heardAt),
            );
          },
          replies: async (signal) =>
            (
              await apiService.getFrontDeskConversation(0, signal, deskId)
            ).items.map((it) => ({
              id: it.id,
              at: it.at,
              role: it.role,
              text: it.text ?? "",
              answers: it.answers,
              hidden: it.hidden,
              running: it.running,
              quiet: it.quiet,
              worked_ms: it.worked_ms,
              media: it.media,
              linked: it.linked,
              views: it.views,
            })),
          show: setVisual,
        }),
        // timing only, for finding slow steps later; a lost one costs nothing
        timing: (turn) =>
          void apiService.voiceTurn(turn, deskId).catch(() => {}),
      },
      setState,
    );
  });
  // leaving the page, or closing the tab, ends the call
  useEffect(() => {
    const closed = () => call.pageClosed();
    window.addEventListener("pagehide", closed);
    return () => {
      window.removeEventListener("pagehide", closed);
      closed();
    };
  }, [call]);
  // a card action read back in the call shows on the stage until it is confirmed, cancelled or runs out
  const [pending, setPending] = useState<VoicePending | null>(null);
  const live = state.phase === "live";
  useEffect(() => {
    if (!live) {
      setPending(null);
      setVisual(null);
      setSnapshot(null);
      setSending(null);
      shown.current = null;
      return;
    }
    const abort = new AbortController();
    // polls overlap on a slow network: only the newest answer shows, never an older one after it
    let asked = 0;
    let applied = 0;
    const look = () => {
      const n = ++asked;
      return apiService
        .voicePending(deskId, abort.signal)
        .then((r) => {
          if (abort.signal.aborted || n < applied) return;
          applied = n;
          setPending(r.pending);
        })
        .catch(() => {});
    };
    void look();
    const id = setInterval(look, PENDING_POLL_MS);
    return () => {
      abort.abort();
      clearInterval(id);
      // a read-back never outlives its call: a confirm in a later call answers nothing
      void apiService.voiceCancel(deskId).catch(() => {});
    };
  }, [live, deskId]);
  const cancelPending = useCallback(() => {
    setPending(null);
    shown.current = null;
    void apiService.voiceCancel(deskId).catch(() => {});
  }, [deskId]);
  const armPending = useCallback(
    (id: string) => {
      // the service arms a read-back once; back in view after leaving it, it stays tap-only
      if (firstArm.current?.id === id) return;
      void apiService.voiceArm(id, deskId).catch(() => {});
      firstArm.current = { id, since: Date.now() };
      shown.current = firstArm.current;
    },
    [deskId],
  );
  /** The read-back left the screen or view: spoken words confirm nothing for it any more; the tap still does. */
  const hidePending = useCallback(() => {
    if (shown.current) leftView.current = shown.current.id;
    shown.current = null;
  }, []);
  // what a tapped Confirm did, shown under the stage for a while
  const [result, setResult] = useState("");
  const confirmPending = useCallback(
    (id: string) => {
      setPending(null);
      shown.current = null;
      apiService
        .voiceConfirm(id, deskId)
        .then((r) => setResult(r.result))
        .catch(() =>
          setResult(
            "Couldn't tell whether your Confirm went through: check the card.",
          ),
        );
    },
    [deskId],
  );
  useEffect(() => {
    if (!result) return;
    const id = setTimeout(() => setResult(""), 8000);
    return () => clearTimeout(id);
  }, [result]);
  /** When this call first armed the read-back, on the page's clock: the countdown runs from it. */
  const armedAt = useCallback(
    (id: string) =>
      firstArm.current?.id === id ? firstArm.current.since : undefined,
    [],
  );
  /** The read-back left view after its arm: only the tap answers it now. */
  const spokenEnded = useCallback((id: string) => leftView.current === id, []);
  /** The browser's picker, then one picture of what the person picked, shown for them to send or drop; closing the
   * picker or ending the call meanwhile keeps nothing. */
  const takeSnapshot = useCallback(async () => {
    const during = callStart.current;
    if (during === null) return;
    try {
      const file = await screenSnapshot();
      if (callStart.current === during) setSnapshot(file);
    } catch {
      // the picker was closed or refused: nothing to send
    }
  }, []);
  const dropSnapshot = useCallback(() => setSnapshot(null), []);
  /** Send the picture on the person's tap, as its own message to the desk on this call (task voice-visuals): never with
   * spoken words, never to the voice engine. It is marked as from the call, so like spoken words it never answers a card
   * by itself: a card answer citing it gets the read-back and its confirm (admin.go, voice_cards.go). */
  // the picture being sent: it stays on the stage until it reached the desk, so the person sees when to ask about it,
  // and stays to try again if the upload failed
  const [sending, setSending] = useState<File | null>(null);
  const sendSnapshot = useCallback(
    (file: File) => {
      const during = callStart.current;
      setSending(file);
      // a reply for a call that has ended changes nothing in a later one
      const same = () => callStart.current === during;
      apiService
        .sendFrontDeskMessage(
          SNAPSHOT_WORDS,
          [file],
          deskId,
          undefined,
          false,
          undefined,
          true,
        )
        .then(() => {
          if (!same()) return;
          setResult(
            "Your screen picture is with the Front desk: ask about it.",
          );
          setSnapshot((now) => (now === file ? null : now));
        })
        .catch(() => {
          if (same())
            setResult("Couldn't send the screen picture. Try Send again.");
        })
        .finally(() => setSending((now) => (now === file ? null : now)));
    },
    [deskId],
  );
  return {
    visual,
    snapshot,
    takeSnapshot,
    dropSnapshot,
    sendSnapshot,
    sending: sending !== null,
    pending,
    armPending,
    armedAt,
    spokenEnded,
    hidePending,
    confirmPending,
    result,
    cancelPending,
    state,
    engine,
    ready,
    start: () => {
      if (ready) void call.start(engine);
    },
    startCatchup: () => {
      if (ready) void call.start(engine, "catchup");
    },
    end: call.end,
    mute: call.mute,
    levels: call.levels,
  };
}

export function useMainVoice(
  deskId: string | undefined,
  onOpenChat: () => void,
  composerShown = true,
) {
  const call = useVoiceCall(deskId);
  const [stage, setStage] = useState(false);
  const idle = call.state.phase === "idle" && !call.state.problem;
  useEffect(() => {
    if (idle) setStage(false);
    else if (!composerShown) call.end();
  }, [idle, composerShown, call.end]);
  const start = (opening?: VoiceOpening) => {
    setStage(true);
    onOpenChat();
    if (opening === "catchup") call.startCatchup();
    else call.start();
  };
  const voice = {
    ...call,
    start: () => start(),
    onStage: () => setStage(true),
  };
  return {
    voice,
    hearCatchup: () => start("catchup"),
    showStage: stage && !idle,
    closeStage: () => setStage(false),
  };
}
