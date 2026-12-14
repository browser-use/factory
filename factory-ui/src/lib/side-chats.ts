import { useCallback, useSyncExternalStore } from "react";
import { apiService, type SideChatMessage } from "@/lib/api";
import { followSideChat, type SideReply } from "@/lib/front-desk-stream";

type ChatState = {
  messages: SideChatMessage[];
  draft: string;
  files: File[];
  reply: SideReply | null;
  sending: boolean;
  failed: boolean;
  /** Its messages are being read back: nothing can be sent until they show. */
  reading: boolean;
};

const EMPTY: ChatState = {
  messages: [],
  draft: "",
  files: [],
  reply: null,
  sending: false,
  failed: false,
  reading: false,
};

/**
 * Every side chat open on the page, by its id, which names its fork on the service: their messages, drafts and running
 * replies, held above the panel so they outlast switching tabs and serve the phone's sheet too. A side chat opened again
 * after a refresh reads its messages from the service, and follows its reply if one is still running. Closing one stops
 * following it, and the service stops a reply nobody reads.
 */
export class SideChats {
  private chats = new Map<string, ChatState>();
  private loaded = new Set<string>();
  private follows = new Map<string, () => void>();
  private last = new Map<string, { text: string; files: File[] }>();
  private subs = new Set<() => void>();

  constructor(private deskId?: string) {}

  subscribe = (fn: () => void) => {
    this.subs.add(fn);
    return () => {
      this.subs.delete(fn);
    };
  };

  get(id: string): ChatState {
    return this.chats.get(id) ?? EMPTY;
  }

  private set(id: string, change: Partial<ChatState>) {
    this.chats.set(id, { ...this.get(id), ...change });
    for (const fn of this.subs) fn();
  }

  /** A side chat started on this page: it has nothing to read back. */
  start(id: string) {
    this.loaded.add(id);
  }

  /** Reads a side chat's messages once, as when it opens again after a refresh. */
  load(id: string) {
    if (this.loaded.has(id)) return;
    this.loaded.add(id);
    this.set(id, { reading: true });
    apiService.getSideChat(id, this.deskId).then(
      (h) => {
        if (!this.loaded.has(id)) return;
        // a reply that failed before saying anything shows only as the offer to send again
        const kept: SideChatMessage[] = h.messages
          .filter((m) => m.role === "user" || m.text || m.steps?.length)
          .map((m) => ({
            role: m.role,
            text: m.text,
            at: m.at,
            steps: m.steps,
            saved: m.files,
          }));
        const last = h.messages.at(-1);
        this.set(id, {
          messages: kept,
          reading: false,
          failed: !h.running && last?.role === "assistant" && !!last.failed,
        });
        if (h.running && !this.follows.has(id)) this.follow(id);
      },
      () => {
        // unreadable (gone, or not this person's): it starts empty
        if (this.loaded.has(id)) this.set(id, { reading: false });
      },
    );
  }

  private follow(id: string) {
    this.set(id, {
      reply: { running: true, failed: false, text: "", steps: [] },
    });
    this.follows.set(
      id,
      followSideChat(id, this.deskId, (r) => {
        if (r.running) {
          this.set(id, { reply: r });
          return;
        }
        this.follows.delete(id);
        const messages = this.get(id).messages;
        // a reply that finished while its side chat was read back is among what was read: kept once
        const last = messages.at(-1);
        const had =
          last?.role === "assistant" &&
          last.text === r.text &&
          (last.steps?.length ?? 0) === r.steps.length;
        this.set(id, {
          reply: null,
          failed: r.failed,
          messages:
            !had && (r.text || r.steps.length)
              ? [
                  ...messages,
                  {
                    role: "assistant",
                    text: r.text,
                    steps: r.steps,
                    at: new Date().toISOString(),
                  },
                ]
              : messages,
        });
      }),
    );
  }

  private run(id: string, m: { text: string; files: File[] }) {
    this.last.set(id, m);
    this.set(id, { failed: false, sending: true });
    apiService.sendSideChat(id, m.text, m.files, this.deskId).then(
      () => {
        // closed meanwhile: nothing to show it in, and the service stops a reply nobody reads
        if (!this.chats.has(id)) return;
        this.set(id, { sending: false });
        this.follow(id);
      },
      () => {
        if (this.chats.has(id)) this.set(id, { sending: false, failed: true });
      },
    );
  }

  send(id: string, text: string) {
    const { files, messages } = this.get(id);
    this.set(id, {
      messages: [
        ...messages,
        { role: "user", text, files, at: new Date().toISOString() },
      ],
      files: [],
    });
    this.run(id, { text, files });
  }

  /** Sends the last message again; one read back after a refresh goes again without its files, which stay on the
   * service. */
  retry(id: string) {
    const said = this.get(id).messages.findLast((m) => m.role === "user");
    const m =
      this.last.get(id) ?? (said ? { text: said.text, files: [] } : null);
    if (m) this.run(id, m);
  }

  setDraft(id: string, draft: string) {
    this.set(id, { draft });
  }

  setFiles(id: string, files: File[] | ((old: File[]) => File[])) {
    this.set(id, {
      files: typeof files === "function" ? files(this.get(id).files) : files,
    });
  }

  /** A side chat closed: it is followed no longer, and forgotten. */
  drop(id: string) {
    this.follows.get(id)?.();
    this.follows.delete(id);
    this.loaded.delete(id);
    this.last.delete(id);
    this.chats.delete(id);
    for (const fn of this.subs) fn();
  }

  /** Every side chat forgotten, as when the page leaves the desk. */
  dropAll() {
    for (const id of new Set([
      ...this.chats.keys(),
      ...this.follows.keys(),
      ...this.loaded,
    ]))
      this.drop(id);
  }
}

export type SideChat = ReturnType<typeof useSideChat>;

/** One side chat of the store, shaped for its view. */
export function useSideChat(store: SideChats, id: string) {
  const state = useSyncExternalStore(
    store.subscribe,
    () => store.get(id),
    () => store.get(id),
  );
  const setDraft = useCallback(
    (d: string) => store.setDraft(id, d),
    [store, id],
  );
  const setFiles = useCallback(
    (f: File[] | ((old: File[]) => File[])) => store.setFiles(id, f),
    [store, id],
  );
  return {
    id,
    ...state,
    pending: state.sending || state.reading || state.reply !== null,
    setDraft,
    setFiles,
    send: (text: string) => store.send(id, text),
    retry: () => store.retry(id),
  };
}
