// Live dictation (Tap) for the chat box: tap the mic and words stream into the box at
// the cursor while you speak; tap again to stop. The backend mints a one-minute OpenAI realtime transcription secret
// (POST /admin/factory/front-desk/voice/session); the page streams the mic to OpenAI as 24 kHz PCM and gets words back
// as they are said. Words stay provisional until the stop: the audio is then committed and the final transcript takes
// their place. Off unless the person's Front desk layout turns it on (an option of its chat panel).

export type LiveProblem = "denied" | "no-mic" | "engine";
export type LiveState = {
  listening: boolean;
  problem: LiveProblem | null;
};

export const LIVE_PROBLEMS: Record<LiveProblem, string> = {
  denied:
    "Microphone access is off for this site. Allow it in the browser's settings, then tap the mic again.",
  "no-mic": "No microphone was found. Connect one, then tap the mic again.",
  engine:
    "Dictation isn't available right now; your text is kept. Try again in a moment.",
};

/** The bits of a WebSocket the engine uses. */
export type LiveSocket = {
  readyState: number;
  onopen: (() => void) | null;
  onmessage: ((e: { data: unknown }) => void) | null;
  onerror: (() => void) | null;
  onclose: (() => void) | null;
  send: (data: string) => void;
  close: () => void;
};
export type LiveDeps = {
  /** A short-lived secret from our backend; rejects when the engine is down. */
  session: () => Promise<{ secret: string }>;
  /** The microphone; rejects with the browser's DOMException name (NotAllowedError, NotFoundError, …). */
  mic: () => Promise<MediaStream>;
  /** Feeds the mic to onPcm as 16-bit samples at rate (24 kHz unless given); returns what stops it and frees the mic. */
  capture: (
    stream: MediaStream,
    onPcm: (pcm: Int16Array) => void,
    /** Samples a second; 24 kHz unless given. */
    rate?: number,
  ) => Promise<() => void>;
  socket: (secret: string) => LiveSocket;
  /** How long a stop waits for the final transcript before keeping the streamed words, in ms. */
  finalWait?: number;
};

const OPEN = 1;
const RATE = 24000;

export function micProblem(e: unknown): LiveProblem {
  const name = (e as { name?: string })?.name;
  if (name === "NotAllowedError" || name === "SecurityError") return "denied";
  if (
    name === "NotFoundError" ||
    name === "OverconstrainedError" ||
    name === "NotReadableError" ||
    name === "no-mic"
  )
    return "no-mic";
  return "engine";
}

const b64 = (bytes: Uint8Array) => {
  let s = "";
  for (let i = 0; i < bytes.length; i += 0x8000)
    s += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return btoa(s);
};

/**
 * One dictation at a time, outside React. text(spoken, final) gets everything said in this dictation so far: final is
 * false while words stream, and true once, with the final transcript (or the streamed words when none comes). A stop by
 * hand commits and waits for the final words; drop() ends at once and sends nothing more.
 */
