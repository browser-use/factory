// The ⌥S panel on every Factory page but the chat itself: whether it is open and its width, remembered in this
// browser.
import { useSyncExternalStore } from "react";
import { createListeners } from "@/lib/listeners";

type State = {
  open: boolean;
  width: number;
};

const KEY = "fd-chat-panel";
export const CHAT_PANEL_MIN = 320;
const CLOSED: State = { open: false, width: 420 };

const read = (): State => {
  try {
    const kept = JSON.parse(localStorage.getItem(KEY) || "null");
    return kept
      ? { open: !!kept.open, width: kept.width ?? CLOSED.width }
      : CLOSED;
  } catch {
    return CLOSED;
  }
};

let state: State | null = null;
const { subscribe, emit } = createListeners();
const current = () => {
  state ??= read();
  return state;
};
const set = (change: Partial<State>) => {
  state = { ...current(), ...change };
  try {
    const { open, width } = state;
    localStorage.setItem(KEY, JSON.stringify({ open, width }));
  } catch {
    // a private window keeps it for this page only
  }
  emit();
};

export function useChatPanel() {
  return useSyncExternalStore(subscribe, current, () => CLOSED);
}

export const chatPanel = {
  show: () => set({ open: true }),
  close: () => set({ open: false }),
  /** ⌥S: opens or closes the panel. */
  toggleChat: () => set({ open: !current().open }),
  resize: (width: number) => set({ width: Math.round(width) }),
};

/** The pages with the panel: every Factory page but the chat, which has its own. */
export const hasChatPanel = (path: string) =>
  path.startsWith("/factory/") && path !== "/factory/";
