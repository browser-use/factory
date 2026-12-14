// Voice calls with the person's Front desk (task voice-desk). The voice engine (Settings › General › Voice engine:
// GPT-Live or Gemini 4 Live) only listens and speaks; every request goes into the Front desk chat as the person's own
// message, marked spoken, and the desk's reply to it is handed back for the engine to say. Spoken words never approve
// anything: the service refuses them as approvals, and the desk shows the card for a tap.
// Our backend mints what one call needs (POST /admin/factory/front-desk/voice/call) through exe.dev integrations, so no
// provider key reaches the page; audio then goes between the browser and the provider.
import {
  artifactIdOf,
  type ChatMedia,
  type ChatView,
  type ReplyFile,
} from "@/lib/front-desk";
import { micProblem, type LiveProblem, type LiveSocket } from "./liveDictation";

export type VoiceEngine = "gpt-live" | "gemini-live";

/** A card action the person asked for in the call, shown with a big Confirm (task voice-approvals): a tap, or "confirm"
 * alone said within 10 seconds of it being armed (after 2 s on screen), carries it out on the service. */
export type VoicePending = {
  id: string;
  /** The person's spoken message it answers. */
  request_id: string;
  /** A spoken "confirm" may answer it (a service switch, off until step 2); otherwise only a tap. */
  spoken: boolean;
  /** Shown long enough: a spoken "confirm" now counts, until armed_at plus 10 seconds. */
  armed: boolean;
  armed_at?: string;
  /** A spoken "confirm" missed its time: only the tap answers it now. */
  spent?: boolean;
  /** This action can only be confirmed from the card, not in a web call. */
  face_id?: boolean;
  card: string;
  title: string;
  kind: "approve" | "choose" | "changes" | "backlog" | "cancelled" | "done";
  choice?: string;
  readback: string;
  expires_at: string;
};

export const VOICE_ENGINES: Record<
  VoiceEngine,
  { name: string; line: string }
> = {
  "gpt-live": { name: "GPT-Live", line: "OpenAI, about $3 an hour of talk" },
  "gemini-live": {
    name: "Gemini 4 Live",
    line: "Google, about $0.84 an hour of talk",
  },
};
export const DEFAULT_VOICE_ENGINE: VoiceEngine = "gpt-live";
export const isVoiceEngine = (v: unknown): v is VoiceEngine =>
  typeof v === "string" && v in VOICE_ENGINES;

export type VoiceCallStart = {
  engine: VoiceEngine;
  model: string;
  sdp?: string;
  token?: string;
  url?: string;
  setup?: unknown;
  /** Gemini: the call's earlier turns, sent right after the setup (task voice-seed-context). */
  seed?: unknown;
};

export type CallPhase = "idle" | "connecting" | "live";
/** Why a call stopped: a problem, or silence (task voice-call-guard): nothing said either way for SILENCE_MS. */
export type VoiceProblem = LiveProblem | "silence";
/** Why a call ended, for the service's call log (voice_calls.go). */
export type EndReason = "user" | "silence" | "engine" | "page closed";
/** A live call with nothing said by the person or Front desk for this long hangs up, in ms. */
export const SILENCE_MS = 5 * 60_000;
/** How often a live call looks for that silence, in ms. */
export const SILENCE_CHECK_MS = 250;
/** What Front desk is doing in a call, for its face (task voice-character): listening, thinking while the desk has the
 * request, interrupted for a moment when the person speaks over it, or working while a worker has it. Nothing sets
 * working yet: it comes with background hand-offs (task voice-seamless). Speaking is read from the sound of Front desk's
 * voice (levels()), so the face moves with the words. */
export type Talk = "listening" | "thinking" | "interrupted" | "working";
export type CallState = {
  phase: CallPhase;
  problem: VoiceProblem | null;
  /** What the person is saying now, until it goes to the desk. */
  heard: string;
  muted: boolean;
  /** When the call went live (ms since the epoch), for the timer. */
  since: number | null;
  talk: Talk;
  /** Front desk's words in its current turn, as the engine says them: the caption. */
  said: string;
  /** The last request handed to the desk, shown under the caption. */
  asked: string;
};
export const IDLE_CALL: CallState = {
  phase: "idle",
  problem: null,
  heard: "",
  muted: false,
  since: null,
  talk: "listening",
  said: "",
  asked: "",
};
/** How long the interrupted face shows before Front desk listens, in ms. */
export const INTERRUPTED_MS = 700;
/** Front desk counts as speaking for this long after its last words or sound, in ms: the gaps between words. */
const SPEAKING_HOLD_MS = 600;
/** The person's words this long after Front desk began answering start a new turn, in ms; earlier ones are the transcript of
 * the same request catching up, which on GPT-Live lands about 0.3 s after Front desk's first words (task voice-timing). */
export const TURN_GAP_MS = 1000;
/** A level above this is Front desk's voice, not line noise. */
export const SOUND_FLOOR = 0.04;

/** How loud a stream is now, from 0 to 1. */
export type Meter = { level: () => number; close: () => void };

/** The Front desk side: send the person's words as their spoken message, and wait for the desk's reply to it. */
export type DeskBridge = {
  /** heardAt: when the person began saying these words, on the page's clock (none when not known). */
  ask: (words: string, heardAt?: number) => Promise<string>;
  reply: (message: string, signal: AbortSignal) => Promise<string>;
  /** When the message was stored and the desk's reply to it started and ended, on the service's clock, once reply()
   * found it. */
  times?: (message: string) => DeskTimes;
};

