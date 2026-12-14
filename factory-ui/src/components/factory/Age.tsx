import { proseAgo } from "@/lib/ago";
import { localDateTime } from "@/lib/time-zone";

/** How long ago at was, with its exact time on hover; a dash when it is unknown. */
export function Age({ at }: { at: string | null | undefined }) {
  const time = at ? Date.parse(at) : NaN;
  if (!time) return <span className="dim">-</span>;
  return <span title={localDateTime(time)}>{proseAgo(time)}</span>;
}
