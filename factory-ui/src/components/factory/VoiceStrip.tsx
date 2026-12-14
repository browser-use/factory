// The chat box during a voice call with Front desk: what is
// being heard, the call's time, mute and End. Replies are said aloud and written in the chat as usual.
import { AudioLines, Mic, MicOff, X } from "lucide-react";
import { useEffect, useState } from "react";
import { Button } from "@/components/ui/button";
import { useStaff } from "@/lib/staff";
import { cn } from "@/lib/utils";
import { AgentFace, AGENTS, useAgent } from "./Agent";
import type { CallState } from "./voiceCall";

const clock = (ms: number) => {
  const s = Math.max(0, Math.floor(ms / 1000));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
};

export function VoiceStrip({
  state,
  engine,
  onMute,
  onEnd,
  onStage,
}: {
  state: CallState;
  engine: string;
  onMute: (muted: boolean) => void;
  onEnd: () => void;
  /** Shows Front desk, centre stage, again. */
  onStage?: () => void;
}) {
  const [agent] = useAgent(useStaff()?.email);
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (state.phase !== "live") return;
    const t = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(t);
  }, [state.phase]);
  const connecting = state.phase === "connecting";
  return (
    <section
      aria-label={`Voice call with Front desk on ${engine}`}
      className="relative z-[1] flex flex-col gap-2 rounded-2xl border border-primary bg-card p-3 md:rounded-[var(--fd-radius-xl)] max-md:rounded-[var(--phone-radius)]"
    >
      <div className="flex items-center gap-2 text-sm font-medium">
        <span
          aria-hidden="true"
          className={cn(
            "size-2.5 shrink-0 rounded-full bg-primary",
            !connecting && !state.muted && "animate-pulse",
          )}
        />
        <span>
          {connecting ? "Connecting…" : state.muted ? "Muted" : "Listening"}
        </span>
        <AudioLines
          aria-hidden="true"
          strokeWidth={1.5}
          className="size-4 text-primary"
        />
        <span className="ml-auto font-normal tabular-nums text-muted-foreground">
          {state.since ? clock(now - state.since) : ""}
        </span>
      </div>
      <p
        aria-live="polite"
        className="line-clamp-1 min-h-[1lh] text-sm text-muted-foreground"
        title={state.heard || undefined}
      >
        {state.heard
          ? `…${state.heard.slice(-160)}`
          : connecting
            ? "Starting the call"
            : "Speak to your Front desk"}
      </p>
      <div className="flex items-center gap-2">
        <Button
          type="button"
          variant="ghost"
          size="icon"
          aria-label={state.muted ? "Unmute" : "Mute"}
          aria-pressed={state.muted}
          disabled={connecting}
          onClick={() => onMute(!state.muted)}
          className="fd-hit size-9 rounded-full bg-muted"
        >
          {state.muted ? (
            <MicOff strokeWidth={1.5} />
          ) : (
            <Mic strokeWidth={1.5} />
          )}
        </Button>
        {onStage ? (
          <Button
            type="button"
            variant="ghost"
            size="icon"
            aria-label={`Show ${AGENTS[agent].name}`}
            onClick={onStage}
            className="fd-hit size-9 rounded-full bg-muted"
          >
            <AgentFace kind={agent} size={22} still decorative />
          </Button>
        ) : null}
        <span className="truncate text-xs text-muted-foreground">
          Replies are also written in the chat
        </span>
        <Button
          type="button"
          variant="ghost"
          onClick={onEnd}
          className="fd-hit ml-auto h-9 shrink-0 gap-1.5 rounded-full bg-destructive/15 px-4 text-destructive hover:bg-destructive/25 hover:text-destructive"
        >
          <X strokeWidth={1.5} className="size-4" />
          End
        </Button>
      </div>
    </section>
  );
}

/** Why a call stopped or never started, under the box until the next try. */
export const VOICE_PROBLEMS = {
  denied:
    "Microphone access is off for this site. Allow it in the browser's settings, then tap the voice button again.",
  "no-mic":
    "No microphone was found. Connect one, then tap the voice button again.",
  engine:
    "Voice isn't available right now. Try again in a moment, or type instead.",
  silence: "Ended the call after 5 minutes with nothing said.",
} as const;