export function liveDictation(
  deps: LiveDeps,
  on: {
    state: (s: LiveState) => void;
    text: (spoken: string, final: boolean) => void;
  },
) {
  // each run is its own object, so a late event from an ended one is never taken for the current one
  type Run = {
    ws?: LiveSocket;
    release?: () => void;
    queue: string[];
    spoken: string;
    stopping: boolean;
    done: boolean;
    // ends a stopped run whose socket never opened
    openTimer?: ReturnType<typeof setTimeout>;
  };
  let run: Run | null = null;
  // a stopped run still waiting for its final words
  let pending: Run | null = null;

  const finish = (
    r: Run,
    words: string | null,
    problem: LiveProblem | null,
  ) => {
    if (r.done) return;
    r.done = true;
    r.release?.();
    if (r.ws) {
      r.ws.onmessage = r.ws.onerror = r.ws.onclose = r.ws.onopen = null;
      r.ws.close();
    }
    if (words !== null) on.text(words, true);
    if (run === r) {
      run = null;
      on.state({ listening: false, problem });
    }
  };
  const send = (r: Run, msg: string) => {
    if (r.ws && r.ws.readyState === OPEN) r.ws.send(msg);
    else r.queue.push(msg);
  };

  const start = async () => {
    if (run) return;
    const r: Run = { queue: [], spoken: "", stopping: false, done: false };
    run = r;
    on.state({ listening: true, problem: null });
    // the secret is fetched while the mic starts
    const secret = deps.session();
    secret.catch(() => {});
    let stream: MediaStream;
    try {
      stream = await deps.mic();
    } catch (e) {
      finish(r, null, micProblem(e));
      return;
    }
    if (r.done) {
      for (const t of stream.getTracks()) t.stop();
      return;
    }
    try {
      r.release = await deps.capture(stream, (pcm) => {
        if (r.stopping || r.done) return;
        send(
          r,
          JSON.stringify({
            type: "input_audio_buffer.append",
            audio: b64(
              new Uint8Array(pcm.buffer, pcm.byteOffset, pcm.byteLength),
            ),
          }),
        );
      });
    } catch (e) {
      for (const t of stream.getTracks()) t.stop();
      finish(r, null, micProblem(e));
      return;
    }
    if (r.done) {
      r.release();
      return;
    }
    let s: { secret: string };
    try {
      s = await secret;
    } catch {
      finish(r, null, "engine");
      return;
    }
    if (r.done) return;
    const ws = deps.socket(s.secret);
    r.ws = ws;
    ws.onopen = () => {
      for (const m of r.queue) ws.send(m);
      r.queue = [];
      // a stop while the socket was opening: its commit has only now gone out
      clearTimeout(r.openTimer);
      if (r.stopping) awaitFinal(r);
    };
    ws.onmessage = (e) => {
      let ev: { type?: string; delta?: string; transcript?: string };
      try {
        ev = JSON.parse(String(e.data));
      } catch {
        return;
      }
      if (
        ev.type === "conversation.item.input_audio_transcription.delta" &&
        ev.delta
      ) {
        r.spoken += ev.delta;
        on.text(r.spoken.trim(), false);
      } else if (
        ev.type === "conversation.item.input_audio_transcription.completed"
      ) {
        // without turn detection this comes only after our commit, with everything said
        const final = (ev.transcript ?? "").trim();
        finish(r, final || r.spoken.trim(), null);
      } else if (ev.type === "error") {
        // a stop with no audio yet is refused as an empty commit: nothing was said, so nothing is wrong
        finish(r, r.spoken.trim(), r.stopping ? null : "engine");
      }
    };
    // the streamed words stay in the box when the engine drops
    ws.onerror = ws.onclose = () =>
      finish(r, r.spoken.trim(), r.stopping ? null : "engine");
  };

  /** Stops listening; the last words and the final transcript still arrive. */
  const stop = () => {
    const r = run;
    if (!r || r.stopping) return;
    r.stopping = true;
    r.release?.();
    run = null;
    pending = r;
    on.state({ listening: false, problem: null });
    if (!r.ws && !r.release) {
      // the mic or the secret is still on its way: nothing was heard
      finish(r, null, null);
      return;
    }
    // a little silence lets the last word through, then the commit asks for the final transcript
    send(
      r,
      JSON.stringify({
        type: "input_audio_buffer.append",
        audio: b64(new Uint8Array(new Int16Array(RATE / 4).buffer)),
      }),
    );
    send(r, JSON.stringify({ type: "input_audio_buffer.commit" }));
    if (r.ws && r.ws.readyState === OPEN) awaitFinal(r);
    // otherwise the wait starts once the socket opens and sends the commit; one that never opens ends the run
    else
      r.openTimer = setTimeout(() => finish(r, r.spoken.trim(), null), 15000);
  };
  /** Waits for the final transcript after the commit has gone out, keeping the streamed words if none comes. */
  const awaitFinal = (r: Run) =>
    setTimeout(() => finish(r, r.spoken.trim(), null), deps.finalWait ?? 3000);

  /** Ends at once (Send, typing, another chat): no more words arrive, and what is in the box stays as it is. */
  const drop = () => {
    for (const r of [run, pending]) {
      if (!r) continue;
      r.stopping = true;
      finish(r, null, null);
    }
    run = pending = null;
    on.state({ listening: false, problem: null });
  };

  return {
    start,
    stop,
    drop,
    toggle: () => (run ? stop() : void start()),
    listening: () => run !== null,
  };
}

