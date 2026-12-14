import { cn } from "@/lib/utils";

/** A grey block in the page's own surface colour; it pulses gently unless the viewer asks for reduced motion. */
function Block({ className }: { className?: string }) {
  return (
    <div
      aria-hidden
      className={cn(
        "rounded-md bg-media-placeholder motion-safe:animate-pulse",
        className,
      )}
    />
  );
}

/** The Artifacts grid while it loads: tiles and captions where the real ones will be. */
const TILES = ["a", "b", "c", "d", "e", "f"];
const ROWS = ["a", "b", "c", "d", "e"];

export function ArtifactsSkeleton() {
  return (
    <div
      role="status"
      aria-label="Loading artifacts"
      className="mt-4 grid grid-cols-1 gap-x-5 gap-y-7 sm:grid-cols-2 xl:grid-cols-3"
    >
      {TILES.map((k) => (
        <div key={k} className="flex flex-col gap-2">
          <Block className="aspect-[16/10] w-full rounded-[var(--fd-radius-md,0.75rem)]" />
          <Block className="h-4 w-3/4" />
          <Block className="h-3 w-1/2" />
        </div>
      ))}
    </div>
  );
}

/** The release while it loads: its stage list, a label and a value per row. */
export function ReleaseSkeleton() {
  return (
    <div
      role="status"
      aria-label="Loading the release"
      className="space-y-3 p-1"
    >
      <Block className="h-5 w-1/3" />
      {ROWS.map((k) => (
        <div key={k} className="flex items-center gap-3">
          <Block className="size-4 rounded-full" />
          <Block className="h-4 flex-1" />
          <Block className="h-4 w-16" />
        </div>
      ))}
    </div>
  );
}