/** Desk moments of a turn, as the service's times (ISO 8601). */
export type DeskTimes = {
  delivered?: string;
  reply_start?: string;
  reply_end?: string;
};

/** The moments the page sees in a turn, in ms on its monotonic clock (task voice-timing): the person's last words, Front desk's
 * first words, the engine handing the request off, the words going to the desk, the desk's reply found, Front desk's first
 * words after it and Front desk's last words. No words or audio are kept. */
export type PageMark =
  | "speech_end"
  | "first_voice"
  | "handoff"
  | "sent"
  | "reply_seen"
  | "answer_voice"
  | "voice_end";

/** One finished turn of a call, for POST /factory/voice/turn; now is the page's clock when it is sent, so the service
 * can put the page's moments on its own clock. */
export type TurnTiming = {
  call: string;
  turn: number;
  engine: VoiceEngine;
  message: string;
  now: number;
  page: Partial<Record<PageMark, number>>;
  desk: DeskTimes;
  /** The SHA-256 (hex) of the desk's reply the call said back, never its words: the next call's context may carry that
   * reply only while its text still has this hash (task voice-seed-context). */
  said?: string;
};

/** The hex SHA-256 of text, or undefined where the browser has no Web Crypto. */
export const sha256Hex = async (text: string) => {
  try {
    const sum = await crypto.subtle.digest(
      "SHA-256",
      new TextEncoder().encode(text),
    );
    return [...new Uint8Array(sum)]
      .map((b) => b.toString(16).padStart(2, "0"))
      .join("");
  } catch {
    return undefined;
  }
};

/** The bits of an RTCPeerConnection and its data channel a GPT-Live call uses. */
export type Channel = {
  readyState: string;
  onopen: (() => void) | null;
  onmessage: ((e: { data: unknown }) => void) | null;
  send: (data: string) => void;
};
export type Peer = {
  createDataChannel: (label: string) => Channel;
  /** Adds the mic and returns the local offer once ICE gathering is done. */
  offer: (mic: MediaStream) => Promise<string>;
  answer: (sdp: string) => Promise<void>;
  onfail: (() => void) | null;
  close: () => void;
  /** How loud Front desk's voice is now (the remote audio). */
  level?: () => number;
};

export type CallDeps = {
  /** call: the page's id for the call, which the service logs it under. */
  start: (
    engine: VoiceEngine,
    sdp: string | undefined,
    call: string,
    opening?: VoiceOpening,
  ) => Promise<VoiceCallStart>;
  /** Tells the service a call it started has ended, and why (once per call). */
  ended?: (call: string, reason: EndReason) => void;
  mic: () => Promise<MediaStream>;
  peer: () => Peer;
  socket: (url: string) => LiveSocket;
  /** Feeds the mic as 16-bit samples at rate; returns what stops it and frees the mic. */
  capture: (
    stream: MediaStream,
    onPcm: (pcm: Int16Array) => void,
    rate: number,
  ) => Promise<() => void>;
  /** Plays 24 kHz 16-bit samples after what is queued; stop() drops the queue (the person spoke over it). */
  speaker: () => {
    play: (pcm: Int16Array) => void;
    stop: () => void;
    close: () => void;
    level?: () => number;
  };
  /** Meters the person's mic, for the listening glow; none in tests. */
  meter?: (stream: MediaStream) => Meter;
  desk: DeskBridge;
  /** Takes each finished turn's timing; none in tests that don't look. */
  timing?: (turn: TurnTiming) => void;
  /** The page's monotonic clock in ms (performance.now). */
  clock?: () => number;
  /** How long after a hand-off to the desk the last words of the request may still arrive, in ms. */
  settle?: number;
  now?: () => number;
};

export type VoiceOpening = "catchup";

/** A reply is said in at most this many characters (GPT-Live takes 500 tokens a hand-back). */
export const SPOKEN_REPLY_MAX = 1500;

const CUT = ". The rest is in the chat.";

/** A Markdown image, a title and one level of brackets in its words included; voice_seed.go (mdPicture) drops the same. */
const PICTURE = /!\[(?:[^[\]\n]|\[[^[\]\n]*\])*\]\([^)]*\)/g;