/** Where a dictation writes: the text before and after the cursor when it started. */
/** Where a dictation writes: the text before and after the cursor when it started, and what was selected there. */
export type Anchor = { before: string; selected: string; after: string };

/**
 * The spoken words placed at the cursor, with a space on either side where the text needs one. They take the place of a
 * selection; with nothing heard, the text stays exactly as it was, selection included.
 */
export function placeSpoken(a: Anchor, spoken: string) {
  if (!spoken) {
    const text = a.before + a.selected + a.after;
    // the range is the selection, so the cursor can select it again
    return {
      text,
      start: a.before.length,
      end: a.before.length + a.selected.length,
    };
  }
  const sep = spoken && a.before && !/\s$/.test(a.before) ? " " : "";
  const join =
    spoken && a.after && !/^[\s.,;:!?)\]}”’]/.test(a.after) ? " " : "";
  const start = a.before.length + sep.length;
  return {
    text: a.before + sep + spoken + join + a.after,
    start,
    end: start + spoken.length,
  };
}

/* ---------- the browser's side: mic, audio and socket ---------- */

type AudioCtor = typeof AudioContext;

export const browserDeps = (
  session: () => Promise<{ secret: string }>,
): LiveDeps => ({
  session,
  mic: async () => {
    if (!navigator.mediaDevices?.getUserMedia) throw { name: "NotFoundError" };
    return navigator.mediaDevices.getUserMedia({
      audio: {
        echoCancellation: true,
        noiseSuppression: true,
        autoGainControl: true,
      },
    });
  },
  capture: async (stream, onPcm, rate = RATE) => {
    const w = window as unknown as {
      AudioContext?: AudioCtor;
      webkitAudioContext?: AudioCtor;
    };
    const AC = w.AudioContext ?? w.webkitAudioContext;
    if (!AC) throw { name: "engine" };
    const ctx = new AC();
    let src: MediaStreamAudioSourceNode;
    let proc: ScriptProcessorNode;
    try {
      await ctx.resume();
      src = ctx.createMediaStreamSource(stream);
      // ScriptProcessor runs in Safari and Chrome alike without a worklet file; it runs only while connected
      proc = ctx.createScriptProcessor(2048, 1, 1);
      src.connect(proc);
      proc.connect(ctx.destination);
    } catch (e) {
      void ctx.close();
      throw e;
    }
    const ratio = ctx.sampleRate / rate;
    let pos = 0;
    proc.onaudioprocess = (e) => {
      const data = e.inputBuffer.getChannelData(0);
      // to the rate by linear interpolation, carrying the position across buffers
      const out = new Int16Array(Math.ceil((data.length - pos) / ratio));
      let n = 0;
      for (; pos < data.length && n < out.length; pos += ratio) {
        const i = Math.floor(pos);
        const f = pos - i;
        const a = data[i];
        const b = i + 1 < data.length ? data[i + 1] : a;
        const v = Math.max(-1, Math.min(1, a + (b - a) * f));
        out[n++] = v < 0 ? v * 0x8000 : v * 0x7fff;
      }
      pos -= data.length;
      onPcm(out.subarray(0, n));
    };
    return () => {
      proc.onaudioprocess = null;
      for (const t of stream.getTracks()) t.stop();
      if (ctx.state !== "closed") void ctx.close();
    };
  },
  socket: (secret) =>
    new WebSocket("wss://api.openai.com/v1/realtime", [
      "realtime",
      `openai-insecure-api-key.${secret}`,
    ]) as unknown as LiveSocket,
});
