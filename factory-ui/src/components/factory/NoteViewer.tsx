// The notes viewer: a Markdown note from ~/factory-notes in one live editor (NoteEditor), saved once the typing rests,
// and at once when the editor loses focus, the note closes or the tab is hidden. A change made on disk shows within a
// second or two; while there is unsaved typing it waits behind a small note and is merged in by the next save, so typing
// is never overwritten. Each save reads the file first, so a change made since the last poll is merged too; when both
// changed the same place, nothing is saved until the user picks one.
import { useDebouncer } from "@tanstack/react-pacer";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { toast } from "sonner";
import { NoteEditor } from "@/components/factory/NoteEditor";
import { Button } from "@/components/ui/button";
import { ApiError, apiService } from "@/lib/api";
import { useDashboardScope } from "@/lib/dashboard-scope";

import { mergeNote, type Note, noteKey, timeKey } from "@/lib/notes";
import { useAddRecent } from "@/lib/recent-files";
import { cn } from "@/lib/utils";
import { localTime } from "@/lib/time-zone";

/** How often an open note asks whether it changed on disk; the service answers from the file's time alone. */
const POLL_MS = 1200;
/** How long the typing rests before it is saved. */
const SAVE_AFTER_MS = 1000;

type Saved = { note: Note; text: string } | { conflict: Note };

/** Saves of one note run one after another, so an older one never lands after a newer one, even from a closed viewer. */
const saving = new Map<string, Promise<unknown>>();
function inTurn<T>(path: string, run: () => Promise<T>): Promise<T> {
  const next = (saving.get(path) ?? Promise.resolve())
    .catch(() => undefined)
    .then(run);
  saving.set(path, next);
  return next;
}

/** Typing that could not be saved when its viewer closed, given back when the note opens again in this tab. */
const kept = new Map<string, { draft: string; base: string }>();

/** Saves typing made from `base`: reads the file as it is now, joins any change made on disk since, and saves that.
 * When the two changed the same place nothing is saved, and the caller asks which to keep. */
async function saveDraft(
  path: string,
  base: string,
  draft: string,
  force = false,
): Promise<Saved> {
  const now = await apiService.getNote(path, undefined);
  const text =
    force || now.text === base ? draft : mergeNote(base, draft, now.text);
  if (text === null) return { conflict: now };
  if (text === now.text) return { note: now, text };
  const saved = await apiService.saveNote(path, text);
  return { note: { path, text, modified: saved.modified }, text };
}

