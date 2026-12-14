import { useLayoutEffect, useSyncExternalStore } from "react";
import { cn } from "@/lib/utils";

/** The appearance of a Front desk agent. */
export type AgentKind = "heirloom" | "cabinet" | "lantern" | "concierge";
export type AgentState = "idle" | "working" | "needs" | "done";
/** Front desk's faces in a voice call. */
export type VoiceFace =
  | "listening"
  | "thinking"
  | "speaking"
  | "working"
  | "interrupted"
  | "error";
export const VOICE_FACES: Record<VoiceFace, string> = {
  listening: "Listening",
  thinking: "Thinking",
  speaking: "Speaking",
  working: "Working on it",
  interrupted: "Interrupted",
  error: "Can't hear you",
};

export const AGENTS: Record<
  AgentKind,
  {
    name: string;
    look: string;
    line: string;
    color: string;
  }
> = {
  heirloom: {
    name: "Front desk",
    look: "Heirloom",
    line: "Warm brown",
    color: "#985b42",
  },
  cabinet: {
    name: "Front desk",
    look: "Cabinet",
    line: "Burnt orange",
    color: "#b45429",
  },
  lantern: {
    name: "Front desk",
    look: "Lantern",
    line: "Deep blue",
    color: "#365c91",
  },
  concierge: {
    name: "Concierge",
    look: "Concierge",
    line: "Forest green",
    color: "#32755e",
  },
};

const KINDS = Object.keys(AGENTS) as AgentKind[];
/** The look a person who never picked sees; Settings › Appearance's Reset goes back to it. */
export const DEFAULT_AGENT: AgentKind = "heirloom";
export const isAgentKind = (v: string): v is AgentKind =>
  KINDS.includes(v as AgentKind);

// each person's choice, kept in this browser for each signed-in person, like the chat's other layout choices. One store
// for the page: a single listener and one cached read per person, however many replies show a face.
const KEY = "fd-agent:";
const cache = new Map<string, AgentKind>();
const listeners = new Set<() => void>();
let listening = false;

/** The look this person chose in this browser; Heirloom when they never chose, chose the retired "post", or storage
 * is blocked. */
export function agentFor(email: string | undefined): AgentKind {
  const key = KEY + (email ?? "");
  const was = cache.get(key);
  if (was) return was;
  let kind: AgentKind = DEFAULT_AGENT;
  try {
    const saved = localStorage.getItem(key);
    if (KINDS.includes(saved as AgentKind)) kind = saved as AgentKind;
  } catch {}
  cache.set(key, kind);
  return kind;
}

function changed(e?: StorageEvent) {
  // another tab's change to this setting; other keys leave the cached looks alone
  if (e) {
    let ours = false;
    try {
      ours = e.storageArea === localStorage;
    } catch {}
    if (!ours || (e.key !== null && !e.key.startsWith(KEY))) return;
  }
  // only the person whose choice changed loses the cached look; everyone else keeps theirs
  if (e?.key) cache.delete(e.key);
  else cache.clear();
  notify();
}

function notify() {
  for (const on of listeners) on();
}

function subscribe(on: () => void) {
  listeners.add(on);
  if (!listening) {
    listening = true;
    window.addEventListener("storage", changed);
  }
  return () => {
    listeners.delete(on);
  };
}

/** This person's agent and the setter Settings uses. */
export function useAgent(email: string | undefined) {
  const kind = useSyncExternalStore(
    subscribe,
    () => agentFor(email),
    () => DEFAULT_AGENT,
  );
  const set = (k: AgentKind) => {
    try {
      localStorage.setItem(KEY + (email ?? ""), k);
    } catch {}
    // this page keeps the choice even where storage refuses it
    cache.set(KEY + (email ?? ""), k);
    notify();
  };
  return [kind, set] as const;
}

/** Where a face sits, by its class: the rail, the open sidebar's desk row, the phone's header, or anywhere else. */
export function facePlace(className?: string) {
  const has = (c: string) =>
    new RegExp(`(^|\\s)${c}(\\s|$)`).test(className ?? "");
  return has("rail-agent")
    ? "rail"
    : has("phone-agent")
      ? "phone"
      : has("desk-agent")
        ? "desk"
        : "other";
}
type FacePlace = ReturnType<typeof facePlace>;

/**
 * One face moves at a time: with these moving faces on the page, which hold still. The rail's holds still while any
 * other moving face is on the page, and the desk's own (the open sidebar's desk row, the phone's header) while one
 * outside them moves (the empty chat's big face). The phone header stays mounted, hidden, on desktop, so it never
 * holds another face still.
 */
export function faceHolds(moving: Iterable<FacePlace>) {
  const all = [...moving];
  return {
    rail: all.some((p) => p === "desk" || p === "other"),
    desk: all.some((p) => p === "other"),
  };
}