export const spokenReply = (text: string) => {
  // what a person hears: no Markdown marks, links as their words, the first part of a long reply
  const plain = text
    .replace(/```[\s\S]*?```/g, " ")
    .replace(PICTURE, " ")
    .replace(/\[([^\]]+)\]\([^)]+\)/g, "$1")
    .replace(/[*_`#>|]/g, "")
    .replace(/\s+/g, " ")
    .trim();
  if (plain.length <= SPOKEN_REPLY_MAX) return plain;
  return `${plain.slice(0, SPOKEN_REPLY_MAX - CUT.length).replace(/\s\S*$/, "")}${CUT}`;
};

const b64 = (bytes: Uint8Array) => {
  let s = "";
  for (let i = 0; i < bytes.length; i += 0x8000)
    s += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return btoa(s);
};
const unb64 = (s: string) => {
  const bin = atob(s);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return new Int16Array(out.buffer, 0, out.length >> 1);
};

const parse = (data: unknown): Record<string, unknown> | null => {
  if (typeof data !== "string") return null;
  try {
    const v = JSON.parse(data);
    return v && typeof v === "object" ? (v as Record<string, unknown>) : null;
  } catch {
    return null;
  }
};
const str = (v: unknown) => (typeof v === "string" ? v : "");

/**
 * One voice call at a time, outside React. start(engine) opens it; end() closes it and frees the mic. Every request the
 * engine hands off goes to the desk as the words the person said since the last hand-off.
 */
export function voiceCall(deps: CallDeps, onState: (s: CallState) => void) {
  let state: CallState = IDLE_CALL;
  const teardown: (() => void)[] = [];
  let aborts = new AbortController();
  let mic: MediaStream | null = null;
  let generation = 0;
  const now = deps.now ?? Date.now;
  let micMeter: Meter | null = null;
  let postLevel: () => number = () => 0;
  let cut: ReturnType<typeof setTimeout> | undefined;
  const set = (patch: Partial<CallState>) => {
    state = { ...state, ...patch };
    onState(state);
  };

  // the timing of the turn under way: it starts with the person's words and ends when they speak again after Front desk
  // answered, or when the call ends
  const clock = deps.clock ?? (() => performance.now());
  let engine: VoiceEngine = "gpt-live";
  let callId = "";
  let turns = 0;
  // the call the service has started and logged: its end is reported once
  let logged = "";
  const report = (reason: EndReason) => {
    if (logged) deps.ended?.(logged, reason);
    logged = "";
  };
  // the calls being started, by generation, with why each ended meanwhile (null while it has not)
  const minting = new Map<number, EndReason | null>();
  const mint = async (
    g: number,
    engine: VoiceEngine,
    sdp?: string,
    opening?: VoiceOpening,
  ) => {
    const id = callId;
    minting.set(g, null);
    try {
      return await deps.start(engine, sdp, id, opening);
    } finally {
      // the service started this call: an end while it was starting already ran, so that end is reported here
      const why = minting.get(g);
      minting.delete(g);
      if (live(g)) logged = id;
      else deps.ended?.(id, why ?? "user");
    }
  };
  // when the person or Front desk last said anything, or the desk last had a request out
  let lastActive = 0;
  type Turn = {
    message: string;
    page: Partial<Record<PageMark, number>>;
    desk: DeskTimes;
    /** requests the engine handed to the desk whose replies are not back: while any is, words said stay in this turn */
    waiting: number;
    /** the first request's reply as it is said, and its hash once the engine was handed it */
    reply?: string;
    said?: string;
    /** the hash being worked out: the turn is sent once it is done */
    hashing?: Promise<void>;
    /** when the person began the words handed off */
    heardAt?: number;
  };
  let turn: Turn | null = null;
  // Front desk spoke since the person's last words: their next words are where a new turn can begin
  let replied = false;
  const mark = (t: Turn | null, name: PageMark, again = false) => {
    if (t && (again || t.page[name] === undefined)) t.page[name] = clock();
  };
  const newTurn = (): Turn => ({
    message: "",
    page: {},
    desk: {},
    waiting: 0,
  });
  const handedOff = () => {
    turn ??= newTurn();
    mark(turn, "handoff");
    turn.waiting++;
    return turn;
  };
  const finishTurn = () => {
    const t = turn;
    turn = null;
    if (
      !t ||
      (t.page.first_voice === undefined && t.page.handoff === undefined)
    )
      return;
    const call = callId;
    const n = ++turns;
    const which = engine;
    // now is read when the turn is sent, so the service places the page's moments right after a wait for the hash
    const post = () =>
      deps.timing?.({
        call,
        turn: n,
        engine: which,
        message: t.message,
        now: clock(),
        page: t.page,
        desk: t.desk,
        ...(t.said ? { said: t.said } : {}),
      });
    if (t.hashing) void t.hashing.then(post);
    else post();
  };
  // the engine took content to say (sent is false when its channel had closed): when it is the turn's desk reply, its
  // hash goes with the turn
  const saidBack = (t: Turn, content: string, sent: boolean) => {
    if (sent && t.reply === content)
      t.hashing = sha256Hex(content).then((h) => {
        t.said = h;
      });
  };

  const end = (
    problem: VoiceProblem | null = null,
    reason: EndReason = problem === "silence"
      ? "silence"
      : problem
        ? "engine"
        : "user",
  ) => {
    if (minting.get(generation) === null) minting.set(generation, reason);
    report(reason);
    finishTurn();
    generation++;
    aborts.abort();
    aborts = new AbortController();
    for (const f of teardown.splice(0).reverse()) {
      try {
        f();
      } catch {
        // already closed
      }
    }
    if (mic) for (const t of mic.getTracks()) t.stop();
    mic = null;
    micMeter = null;
    postLevel = () => 0;
    clearTimeout(cut);
    said = "";
    fresh = true;
    lastSaid = 0;
    set({ ...IDLE_CALL, problem });
  };
  const live = (g: number) => g === generation;
  // the call is live: it hangs up once neither side has said anything for SILENCE_MS, while no request is with the desk
  const goLive = (g: number) => {
    set({ phase: "live", since: now() });
    lastActive = now();
    const timer = setInterval(() => {
      if (!live(g)) return;
      if (speaking() || (turn?.waiting ?? 0) > 0) lastActive = now();
      else if (now() - lastActive >= SILENCE_MS) end("silence");
    }, SILENCE_CHECK_MS);
    teardown.push(() => clearInterval(timer));
  };

  // Front desk's words this turn: the next turn's first words replace them, so the caption shows the turn being said
  let said = "";
  let fresh = true;
  let lastSaid = 0;
  const say = (words: string) => {
    if (fresh) said = "";
    fresh = false;
    said += words;
    lastSaid = now();
    lastActive = lastSaid;
    if (turn) {
      mark(turn, "first_voice");
      if (turn.page.reply_seen !== undefined) mark(turn, "answer_voice");
      mark(turn, "voice_end", true);
      replied = true;
    }
    set({ said: said.trim() });
  };
  const speaking = () =>
    postLevel() > SOUND_FLOOR || now() - lastSaid < SPEAKING_HOLD_MS;
  const interrupted = () => {
    clearTimeout(cut);
    fresh = true;
    set({ talk: "interrupted" });
    cut = setTimeout(() => {
      if (state.talk === "interrupted") set({ talk: "listening" });
    }, INTERRUPTED_MS);
  };

  // the words said since the last hand-off: the person's own, which is what the desk gets
  let heard = "";
  // when the person began the words not yet handed off: a card's spoken confirm counts only for what was on screen then
  let heardFrom: number | undefined;
  const hear = (words: string) => {
    // speaking over Front desk cuts it off: GPT-Live stops its audio itself and sends no event for it
    if (speaking()) interrupted();
    fresh = true;
    // words once Front desk has been answering a while start the next turn; words while the desk works on this one stay in it,
    // and so do the request's last words when their transcript arrives just after Front desk began
    // decided on the first words after Front desk spoke, so one utterance is never cut in two
    const began = turn?.page.first_voice;
    if (
      replied &&
      turn &&
      turn.waiting === 0 &&
      began !== undefined &&
      clock() - began >= TURN_GAP_MS
    )
      finishTurn();
    replied = false;
    turn ??= newTurn();
    if (turn.page.handoff === undefined) mark(turn, "speech_end", true);
    if (!heard.trim() && words.trim()) heardFrom = now();
    if (words.trim()) lastActive = now();
    heard += words;
    set({ heard: heard.trim() });
  };
  const takeHeard = async (g: number, fallback: string, t: Turn) => {
    await new Promise((r) => setTimeout(r, deps.settle ?? 400));
    if (!live(g)) return "";
    // the engine's own words for the request (no transcript of the person's) have no start time
    t.heardAt = heard.trim() ? heardFrom : undefined;
    heardFrom = undefined;
    const words = heard.trim() || fallback.trim();
    heard = "";
    set({ heard: "" });
    return words;
  };
  /** Sends the request to the desk and resolves to what to say back: the desk's reply, or why there is none. */
  const handOff = async (g: number, words: string, t: Turn) => {
    if (!words) {
      t.waiting--;
      return "I didn't catch that. Could you say it again?";
    }
    const signal = aborts.signal;
    fresh = true;
    set({ talk: "thinking", asked: words });
    // a turn times its first request, the first sent; another out at the same time keeps none of its moments
    const first = t.page.sent === undefined;
    mark(t, "sent");
    try {
      const id = await deps.desk.ask(words, t.heardAt);
      if (!live(g)) return "";
      if (first) t.message = id;
      const reply = await deps.desk.reply(id, signal);
      if (first) {
        // the reply, or the page giving up on it: what Front desk says next
        mark(t, "reply_seen");
        t.desk = deps.desk.times?.(id) ?? {};
        // only a reply the desk wrote: not the page giving up on one
        if (t.desk.reply_end) t.reply = spokenReply(reply);
      }
      return spokenReply(reply);
    } catch {
      return live(g)
        ? "I couldn't reach your Front desk. Your words are in the chat."
        : "";
    } finally {
      t.waiting--;
      if (live(g) && state.talk === "thinking") set({ talk: "listening" });
    }
  };

  const gptLive = async (g: number, stream: MediaStream) => {
    const pc = deps.peer();
    teardown.push(() => pc.close());
    postLevel = () => pc.level?.() ?? 0;
    const dc = pc.createDataChannel("oai-events");
    pc.onfail = () => live(g) && end("engine");
    let n = 0;
    const send = (event: Record<string, unknown>) => {
      if (dc.readyState !== "open") return false;
      dc.send(JSON.stringify({ event_id: `fd_${++n}`, ...event }));
      return true;
    };
    dc.onmessage = (e) => {
      const ev = parse(e.data);
      if (!ev || !live(g)) return;
      switch (ev.type) {
        case "session.started":
          goLive(g);
          break;
        case "session.input_transcript.delta":
          hear(str(ev.delta));
          break;
        case "session.output_transcript.delta":
          say(str(ev.delta));
          break;
        case "session.delegation.created": {
          const id = str((ev.delegation as Record<string, unknown>)?.id);
          if (!id) break;
          // no spoken "let me check" while the desk works: an empty thinking append cancels the
          // engine's pending acknowledgement without asking it to speak (GPT-Live guide, live delegation)
          send({
            type: "session.thinking.append",
            delegation_id: id,
            content: "",
          });
          const t = handedOff();
          void takeHeard(g, "", t)
            .then((words) => handOff(g, words, t))
            .then((content) => {
              if (content && live(g)) {
                // the reply is Front desk's next turn: its words start a new caption
                fresh = true;
                const sent = send({
                  type: "session.commentary.append",
                  delegation_id: id,
                  content,
                });
                saidBack(t, content, sent);
              }
            });
          break;
        }
        case "session.closed":
          // the engine closed it: the person's End tears the call down before any close arrives
          end(null, "engine");
          break;
      }
    };
    teardown.push(() => send({ type: "session.close" }));
    const offer = await pc.offer(stream);
    // ended while the offer was gathering: no provider session is opened for it
    if (!live(g)) return;
    const call = await mint(g, "gpt-live", offer);
    if (!live(g)) return;
    if (!call.sdp) throw { name: "engine" };
    await pc.answer(call.sdp);
  };

  const gemini = async (
    g: number,
    stream: MediaStream,
    opening?: VoiceOpening,
  ) => {
    const call = await mint(g, "gemini-live", undefined, opening);
    if (!live(g)) return;
    if (!call.token || !call.url) throw { name: "engine" };
    const speaker = deps.speaker();
    teardown.push(() => speaker.close());
    postLevel = () => speaker.level?.() ?? 0;
    const ws = deps.socket(
      `${call.url}?access_token=${encodeURIComponent(call.token)}`,
    );
    teardown.push(() => ws.close());
    const send = (msg: unknown) => {
      if (ws.readyState !== 1) return false;
      ws.send(JSON.stringify(msg));
      return true;
    };
    let stopCapture: (() => void) | null = null;
    ws.onopen = () => send(call.setup);
    ws.onerror = () => live(g) && end("engine");
    // the person's End or leaving the page ends the generation first, so a close that finds the call still live is a drop
    ws.onclose = () => live(g) && end("engine");
    ws.onmessage = async (e) => {
      const data =
        typeof e.data === "string" ? e.data : await (e.data as Blob)?.text?.();
      const msg = parse(data);
      if (!msg || !live(g)) return;
      if (msg.setupComplete) {
        // the seed goes first: prior turns for context, plus the opening prompt for a catch-up
        if (call.seed) send(call.seed);
        goLive(g);
        try {
          stopCapture = await deps.capture(
            stream,
            (pcm) => {
              if (!state.muted)
                send({
                  realtimeInput: {
                    audio: {
                      data: b64(
                        new Uint8Array(
                          pcm.buffer,
                          pcm.byteOffset,
                          pcm.byteLength,
                        ),
                      ),
                      mimeType: "audio/pcm;rate=16000",
                    },
                  },
                });
            },
            16000,
          );
        } catch {
          if (live(g)) end("engine");
          return;
        }
        // ended while the audio was starting: this call's teardown already ran, so stop it here
        if (!live(g)) stopCapture();
        else teardown.push(() => stopCapture?.());
        return;
      }
      const content = msg.serverContent as Record<string, unknown> | undefined;
      if (content) {
        if (content.interrupted) {
          speaker.stop();
          interrupted();
        }
        const input = content.inputTranscription as
          | Record<string, unknown>
          | undefined;
        if (input) hear(str(input.text));
        const output = content.outputTranscription as
          | Record<string, unknown>
          | undefined;
        if (output) say(str(output.text));
        if (content.turnComplete) fresh = true;
        const turn = content.modelTurn as
          | { parts?: { inlineData?: { data?: string } }[] }
          | undefined;
        for (const p of turn?.parts ?? []) {
          const audio = p.inlineData?.data;
          if (audio) {
            speaker.play(unb64(audio));
            lastActive = now();
          }
        }
      }
      const tool = msg.toolCall as
        | {
            functionCalls?: {
              id?: string;
              name?: string;
              args?: { request?: string };
            }[];
          }
        | undefined;
      for (const fc of tool?.functionCalls ?? []) {
        if (!live(g)) return;
        if (fc.name !== "ask_front_desk" || !fc.id) continue;
        const t = handedOff();
        const words = await takeHeard(g, fc.args?.request ?? "", t);
        const result = await handOff(g, words, t);
        if (result && live(g)) fresh = true;
        if (result && live(g)) {
          const sent = send({
            toolResponse: {
              functionResponses: [
                {
                  id: fc.id,
                  name: fc.name,
                  response: { result, scheduling: "INTERRUPT" },
                },
              ],
            },
          });
          saidBack(t, result, sent);
        }
      }
    };
  };

  return {
    get state() {
      return state;
    },
    async start(picked: VoiceEngine, opening?: VoiceOpening) {
      if (state.phase !== "idle") return;
      const which = opening === "catchup" ? "gemini-live" : picked;
      const g = ++generation;
      heard = "";
      engine = which;
      callId = crypto.randomUUID();
      turns = 0;
      set({ ...IDLE_CALL, phase: "connecting" });
      try {
        // a stream that arrives after End (or for an earlier call) is stopped at once and never replaces this call's
        const stream = await deps.mic();
        if (!live(g)) {
          for (const t of stream.getTracks()) t.stop();
          return;
        }
        mic = stream;
        const meter = deps.meter?.(stream) ?? null;
        if (meter) {
          micMeter = meter;
          teardown.push(() => meter.close());
        }
        await (which === "gemini-live"
          ? gemini(g, stream, opening)
          : gptLive(g, stream));
      } catch (e) {
        if (live(g)) end(micProblem(e));
      }
    },
    /** How loud the person (you) and Front desk are now, 0 to 1, read each frame by Front desk's face. */
    levels() {
      return {
        you: state.muted ? 0 : (micMeter?.level() ?? 0),
        post: postLevel(),
      };
    },
    mute(muted: boolean) {
      if (mic) for (const t of mic.getAudioTracks()) t.enabled = !muted;
      set({ muted });
    },
    end: () => end(),
    /** The page is going away: the call ends with it. */
    pageClosed: () => end(null, "page closed"),
  };
}

/* ---------- the browser's side ---------- */

/** The longest side of a screen snapshot, in px: enough to read a page, small enough to send quickly. */
export const SNAPSHOT_MAX = 1600;

/** Whether this browser can take a screen snapshot: a desktop browser with a screen picker. */
export const canSnapshot = () =>
  typeof navigator !== "undefined" &&
  typeof navigator.mediaDevices?.getDisplayMedia === "function" &&
  // a touch-only device (a phone or tablet, whatever its width) has no screen to pick
  !(
    typeof matchMedia === "function" &&
    matchMedia("(any-pointer: fine)").matches === false
  );

/** One picture of the screen, window or tab the person picks in the browser's own picker: the share stops as soon as the frame is taken, and nothing is sent from here. */
export async function screenSnapshot(): Promise<File> {
  const stream = await navigator.mediaDevices.getDisplayMedia({
    video: true,
    audio: false,
  });
  let canvas: HTMLCanvasElement;
  try {
    canvas = document.createElement("canvas");
    const video = document.createElement("video");
    video.muted = true;
    video.playsInline = true;
    video.srcObject = stream;
    await video.play();
    const w = video.videoWidth;
    const h = video.videoHeight;
    if (!w || !h) throw new Error("no picture");
    const scale = Math.min(1, SNAPSHOT_MAX / Math.max(w, h));
    canvas.width = Math.round(w * scale);
    canvas.height = Math.round(h * scale);
    canvas
      .getContext("2d")
      ?.drawImage(video, 0, 0, canvas.width, canvas.height);
  } finally {
    // the frame is drawn (or failed): the share ends now, before the picture is encoded
    for (const t of stream.getTracks()) t.stop();
  }
  // Safari writes PNG where WebP is asked for: name the file by what it got
  const blob = await new Promise<Blob | null>((r) =>
    canvas.toBlob(r, "image/webp", 0.85),
  );
  if (!blob) throw new Error("no picture");
  const type = blob.type || "image/png";
  return new File([blob], `screen.${type === "image/webp" ? "webp" : "png"}`, {
    type,
  });
}

const REPLY_POLL_MS = 1500;
/** How long a call keeps reading a found reply for files whose copies were still being stored, in ms. */
export const MEDIA_WAIT_MS = 20_000;
/** How long a call waits for the desk's reply to one request before saying it is still working, in ms. */
export const REPLY_WAIT_MS = 4 * 60_000;

/** The read-back a spoken message may confirm, and how long after its arm the words' transcript reached the page: the
 * one on screen, armed and in view, since before the person began the words (task voice-approvals); none for words
 * begun earlier or with no known start. */
export const shownWhenHeard = (
  shown: { id: string; since: number } | null,
  heardAt: number | undefined,
) =>
  shown && heardAt !== undefined && heardAt >= shown.since
    ? { id: shown.id, ms: Math.round(heardAt - shown.since) }
    : undefined;

/** What the desk's reply to a spoken request shows in the call:
 * its sent and linked files, and the first ordinary link in its words. It only shows; it never answers a card. */
export type CallVisual = {
  message: string;
  at?: string;
  media: ChatMedia[];
  linked: ReplyFile[];
  views: ChatView[];
  link?: { url: string; label: string; host: string };
};

/** The text without its fenced code blocks, read line by line as Markdown reads them: a fence opens at the start of a
 * line (up to three spaces in) and closes on a line of the same mark, at least as long, and nothing else; an unclosed
 * one runs to the end. */
export const withoutCode = (text: string) => {
  let open = "";
  let quoted = false; // the open fence is inside a quote, which ends with the quote
  const kept: string[] = [];
  for (const line of text.split(/\r?\n/)) {
    // a fence inside a quote or a list item counts too
    const fence =
      /^(?:[ \t]*(?:>|[-*+]|\d+[.)]))*[ \t]*(`{3,}|~{3,})/.exec(line)?.[1] ??
      "";
    if (open && quoted && !/^\s*>/.test(line)) open = "";
    if (open) {
      if (
        fence &&
        fence[0] === open[0] &&
        fence.length >= open.length &&
        line.replace(/^[\s>]*/, "").trim() === fence
      )
        open = "";
    } else if (fence) {
      open = fence;
      quoted = /^\s*>/.test(line);
    } else kept.push(line);
  }
  return kept.join("\n");
};

