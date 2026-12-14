import { useEffect, useRef, useState, useSyncExternalStore } from "react";

type Recognition = {
  lang: string;
  continuous: boolean;
  interimResults: boolean;
  onresult:
    | ((e: { results: ArrayLike<ArrayLike<{ transcript: string }>> }) => void)
    | null;
  onend: (() => void) | null;
  onerror: ((e: { error?: string }) => void) | null;
  start: () => void;
  stop: () => void;
};
export type SpeechApi = new () => Recognition;
const speechApi = (): SpeechApi | undefined => {
  if (typeof window === "undefined") return undefined;
  const w = window as unknown as Record<string, SpeechApi>;
  return w.SpeechRecognition ?? w.webkitSpeechRecognition;
};

/** How long a pause in speech is taken as the end of the message, which is then sent; a setting kept on this device. */
const SILENCE_KEY = "frontdesk:sendAfterSilence";
const SILENCE_CHANGED = "frontdesk-send-after-silence";
export const SILENCE_CHOICES = [2, 3, 4, 5, 6, 7, 8, 9, 10];
const DEFAULT_SILENCE = 3;
// storage a browser blocks keeps the default
const silenceSeconds = () => {
  try {
    const n = Number(localStorage.getItem(SILENCE_KEY));
    return SILENCE_CHOICES.includes(n) ? n : DEFAULT_SILENCE;
  } catch {
    return DEFAULT_SILENCE;
  }
};
const onSilenceChange = (changed: () => void) => {
  window.addEventListener("storage", changed);
  window.addEventListener(SILENCE_CHANGED, changed);
  return () => {
    window.removeEventListener("storage", changed);
    window.removeEventListener(SILENCE_CHANGED, changed);
  };
};
export function useSilenceSeconds() {
  const seconds = useSyncExternalStore(
    onSilenceChange,
    silenceSeconds,
    () => DEFAULT_SILENCE,
  );
  const set = (n: number) => {
    try {
      localStorage.setItem(SILENCE_KEY, String(n));
    } catch {}
    window.dispatchEvent(new Event(SILENCE_CHANGED));
  };
  return [seconds, set] as const;
}

/** Whether this browser can listen; the silence setting shows only where it can (the mic on a touch screen always shows, and
 * explains the keyboard's mic where it can't). */
export const useSpeechSupported = () =>
  useSyncExternalStore(
    () => () => {},
    () => speechApi() !== undefined,
    () => false,
  );

// what a failed start or a recognition error says under the chat box, by the Web Speech error code. Our own stop removes the
// handlers first, so every error that arrives is real, "aborted" included (the browser or the phone cut it off).
const KEYBOARD = "or use the mic on the keyboard";
export function dictationProblem(code: string | undefined): string {
  switch (code) {
    case "aborted":
      return "Dictation was interrupted. Tap the mic to try again.";
    case "unsupported":
      return `This browser can't take dictation here; type, ${KEYBOARD}.`;
    case "not-allowed":
      return `Microphone access is off for this site. Allow it in the browser's settings, ${KEYBOARD}.`;
    case "service-not-allowed":
      return `Speech recognition isn't available here (on an iPhone, turn on Siri & Dictation), ${KEYBOARD}.`;
    case "audio-capture":
      return `No microphone was found; ${KEYBOARD}.`;
    case "network":
      return "Dictation couldn't reach the speech service. Try again.";
    case "no-speech":
      return "Didn't hear anything. Tap the mic and speak.";
    default:
      return `Dictation stopped (${code || "unknown error"}). Try again, ${KEYBOARD}.`;
  }
}

export type DictationState = { listening: boolean; problem: string | null };

/** How long a recognition may listen without hearing a word before it is ended with "Didn't hear anything": iOS Safari can
 * stay silent with no result, error or end, which left the mic pulsing and the box empty. */
export const NO_SPEECH_MS = 10_000;

/** iPhone and iPad (iPadOS reports itself as a Mac with touch). Their Safari speech recognition, which every iOS browser relies on,
 * is unreliable in continuous mode: words often arrive only when it stops, or stop arriving after the first phrase. One
 * utterance at a time is what it does well, so there it ends at the pause and hands over the words. */
export const isAppleTouch = (ua: string, touchPoints: number) =>
  /iPhone|iPad|iPod/.test(ua) || (ua.includes("Macintosh") && touchPoints > 1);

const appleTouch = () =>
  typeof navigator !== "undefined" &&
  isAppleTouch(navigator.userAgent, navigator.maxTouchPoints);

const heard = (e: { results: ArrayLike<ArrayLike<{ transcript: string }>> }) =>
  Array.from(e.results)
    .map((x) => x[0]?.transcript ?? "")
    .join(" ")
    .replace(/\s+/g, " ")
    .trim();

/** The dictation itself, outside React: start and stop one recognition at a time, send on silence, and report every state,
 * including why it failed, through onState. */
