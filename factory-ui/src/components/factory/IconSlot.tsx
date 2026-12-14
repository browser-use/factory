import type { ReactNode } from "react";
import { IconButton } from "@/components/factory/IconButton";

/** A desktop toolbar icon's place while what it shows is still loading: the same icon at the same size, not pressable,
 * so the buttons beside it don't move when it comes. */
export function IconSlot({ children }: { children: ReactNode }) {
  return (
    <IconButton aria-hidden tabIndex={-1} className="pointer-events-none">
      {children}
    </IconButton>
  );
}