export function NoteViewer({
  path,
  className,
}: {
  path: string;
  className?: string;
}) {
  const scope = useDashboardScope();
  const qc = useQueryClient();
  const key = [...scope.key, ...noteKey(path)];
  const note = useQuery({
    queryKey: key,
    queryFn: async ({ signal }) => {
      const asked = qc.getQueryData<Note>(key)?.modified;
      const n = await apiService.getNote(path, asked, signal);
      // read after the answer: a save may have landed meanwhile, and an answer about an older file never replaces it
      const now = qc.getQueryData<Note>(key);
      if (now && (n.unchanged || timeKey(n.modified) <= timeKey(now.modified)))
        return now;
      return n;
    },
    refetchInterval: POLL_MS,
    retry: (n, e) => !(e instanceof ApiError && e.status < 500) && n < 2,
  });
  const disk = note.data;
  const loaded = note.isSuccess;
  const addRecent = useAddRecent();
  // a note that opened goes to the top of File preview's recent files
  useEffect(() => {
    if (loaded) addRecent({ kind: "note", path, at: new Date().toISOString() });
  }, [loaded, path, addRecent]);

  // the file time the note opened at: its pictures load at it, so typing and saving never fetch them again
  const opened = useRef<string | null>(null);
  if (disk && opened.current === null) opened.current = disk.modified;
  // the text being typed (in `typed` at once, for saves that run before the page draws it), and the disk text it was
  // made from; null while nothing is typed
  const [draft, setDraft] = useState<string | null>(null);
  const typed = useRef<string | null>(null);
  const type = (text: string | null) => {
    typed.current = text;
    setDraft(text);
  };
  const base = useRef("");
  // the file as it is when it changed in the same place as the typing: saving waits for a choice
  const [conflict, setClash] = useState<Note | null>(null);
  // in `clash` at once, so a save queued behind the one that found it sees it too
  const clash = useRef(conflict);
  const setConflict = (c: Note | null) => {
    clash.current = c;
    setClash(c);
  };
  const live = useRef(true);
  // typing a closed viewer could not save, given back when the note opens again in this tab
  const keep = () => {
    if (typed.current !== null)
      kept.set(path, { draft: typed.current, base: base.current });
  };

  // saves the newest typing after any save under way, joined to any change made on disk meanwhile
  const save = (force = false) => {
    let text = "";
    inTurn(path, async () => {
      if (typed.current === null) return null;
      if (clash.current && !force) {
        if (!live.current) keep();
        return null;
      }
      text = typed.current;
      return saveDraft(path, base.current, text, force);
    }).then(
      (r) => {
        if (!r) return;
        // a closed viewer goes on too, so a save queued behind this one starts from what it saved
        if ("conflict" in r) {
          if (!live.current) keep();
          qc.setQueryData<Note>(key, r.conflict);
          setConflict(r.conflict);
          return;
        }
        if (!live.current) kept.delete(path);
        qc.setQueryData<Note>(key, r.note);
        toast.dismiss(path);
        setConflict(null);
        // typing that went on while saving stays, joined to what was saved, and is saved when it rests; when it clashes
        // with a change the save took in, its base stays the text it was typed on, so the next save asks
        const d = typed.current;
        if (d === null || d === text) {
          base.current = r.text;
          type(null);
        } else if (r.text === text) base.current = r.text;
        else {
          const joined = mergeNote(text, d, r.text);
          if (joined === null) base.current = text;
          else {
            base.current = r.text;
            type(joined);
          }
        }
      },
      // a failed save says so until a save works; Retry tries again at once, and a closed note's text comes back on open
      (e: Error) => {
        if (!live.current) keep();
        const back = live.current
          ? ""
          : " Your text comes back when you open it.";
        toast.error(`Note not saved: ${e.message}.${back}`, {
          id: path,
          duration: Infinity,
          action: live.current && { label: "Retry", onClick: () => save() },
        });
      },
    );
  };
  const saver = useDebouncer(() => save(), {
    wait: SAVE_AFTER_MS,
    // closing the note saves what was typed at once
    onUnmount: (d) => {
      live.current = false;
      d.maybeExecute();
      d.flush();
    },
  });

  // a viewer of this note that closed with typing it could not save gives it back here, once its save has finished;
  // the editor waits for that, so nothing typed meanwhile is lost
  const [settled, setSettled] = useState(false);
  useEffect(() => {
    const back = () => {
      setSettled(true);
      const k = kept.get(path);
      if (!k || !live.current) return;
      kept.delete(path);
      base.current = k.base;
      type(k.draft);
      toast("Your unsaved text is back");
      saver.maybeExecute();
    };
    void (saving.get(path) ?? Promise.resolve()).then(back, back);
  }, [path, saver]);

  // leaving the editor, or hiding or leaving the tab, saves at once
  const frame = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const { flush } = saver;
    const hidden = () => document.visibilityState === "hidden" && flush();
    const el = frame.current;
    el?.addEventListener("focusout", flush);
    document.addEventListener("visibilitychange", hidden);
    window.addEventListener("pagehide", flush);
    return () => {
      el?.removeEventListener("focusout", flush);
      document.removeEventListener("visibilitychange", hidden);
      window.removeEventListener("pagehide", flush);
    };
  }, [saver]);

  // nothing typed: the newest text on disk is the base
  useEffect(() => {
    if (draft === null && disk) base.current = disk.text;
  }, [draft, disk]);

  const shown = draft ?? disk?.text ?? "";
  const outside =
    draft !== null && disk !== undefined && disk.text !== base.current;

  if (note.isError && !disk) {
    const e = note.error;
    return (
      <p
        role="alert"
        className="px-5 py-4 text-[length:var(--fd-text-sm)] text-muted-foreground"
      >
        {e instanceof ApiError && e.status === 403
          ? "Notes are only available to admins."
          : e instanceof ApiError && e.status === 404
            ? "This note can't be opened: it's missing, too large, or not a plain Markdown file in factory-notes."
            : "The note didn't load. It will try again."}
      </p>
    );
  }
  return (
    <div ref={frame} className={cn("flex h-full min-h-0 flex-col", className)}>
      <div className="flex shrink-0 items-center justify-between gap-3 px-4 pt-3 pb-2 max-md:px-[var(--phone-gutter)]">
        <span className="min-w-0 truncate font-mono text-[length:var(--fd-text-xs)] text-muted-foreground">
          factory-notes/{path}
        </span>
      </div>
      {conflict ? (
        <div
          role="alert"
          className="mx-4 mb-2 flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1 rounded-[var(--fd-radius-md)] border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-[length:var(--fd-text-xs)] text-amber-700 dark:text-amber-200 max-md:mx-[var(--phone-gutter)]"
        >
          <span>
            <b className="font-semibold">Changed on disk where you typed</b>{" "}
            {localTime(conflict.modified)}
          </span>
          <span className="flex gap-2">
            <Button
              size="sm"
              variant="outline"
              className="h-7"
              onClick={() => {
                setConflict(null);
                save(true);
              }}
            >
              Keep mine
            </Button>
            <Button
              size="sm"
              variant="ghost"
              className="h-7"
              onClick={() => {
                base.current = conflict.text;
                saver.cancel();
                setConflict(null);
                type(null);
              }}
            >
              Use the disk's
            </Button>
          </span>
        </div>
      ) : outside ? (
        <p
          role="status"
          className="mx-4 mb-2 flex w-fit max-w-[calc(100%-2rem)] shrink-0 items-center gap-2 rounded-full border border-amber-500/30 bg-amber-500/10 px-3 py-1 text-[length:var(--fd-text-xs)] text-amber-700 dark:text-amber-200 max-md:mx-[var(--phone-gutter)]"
        >
          <span aria-hidden className="size-1.5 rounded-full bg-amber-500" />
          <span>
            <b className="font-semibold">Updated on disk</b>{" "}
            {disk ? localTime(disk.modified) : ""}
          </span>
        </p>
      ) : null}
      {disk && settled && opened.current !== null ? (
        <NoteEditor
          text={shown}
          note={path}
          modified={opened.current}
          onType={(text) => {
            type(text);
            saver.maybeExecute();
          }}
          className="min-h-0 flex-1 px-5 max-md:px-[var(--phone-gutter)] max-md:[&_.cm-editor]:text-base"
        />
      ) : null}
    </div>
  );
}
