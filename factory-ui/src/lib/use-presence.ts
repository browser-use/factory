import { useState } from "react";

/** Keeps an overlay mounted while it closes, so it leaves with its own exit motion: `mounted` turns true with `open` and
 * false only once the overlay says its exit ended (`closed`, from its onOpenChangeComplete). */
export function usePresence(open: boolean) {
  const [shown, setShown] = useState(open);
  if (open && !shown) setShown(true);
  return [open || shown, () => setShown(false)] as const;
}