export function dictation({
  api,
  calls,
  silence,
  lang,
  continuous = () => true,
  noSpeechMs = NO_SPEECH_MS,
  onState,
}: {
  api: () => SpeechApi | undefined;
  calls: {
    current: { onSpeech: (said: string) => void; onSilence: () => void };
  };
  silence: () => number;
  lang: () => string;
  /** Keep listening across pauses (false on iOS, see isAppleTouch). */
  continuous?: () => boolean;
  /** Stop after this long with nothing heard; 0 leaves it to the browser (which on iOS can wait forever). */
  noSpeechMs?: number;
  onState: (s: DictationState) => void;
}) {
  let active: Recognition | null = null;
  // one stopped by a tap on the mic, still handing over its last words
  let finishing: Recognition | null = null;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const detach = (r: Recognition) => {
    r.onresult = null;
    r.onend = null;
    r.onerror = null;
    if (finishing === r) finishing = null;
  };
  const end = (r: Recognition, problem: string | null = null) => {
    detach(r);
    r.stop();
    if (active === r) active = null;
    onState({ listening: false, problem });
  };
  // a stop by hand (typing, Send, another desk) also clears a problem left by one that already ended; words still on their
  // way are dropped, so nothing lands in a box that was just sent or edited
  const stop = () => {
    clearTimeout(timer);
    if (finishing) detach(finishing);
    if (active) end(active);
    else onState({ listening: false, problem: null });
  };
  // a tap on the mic while listening (or nothing heard for a while): it stops listening at once, and the words the browser
  // still holds (iOS Safari often gives them only now) still land in the box, clearing the problem shown. Nothing is sent.
  const finish = (problem: string | null = null) => {
    const r = active;
    if (!r) return stop();
    clearTimeout(timer);
    active = null;
    finishing = r;
    r.onerror = null;
    r.onresult = (e) => {
      if (finishing !== r) return;
      const said = heard(e);
      if (!said) return;
      calls.current.onSpeech(said);
      if (problem) {
        problem = null;
        onState({ listening: false, problem });
      }
    };
    r.onend = () => detach(r);
    r.stop();
    onState({ listening: false, problem });
  };
  const start = () => {
    // a pause left running by one that Safari ended must not send in the middle of this one
    clearTimeout(timer);
    // nor may the last words of one stopped by a tap land after this one's
    if (finishing) detach(finishing);
    const Api = api();
    if (!Api) {
      onState({ listening: false, problem: dictationProblem("unsupported") });
      return;
    }
    const r = new Api();
    r.lang = lang();
    r.continuous = continuous();
    r.interimResults = true;
    let problem: string | null = null;
    const quiet = () => {
      clearTimeout(timer);
      timer = setTimeout(() => {
        // what was heard is still sent; an error reported meanwhile stays on screen
        if (active === r) end(r, problem);
        calls.current.onSilence();
      }, silence() * 1000);
    };
    r.onresult = (e) => {
      // only the current one fills the box: never a late result from one that ended
      if (active !== r) return;
      calls.current.onSpeech(heard(e));
      quiet();
    };
    // Safari can end on its own; the silence timer still sends what was said. Only the current one changes the button.
    r.onerror = (e) => {
      if (active !== r) return;
      problem = dictationProblem(e?.error);
      onState({ listening: true, problem });
    };
    r.onend = () => {
      if (active !== r) return;
      active = null;
      onState({ listening: false, problem });
    };
    active = r;
    onState({ listening: true, problem: null });
    try {
      // called in the tap itself, with nothing awaited first: Safari asks for the microphone and speech only from a tap
      r.start();
    } catch (e) {
      active = null;
      onState({
        listening: false,
        problem: dictationProblem((e as { name?: string })?.name),
      });
      return;
    }
    // nothing heard: stop rather than listen forever, keeping any words Safari hands over as it stops, and say why (an error
    // already reported stays). The first word replaces this timer.
    if (noSpeechMs > 0)
      timer = setTimeout(() => {
        if (active === r) finish(problem ?? dictationProblem("no-speech"));
      }, noSpeechMs);
  };
  return { stop, toggle: () => (active ? finish() : start()) };
}

/** The browser's own speech recognition (Safari's on an iPhone or iPad): onSpeech gets everything said so far while it is
 * spoken, and onSilence fires once speech has paused for the chosen seconds after something was heard. A tap on the mic stops
 * it and keeps the words still coming; nothing is sent then, nor by silence before any word. A failure shows as problem, never
 * silently. */
export function useDictation(
  onSpeech: (said: string) => void,
  onSilence: () => void,
) {
  const [state, setState] = useState<DictationState>({
    listening: false,
    problem: null,
  });
  const supported = useSpeechSupported();
  // results that arrive after the composer moved to another desk must reach the current one
  const calls = useRef({ onSpeech, onSilence });
  calls.current = { onSpeech, onSilence };
  const [d] = useState(() =>
    dictation({
      api: speechApi,
      calls,
      silence: silenceSeconds,
      lang: () => navigator.language,
      // iOS gets one utterance at a time and the no-speech stop; every other browser keeps listening as it did
      continuous: () => !appleTouch(),
      noSpeechMs: appleTouch() ? NO_SPEECH_MS : 0,
      onState: setState,
    }),
  );
  useEffect(() => d.stop, [d]);
  return { supported, ...state, stop: d.stop, toggle: d.toggle };
}