const LINKS =
  /\[([^\]\n]{1,200})\]\((https?:\/\/[^\s()]*(?:\([^\s()]*\)[^\s()]*)*)\)|https?:\/\/[^\s<>]+/g;

/** Longer links are skipped, never shown cut short. */
const LINK_MAX = 2048;

/** A bare link without the punctuation after it, and without closing brackets it never opened; one pass. */
const trimBare = (url: string) => {
  const count = { "(": 0, ")": 0, "[": 0, "]": 0 } as Record<string, number>;
  for (const c of url) if (c in count) count[c]++;
  let end = url.length;
  while (end > 0) {
    const c = url[end - 1];
    if (".,;:!?'\"".includes(c)) end--;
    else if (c === ")" && count[")"] > count["("]) {
      count[")"]--;
      end--;
    } else if (c === "]" && count["]"] > count["["]) {
      count["]"]--;
      end--;
    } else break;
  }
  return url.slice(0, end);
};

/** Our own sites (the factory, the product, our code): a link there is not from the open web. */
export const isOwnSite = (hostname: string) => {
  return (
    hostname === "github.com" ||
    (typeof window !== "undefined" && hostname === window.location.hostname)
  );
};

/** Beside a link from the open web in a call: the call cannot
 * tell whether the desk searched for that link, so it says how the desk searches when it does, and the voice engines
 * never search. */