// The page's moving faces. Kept as two attributes on <html> that globals.css holds faces still by: an html:has() rule
// over every face made each chat line with a face restyle the whole page, freezing a long chat for up to a second and
// more per update (desk-stream-perf).
const movingFaces = new Map<symbol, FacePlace>();
function holdFaces() {
  const hold = faceHolds(movingFaces.values());
  const html = document.documentElement;
  html.toggleAttribute("data-hold-rail-face", hold.rail);
  html.toggleAttribute("data-hold-desk-face", hold.desk);
}
function useMovingFace(moves: boolean, place: FacePlace) {
  useLayoutEffect(() => {
    if (!moves) return;
    const id = Symbol();
    movingFaces.set(id, place);
    holdFaces();
    return () => {
      movingFaces.delete(id);
      holdFaces();
    };
  }, [moves, place]);
}

/** The agent’s face and its live state. */
export function AgentFace({
  kind,
  state = "idle",
  size,
  still = false,
  live = false,
  decorative = false,
  voice,
  className,
  ref,
}: {
  kind: AgentKind;
  state?: AgentState;
  size: number;
  still?: boolean;
  /** A voice call's face: live eyes, a mouth light in the empty cubby that opens with --lvl (Front desk's loudness, 0 to 1)
   * and a glow that follows --you (the person's), both set on the face by its caller. */
  voice?: VoiceFace;
  ref?: React.Ref<HTMLSpanElement>;
  /** Draw a Front desk look with live eyes on its eyeless render; ignored when `still` or below the small size. */
  live?: boolean;
  /** The name is written beside it: hidden from screen readers. */
  decorative?: boolean;
  className?: string;
}) {
  const agent = AGENTS[kind];
  const eyes = kind === "concierge" || ((live || !!voice) && size >= 32);
  useMovingFace(eyes && !still, facePlace(className));
  return (
    <span
      {...(decorative
        ? { "aria-hidden": true }
        : {
            role: "img",
            "aria-label": `${agent.name}, ${voice ? VOICE_FACES[voice].toLowerCase() : state === "needs" ? "needs you" : state}`,
          })}
      ref={ref}
      data-agent={kind}
      // in a call the voice face alone moves it, not the desk state's look-around
      data-state={voice ? undefined : state}
      data-voice={voice}
      // a face whose eyes move: the rail's and the desk row's faces hold still while another one is on screen
      data-live={eyes && !still ? "" : undefined}
      className={cn("fd-agent", still && "fd-agent-still", className)}
      style={{ "--s": `${size}px` } as React.CSSProperties}
    >
      {voice ? <span className="fd-agent-halo" /> : null}
      <span className="fd-agent-rig">
        <svg className="fd-agent-body" viewBox="0 0 100 100" aria-hidden="true">
          <rect x="4" y="4" width="92" height="92" rx="24" fill={agent.color} />
          <rect x="15" y="23" width="70" height="56" rx="18" fill="#202326" />
          {!eyes && (
            <path
              d="M35 50h7m16 0h7"
              stroke="#f5eee4"
              strokeWidth="6"
              strokeLinecap="round"
            />
          )}
        </svg>
        {voice ? (
          <>
            <span className="fd-agent-mouth" />
            <span className="fd-agent-dots">
              <i />
              <i />
              <i />
            </span>
            <svg
              className="fd-agent-letter"
              viewBox="0 0 40 28"
              aria-hidden="true"
            >
              <rect x="1" y="1" width="38" height="26" rx="3" fill="#f3e3c8" />
              <path
                d="M2 3l18 13L38 3"
                fill="none"
                stroke="#c9a77a"
                strokeWidth="2"
              />
              <circle cx="20" cy="17" r="4" fill="#d9542b" />
            </svg>
          </>
        ) : null}
        {eyes ? (
          <span className="fd-agent-eyes">
            <span className="fd-agent-eye" data-eye="l">
              <span className="fd-agent-pill" />
              <span className="fd-agent-arc" />
            </span>
            <span className="fd-agent-eye" data-eye="r">
              <span className="fd-agent-pill" />
              <span className="fd-agent-arc" />
            </span>
          </span>
        ) : null}
      </span>
      <span className="fd-agent-sig" />
    </span>
  );
}

/** The agent's face and name, as a reply signs itself. */
export function Signed({
  kind,
  state,
  children,
}: {
  kind: AgentKind;
  state?: AgentState;
  children: React.ReactNode;
}) {
  return (
    <span className="inline-flex min-w-0 items-center gap-1.5">
      <AgentFace kind={kind} state={state} size={16} still decorative />
      {children}
    </span>
  );
}
