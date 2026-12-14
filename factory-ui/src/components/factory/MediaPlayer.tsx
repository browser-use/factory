import { useState } from "react";
import { VideoCaption, Wave } from "@/components/factory/MediaTile";
import { clock, useMediaFacts } from "@/lib/media-tiles";

/**
 * A video or voice clip in the viewer, playing with sound once opened: the click that opened it is the person's choice to
 * play it. It plays from the file's own address, as every kind does.
 */
export function MediaPlayer({
  url,
  kind,
  name,
  facts,
  about,
  autoPlay = true,
}: {
  url: string;
  kind: "video" | "audio";
  name: string;
  /** Where the service keeps its length and a clip's peaks. */
  facts?: string;
  about?: string;
  /** Starts at once; off where several players show together, so they never all sound at once. */
  autoPlay?: boolean;
}) {
  const known = useMediaFacts(facts).data;
  const [at, setAt] = useState(0);
  const [failed, setFailed] = useState(false);
  if (failed)
    return (
      <div className="flex size-full items-center justify-center p-6 text-sm text-muted-foreground">
        Can't play this file. Download it with the button above.
      </div>
    );
  if (kind === "video") {
    const player = (
      <div className="flex size-full items-center justify-center bg-black p-2 sm:p-5">
        {/* biome-ignore lint/a11y/useMediaCaption: the desk's recordings come with no caption file */}
        <video
          src={url}
          controls
          autoPlay={autoPlay}
          playsInline
          aria-label={name}
          onError={() => setFailed(true)}
          className="max-h-full max-w-full rounded-lg"
        />
      </div>
    );
    if (!about) return player;
    return (
      <div className="flex size-full min-h-0 flex-col pb-2">
        <div className="min-h-0 flex-1">{player}</div>
        <div className="shrink-0 px-2 sm:px-5">
          <VideoCaption title={name} about={about} />
        </div>
      </div>
    );
  }
  return (
    <div className="flex size-full flex-col items-center justify-center gap-5 p-6">
      <Wave
        peaks={known?.peaks}
        played={known?.duration_ms ? at / (known.duration_ms / 1000) : 0}
        className="h-24 w-full max-w-xl"
      />
      {/* biome-ignore lint/a11y/useMediaCaption: a voice clip the desk made has no caption file */}
      <audio
        src={url}
        controls
        autoPlay={autoPlay}
        aria-label={name}
        onError={() => setFailed(true)}
        onTimeUpdate={(e) => setAt(e.currentTarget.currentTime)}
        className="w-full max-w-xl"
      />
      {known ? (
        <span className="font-mono text-sm text-muted-foreground tabular-nums">
          {clock(known.duration_ms)}
        </span>
      ) : null}
    </div>
  );
}