export const WEB_SEARCH_NOTE =
  "When your Front desk searches the web it uses Claude web search: only the search words go to Anthropic.";

/** The first valid web link in a reply's words, a Markdown link's text as its label, else the site's name. */
export const firstLink = (text: string): CallVisual["link"] => {
  for (const m of text.replace(PICTURE, " ").matchAll(LINKS)) {
    const url = m[2] ?? trimBare(m[0]);
    if (url.length > LINK_MAX || artifactIdOf(url)) continue;
    try {
      const host = new URL(url).hostname.replace(/^www\./, "");
      if (host) return { url, label: m[1]?.trim() || host, host };
    } catch {
      // not a link after all: try the next one
    }
  }
  return undefined;
};

type DeskItem = {
  id?: string;
  role: string;
  text: string;
  answers?: string;
  hidden?: boolean;
  running?: boolean;
  quiet?: boolean;
};

/** The desk's reply to message in items: never one still being written (its words may be progress) or a [quiet] one. */
export const finishedReply = <T extends DeskItem>(
  items: T[],
  message: string,
) =>
  items.find(
    (it) =>
      it.role === "front-desk" &&
      it.answers === message &&
      !it.hidden &&
      !it.running &&
      !it.quiet &&
      it.text.trim(),
  );

/** The desk as the page reaches it: a spoken message, then its reply found by the message it answers. */
export const deskBridge = (api: {
  send: (words: string, heardAt?: number) => Promise<{ id: string }>;
  replies: (signal: AbortSignal) => Promise<
    {
      id?: string;
      at?: string;
      role: string;
      text: string;
      answers?: string;
      hidden?: boolean;
      running?: boolean;
      quiet?: boolean;
      worked_ms?: number;
      media?: ChatMedia[];
      linked?: ReplyFile[];
      views?: ChatView[];
    }[]
  >;
  /** Each reply's files and link as soon as it is found; null for a reply with none, which clears the last. */
  show?: (visual: CallVisual | null) => void;
  /** How often to read the chat, in ms (tests). */
  poll?: number;
}): DeskBridge => {
  const every = api.poll ?? REPLY_POLL_MS;
  // the desk moments of each message whose reply was found, read from the same chat items
  const times = new Map<string, DeskTimes>();
  // the message whose reply the call shows now: an earlier reply's late file never replaces a later reply's picture
  let latest = "";
  type Found = {
    text: string;
    at?: string;
    media?: ChatMedia[];
    linked?: ReplyFile[];
    views?: ChatView[];
  };
  // what a reply shows, so a later read redraws only when it changed
  const shownKey = (found: Found) =>
    JSON.stringify([
      (found.media ?? []).map((m) => `${m.id}/${m.n}`),
      found.linked ?? [],
      found.views ?? [],
    ]);
  const visualOf = (message: string, found: Found): CallVisual | null => {
    const visual: CallVisual = {
      message,
      at: found.at,
      media: found.media ?? [],
      linked: found.linked ?? [],
      views: found.views ?? [],
      // a link in a code block (a view's data among them) is an example, not the reply's link
      link: firstLink(withoutCode(found.text)),
    };
    return visual.media.length ||
      visual.linked.length ||
      visual.views.length ||
      visual.link
      ? visual
      : null;
  };
  // the service leaves a file out of the reply until its copy is stored (media.go), so the call keeps reading that
  // reply for a while and shows the files it gains
  const watchMedia = async (
    message: string,
    shown: string,
    pick: (items: Awaited<ReturnType<typeof api.replies>>) => Found | undefined,
    signal: AbortSignal,
  ) => {
    const until = Date.now() + MEDIA_WAIT_MS;
    const current = () =>
      !signal.aborted && latest === message && Date.now() < until;
    while (current()) {
      await new Promise((r) => setTimeout(r, every));
      // a newer reply, the end of the call or the time running out during the wait: no further read
      if (!current()) return;
      let items: Awaited<ReturnType<typeof api.replies>>;
      try {
        items = await api.replies(signal);
      } catch {
        continue;
      }
      // a read that ends after a newer reply, the call or the window shows nothing
      if (!current()) return;
      const found = pick(items);
      if (found && shownKey(found) !== shown) {
        shown = shownKey(found);
        api.show?.(visualOf(message, found));
      }
    }
  };

  // one spoken message at a time, in the order said: a confirm never overtakes the words before it (voice_cards.go)
  let sending: Promise<unknown> = Promise.resolve();
  return {
    ask: (words, heardAt) => {
      const sent = sending.then(() => api.send(words, heardAt));
      sending = sent.catch(() => {});
      return sent.then((r) => r.id);
    },
    reply: async (message, signal) => {
      const until = Date.now() + REPLY_WAIT_MS;
      while (!signal.aborted && Date.now() < until) {
        const items = await api.replies(signal);
        // a poll that ends after the call was cancelled shows nothing
        if (signal.aborted) break;
        const found = finishedReply(items, message);
        if (found) {
          const end = found.at ? Date.parse(found.at) : NaN;
          const iso = (ms: number) =>
            // a time out of range leaves that moment out, never the reply
            Number.isFinite(ms) && Math.abs(ms) <= 8.64e15
              ? new Date(ms).toISOString()
              : undefined;
          times.set(message, {
            delivered: items.find((it) => it.id === message)?.at,
            reply_start: iso(end - (found.worked_ms ?? NaN)),
            reply_end: iso(end),
          });
          latest = message;
          api.show?.(visualOf(message, found));
          void watchMedia(
            message,
            shownKey(found),
            // the same reply only: a later [quiet] one never replaces its picture
            (later) =>
              found.id === undefined
                ? finishedReply(later, message)
                : later.find((it) => it.id === found.id && !it.hidden),
            signal,
          );
          return found.text;
        }
        await new Promise((r) => setTimeout(r, every));
      }
      return "Your Front desk is still working on it. Its answer will be in the chat.";
    },
    times: (message) => times.get(message) ?? {},
  };
};

