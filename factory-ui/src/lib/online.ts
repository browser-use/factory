import { onlineManager } from "@tanstack/react-query";
import { useSyncExternalStore } from "react";

/** Whether the browser is online, as TanStack Query sees it (its online and offline events): the same moment paused
 * sends go out, so the page never says it is offline while they are sending. */
export function useOnline(): boolean {
  return useSyncExternalStore(
    (change) => onlineManager.subscribe(change),
    () => onlineManager.isOnline(),
    () => true,
  );
}
