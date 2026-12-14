// The note as one live editor: click anywhere in it and type. It holds the file's characters exactly, shows the
// Markdown marks only where the cursor is, and takes changes from disk as the smallest edit, so the cursor and the
// pictures stay where they are.
import { defaultKeymap, history, historyKeymap } from "@codemirror/commands";
import { EditorView, keymap } from "@codemirror/view";
import { EditorState } from "@codemirror/state";
import { useLayoutEffect, useRef } from "react";
import { diskSync, fromDisk, linkAt, noteExtensions } from "@/lib/note-editor";
import { cn } from "@/lib/utils";
import { openLink as openWebLink } from "@/lib/external-links";

/** Links open on a Cmd- or Ctrl-click, and only to the web: a plain click places the cursor, as in any editor. */
function openLink(e: MouseEvent, view: EditorView) {
  if (!(e.metaKey || e.ctrlKey)) return false;
  const pos = view.posAtCoords({ x: e.clientX, y: e.clientY });
  if (pos === null) return false;
  const url = linkAt(view.state, pos);
  if (!url) return false;
  openWebLink(url);
  return true;
}

const theme = EditorView.theme({
  "&": {
    height: "100%",
    fontSize: "var(--fd-text-base)",
    backgroundColor: "transparent",
  },
  "&.cm-focused": { outline: "none" },
  ".cm-scroller": {
    fontFamily: "inherit",
    lineHeight: "1.65",
    overflow: "auto",
  },
  ".cm-content": { padding: "4px 0 32px", caretColor: "var(--foreground)" },
  ".cm-line": { padding: "0" },
  ".cm-note-h": { fontWeight: "600", lineHeight: "1.3", paddingTop: "0.6em" },
  ".cm-note-h1": { fontSize: "1.5em" },
  ".cm-note-h2": { fontSize: "1.25em" },
  ".cm-note-h3": { fontSize: "1.1em" },
  ".cm-note-strong": { fontWeight: "600" },
  ".cm-note-em": { fontStyle: "italic" },
  ".cm-note-strike": { textDecoration: "line-through" },
  ".cm-note-code": {
    fontFamily: "var(--font-mono), monospace",
    fontSize: "var(--fd-note-code)",
    backgroundColor: "var(--muted)",
    borderRadius: "var(--fd-r-4)",
    padding: "0 3px",
  },
  ".cm-note-codeblock": {
    fontFamily: "var(--font-mono), monospace",
    fontSize: "var(--fd-note-code)",
    backgroundColor: "var(--muted)",
    padding: "0 8px",
  },
  ".cm-note-quote": {
    borderLeft: "3px solid var(--border)",
    paddingLeft: "10px",
    color: "var(--muted-foreground)",
  },
  ".cm-note-link": {
    color: "var(--primary)",
    textDecoration: "underline",
    textUnderlineOffset: "2px",
  },
  ".cm-note-muted": { color: "var(--muted-foreground)" },
  // a list item's wrapped lines start under its words, not under its bullet
  ".cm-note-li": { paddingLeft: "1.25em", textIndent: "-1.25em" },
  ".cm-note-bullet": { color: "var(--muted-foreground)", padding: "0 2px" },
  ".cm-note-hr-text": { color: "transparent" },
  ".cm-note-hr": {
    backgroundImage: "linear-gradient(var(--border), var(--border))",
    backgroundSize: "100% 1px",
    backgroundPosition: "center",
    backgroundRepeat: "no-repeat",
  },
  // a picture with no size fills the text column up to about 720 px; one with a size keeps it, never wider than the panel
  ".cm-note-img": {
    display: "block",
    width: "100%",
    maxWidth: "720px",
    margin: "12px 0",
    borderRadius: "var(--fd-radius-md)",
    border: "1px solid var(--border)",
    background: "white",
  },
  ".cm-note-img-sized": { maxWidth: "100%", objectFit: "contain" },
});

export function NoteEditor({
  text,
  note,
  modified,
  onType,
  className,
}: {
  /** What the editor should hold: the typing, or the file when nothing is typed. */
  text: string;
  note: string;
  /** The file time the note opened at; pictures load at it. */
  modified: string;
  onType: (text: string) => void;
  className?: string;
}) {
  const host = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView | null>(null);
  const typed = useRef(onType);
  typed.current = onType;
  // typing the page has not drawn yet: a change from disk waits for it, so it never puts back older text
  const unseen = useRef<string | null>(null);

  // made once per note; later text arrives through the effect below
  useLayoutEffect(() => {
    if (!host.current) return;
    const v = new EditorView({
      parent: host.current,
      state: EditorState.create({
        doc: text,
        extensions: [
          ...noteExtensions(text, note, modified),
          history(),
          keymap.of([...defaultKeymap, ...historyKeymap]),
          EditorView.lineWrapping,
          EditorView.contentAttributes.of({
            "aria-label": "Note text",
            spellcheck: "false",
            autocapitalize: "sentences",
          }),
          EditorView.domEventHandlers({ mousedown: openLink }),
          EditorView.updateListener.of((u) => {
            if (
              !u.docChanged ||
              u.transactions.every((t) => t.annotation(fromDisk))
            )
              return;
            const s = u.state.sliceDoc();
            unseen.current = s;
            typed.current(s);
          }),
          theme,
        ],
      }),
    });
    view.current = v;
    return () => {
      v.destroy();
      view.current = null;
    };
  }, [note]);

  // the file or a merge changed what the editor should hold: make only that change, in the same commit as the page, so
  // no keystroke lands between them. Text from before typing the page hasn't drawn yet is left alone; if the page never
  // draws that typing (it chose the disk's text instead), the newest text is taken a frame later.
  const latest = useRef(text);
  latest.current = text;
  useLayoutEffect(() => {
    const sync = () => {
      const v = view.current;
      if (!v) return;
      const change = diskSync(v.state, latest.current);
      if (change) v.dispatch(change);
    };
    const typing = unseen.current;
    if (typing === null) return sync();
    if (typing === text) {
      unseen.current = null;
      return;
    }
    const f = requestAnimationFrame(() => {
      if (unseen.current !== typing) return;
      unseen.current = null;
      sync();
    });
    return () => cancelAnimationFrame(f);
  }, [text]);

  return <div ref={host} className={cn("h-full min-h-0", className)} />;
}