type AudioCtor = typeof AudioContext;
const audioContext = (rate?: number) => {
  const w = window as unknown as {
    AudioContext?: AudioCtor;
    webkitAudioContext?: AudioCtor;
  };
  const AC = w.AudioContext ?? w.webkitAudioContext;
  if (!AC) throw { name: "engine" };
  return rate ? new AC({ sampleRate: rate }) : new AC();
};

const loudness = (analyser: AnalyserNode, buf: Float32Array<ArrayBuffer>) => {
  analyser.getFloatTimeDomainData(buf);
  let sum = 0;
  for (const v of buf) sum += v * v;
  // speech sits around 0.05 to 0.2 RMS; scaled so a normal voice fills most of the range
  return Math.min(1, Math.sqrt(sum / buf.length) * 5);
};
const analyserOn = (ctx: AudioContext) => {
  const analyser = ctx.createAnalyser();
  analyser.fftSize = 512;
  const buf = new Float32Array(analyser.fftSize);
  return { analyser, level: () => loudness(analyser, buf) };
};

/** Meters a stream (the mic, or Front desk's voice from the call) without playing it. */
export const streamMeter = (stream: MediaStream): Meter => {
  const ctx = audioContext();
  try {
    const { analyser, level } = analyserOn(ctx);
    ctx.createMediaStreamSource(stream).connect(analyser);
    void ctx.resume();
    return { level, close: () => void ctx.close() };
  } catch (e) {
    void ctx.close();
    throw e;
  }
};

/** Plays 24 kHz PCM chunks back to back; stop() cuts what is queued. */
export const browserSpeaker = () => {
  const ctx = audioContext(24000);
  let meter: ReturnType<typeof analyserOn>;
  try {
    meter = analyserOn(ctx);
    meter.analyser.connect(ctx.destination);
  } catch (e) {
    void ctx.close();
    throw e;
  }
  const { analyser, level } = meter;
  void ctx.resume();
  let at = 0;
  let playing: AudioBufferSourceNode[] = [];
  return {
    play: (pcm: Int16Array) => {
      const buf = ctx.createBuffer(1, pcm.length, 24000);
      const ch = buf.getChannelData(0);
      for (let i = 0; i < pcm.length; i++) ch[i] = pcm[i] / 0x8000;
      const src = ctx.createBufferSource();
      src.buffer = buf;
      src.connect(analyser);
      at = Math.max(at, ctx.currentTime);
      src.start(at);
      at += buf.duration;
      playing.push(src);
      src.onended = () => {
        playing = playing.filter((s) => s !== src);
      };
    },
    stop: () => {
      for (const s of playing) s.stop();
      playing = [];
      at = 0;
    },
    close: () => void ctx.close(),
    level,
  };
};

/** A WebRTC peer whose remote audio plays in a hidden audio element. */
export const browserPeer = (): Peer => {
  const pc = new RTCPeerConnection();
  const audio = new Audio();
  audio.autoplay = true;
  let meter: Meter | null = null;
  pc.ontrack = (e) => {
    audio.srcObject = e.streams[0];
    // the element plays it; the meter only listens, for Front desk's mouth
    meter?.close();
    try {
      meter = streamMeter(e.streams[0]);
    } catch {
      meter = null;
    }
  };
  const peer: Peer = {
    createDataChannel: (label) =>
      pc.createDataChannel(label) as unknown as Channel,
    offer: async (mic) => {
      for (const t of mic.getTracks()) pc.addTrack(t, mic);
      await pc.setLocalDescription(await pc.createOffer());
      if (pc.iceGatheringState !== "complete")
        await new Promise<void>((resolve) => {
          const done = () => pc.iceGatheringState === "complete" && resolve();
          pc.addEventListener("icegatheringstatechange", done);
          setTimeout(resolve, 3000);
        });
      return pc.localDescription?.sdp ?? "";
    },
    answer: (sdp) => pc.setRemoteDescription({ type: "answer", sdp }),
    onfail: null,
    close: () => {
      audio.srcObject = null;
      meter?.close();
      meter = null;
      pc.close();
    },
    level: () => meter?.level() ?? 0,
  };
  pc.onconnectionstatechange = () => {
    if (pc.connectionState === "failed" || pc.connectionState === "closed")
      peer.onfail?.();
  };
  return peer;
};
