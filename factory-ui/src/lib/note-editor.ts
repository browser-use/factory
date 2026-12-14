/** The notes viewer's editor: the note's own text in CodeMirror, drawn as it reads. Headings, emphasis, links, lists and
 * pictures look rendered; their Markdown marks show only on the lines the cursor or selection is on, where the text is
 * edited as written. Nothing is rewritten: the editor holds the file's characters, line endings included. */
import { markdown, markdownLanguage } from "@codemirror/lang-markdown";
import { diff } from "@codemirror/merge";
import { ensureSyntaxTree, syntaxTree } from "@codemirror/language";
import type { SyntaxNode } from "@lezer/common";
import {
  Annotation,
  EditorState,
  type Extension,
  Facet,
  type Range,
  StateEffect,
  StateField,
  Transaction,
  type TransactionSpec,
} from "@codemirror/state";
import {
  Decoration,
  type DecorationSet,
  EditorView,
  WidgetType,
} from "@codemirror/view";
import { noteImagePath, noteImageUrl } from "@/lib/notes";

/** Marks a change that came from the file, not from typing, so it is never saved back as typing. */
export const fromDisk = Annotation.define<boolean>();

/** The line ending the file uses, so the editor gives back exactly the file's characters. */
export const lineEnding = (text: string) =>
  text.includes("\r\n") ? "\r\n" : "\n";

/** The note being edited and the file time it opened at; pictures resolve beside the note. */
export const noteFacet = Facet.define<
  { note: string; modified: string },
  { note: string; modified: string }
>({
  combine: (v) => v[0] ?? { note: "", modified: "" },
});

/** Stands for a line break while comparing: the editor counts a line break as one position whatever the file's line
 * ending, and a note never holds this character. */
const BREAK = "\uffff";

/** The changes that turn the editor's text into `next`: only the parts that differ, each on its own, so the cursor, the
 * selection and the pictures between them stay where they are. Null when they are already the same. */
export function syncTo(state: EditorState, next: string) {
  const text = state.sliceDoc();
  if (text === next) return null;
  if (text.includes(BREAK) || next.includes(BREAK))
    return [{ from: 0, to: state.doc.length, insert: next }];
  const sep = state.lineBreak;
  const now = state.doc.toJSON().join(BREAK);
  const want = next.split(sep).join(BREAK);
  // a long or very different text is diffed coarsely rather than slowly, so a rewrite never holds up typing
  const changes = diff(now, want, { scanLimit: 500, timeout: 50 }).map((c) => ({
    from: c.fromA,
    to: c.toA,
    insert: want.slice(c.fromB, c.toB).split(BREAK).join(sep),
  }));
  // text the diff can't split cleanly (half an emoji, which the file can't hold) is replaced whole
  const exact =
    state.changes(changes).apply(state.doc).sliceString(0, undefined, sep) ===
    next;
  return exact ? changes : [{ from: 0, to: state.doc.length, insert: next }];
}

/** The editor's change to `next` from the file: marked as from disk, so it is never saved back as typing, and kept out of
 * the undo history, so Ctrl-Z never takes the file's change back. Null when nothing changes. */
export function diskSync(
  state: EditorState,
  next: string,
): TransactionSpec | null {
  const changes = syncTo(state, next);
  return changes
    ? {
        changes,
        annotations: [fromDisk.of(true), Transaction.addToHistory.of(false)],
      }
    : null;
}

/** What a link's address means once its Markdown escapes and entities are read: "&amp;" is "&", "\\)" is ")". */
const readUrl = (url: string) =>
  url
    .replace(/\\([!-/:-@[-`{-~])/g, "$1")
    .replace(
      /&(?:#(\d+)|#x([0-9a-f]+)|(amp|lt|gt|quot|apos));/gi,
      (m, dec, hex, name) =>
        dec
          ? String.fromCodePoint(Number(dec))
          : hex
            ? String.fromCodePoint(Number.parseInt(hex, 16))
            : ((
                { amp: "&", lt: "<", gt: ">", quot: '"', apos: "'" } as Record<
                  string,
                  string
                >
              )[name.toLowerCase()] ?? m),
    );

/** A reference link's label as Markdown compares it: brackets off, case and runs of space ignored. */
const refKey = (label: string) =>
  label
    .replace(/^\[|\]$/g, "")
    .trim()
    .replace(/\s+/g, " ")
    .toLowerCase();

/** The web address of the link at `pos`, its label included, or null: only http and https open. */
export function linkAt(state: EditorState, pos: number): string | null {
  const tree = syntaxTree(state);
  for (let n: SyntaxNode | null = tree.resolveInner(pos, 1); n; n = n.parent) {
    // a picture's address shows the picture, never a page
    if (n.name === "Image") return null;
    if (n.name !== "Link" && n.name !== "Autolink" && n.name !== "URL")
      continue;
    let url = n.name === "URL" ? n : n.getChild("URL");
    if (url?.parent?.name === "Image") return null;
    if (!url && n.name === "Link") {
      // [label][ref], [ref][] or [ref]: the address is in the note's [ref]: line
      const labels = n.getChildren("LinkLabel");
      const marks = n.getChildren("LinkMark");
      const key = refKey(
        labels.length
          ? state.sliceDoc(
              labels[labels.length - 1].from,
              labels[labels.length - 1].to,
            )
          : state.sliceDoc(marks[0]?.to ?? n.from, marks[1]?.from ?? n.to),
      );
      tree.iterate({
        enter: (d) => {
          if (url) return false;
          if (d.name !== "LinkReference") return;
          const l = d.node.getChild("LinkLabel");
          if (l && refKey(state.sliceDoc(l.from, l.to)) === key)
            url = d.node.getChild("URL");
          return false;
        },
      });
    }
    if (!url) return null;
    const href = readUrl(
      state.sliceDoc(url.from, url.to).replace(/^<|>$/g, ""),
    );
    return /^https?:\/\//i.test(href) ? href : null;
  }
  return null;
}

/** Obsidian's picture size at the end of the alt text, `![alt|600](p)` or `![alt|600x400](p)`: the alt is what comes
 * before the last `|` (or `\|`, in a table). The file keeps the text as written; only the drawing uses the size. */
export function pictureSize(text: string): {
  alt: string;
  width?: number;
  height?: number;
} {
  const m = /^(.*)\|\s*(\d+)(?:x(\d+))?\s*$/s.exec(text);
  if (!m) return { alt: text };
  return {
    // in a table the size follows an escaped pipe, `![alt\|600](p)`, as in Obsidian
    alt: m[1].replace(/\\$/, "").trim(),
    width: Number(m[2]),
    height: m[3] ? Number(m[3]) : undefined,
  };
}

/** Pictures already drawn, by address: a note shows few, and they go with the page. */
const drawn = new Map<string, HTMLImageElement>();

/** A picture shown in place of its Markdown. Two are the same picture when they show the same file, so the editor keeps
 * the one already drawn and never fetches or paints it again while the note is typed in or polled. */
class Picture extends WidgetType {
  constructor(
    readonly path: string,
    readonly url: string,
    /** The alt text as written, size included. */
    readonly text: string,
  ) {
    super();
  }
  eq(o: Picture) {
    return o.path === this.path && o.text === this.text;
  }
  toDOM() {
    // the editor drops lines that scroll far out of view and draws them again on the way back: hand it the picture it
    // already has, so it is never loaded and painted again (Safari blanks a picture it paints again)
    const had = drawn.get(this.url);
    if (had && !had.isConnected && had.dataset.text === this.text) return had;
    const { alt, width, height } = pictureSize(this.text);
    const img = document.createElement("img");
    img.src = this.url;
    img.alt = alt;
    img.dataset.text = this.text;
    img.loading = "eager";
    img.className = width ? "cm-note-img cm-note-img-sized" : "cm-note-img";
    if (width) img.style.width = `${width}px`;
    if (height) img.style.height = `${height}px`;
    drawn.set(this.url, img);
    return img;
  }
  ignoreEvent() {
    return false;
  }
}

class Bullet extends WidgetType {
  eq() {
    return true;
  }
  toDOM() {
    const s = document.createElement("span");
    s.className = "cm-note-bullet";
    s.textContent = "•";
    return s;
  }
}

const hide = Decoration.replace({});
const bullet = Decoration.replace({ widget: new Bullet() });
const mark = (cls: string) => Decoration.mark({ class: cls });
const line = (cls: string) => Decoration.line({ class: cls });

/** The lines the selection touches: there the Markdown shows as written. */
function activeLines(state: EditorState) {
  const lines = new Set<number>();
  if (!state.field(focused, false)) return lines;
  for (const r of state.selection.ranges) {
    const a = state.doc.lineAt(r.from).number;
    const b = state.doc.lineAt(r.to).number;
    for (let n = a; n <= b; n++) lines.add(n);
  }
  return lines;
}

/** How the note reads: what to style, what to hide and what to draw, for the text and selection in `state`. */
export function livePreview(state: EditorState): DecorationSet {
  const tree =
    ensureSyntaxTree(state, state.doc.length, 500) ?? syntaxTree(state);
  const { note, modified } = state.facet(noteFacet);
  const active = activeLines(state);
  const on = (pos: number) => active.has(state.doc.lineAt(pos).number);
  const out: Range<Decoration>[] = [];
  tree.iterate({
    enter: (n) => {
      const name = n.name;
      const heading =
        /^ATXHeading(\d)$/.exec(name) ?? /^SetextHeading(\d)$/.exec(name);
      if (heading) {
        out.push(
          line(`cm-note-h cm-note-h${heading[1]}`).range(
            state.doc.lineAt(n.from).from,
          ),
        );
        return;
      }
      switch (name) {
        case "HeaderMark":
          if (n.node.parent?.name.startsWith("SetextHeading")) {
            // the underline of a heading written as "Title" over "====="
            if (!on(n.from)) out.push(hide.range(n.from, n.to));
          } else if (
            n.node.parent?.name.startsWith("ATXHeading") &&
            !on(n.from)
          ) {
            // the marks and the space after them; a closing run of marks goes with the space before it
            const after = state.sliceDoc(n.to, n.to + 1) === " " ? 1 : 0;
            const before =
              n.from > 0 &&
              state.sliceDoc(n.from - 1, n.from) === " " &&
              after === 0
                ? 1
                : 0;
            if (n.to + after > n.from - before)
              out.push(hide.range(n.from - before, n.to + after));
          }
          return;
        case "StrongEmphasis":
          out.push(mark("cm-note-strong").range(n.from, n.to));
          return;
        case "Emphasis":
          out.push(mark("cm-note-em").range(n.from, n.to));
          return;
        case "Strikethrough":
          out.push(mark("cm-note-strike").range(n.from, n.to));
          return;
        case "InlineCode":
          out.push(mark("cm-note-code").range(n.from, n.to));
          return;
        case "EmphasisMark":
        case "StrikethroughMark":
          if (!on(n.from)) out.push(hide.range(n.from, n.to));
          return;
        case "CodeMark":
          if (n.node.parent?.name === "InlineCode" && !on(n.from))
            out.push(hide.range(n.from, n.to));
          else if (n.node.parent?.name === "FencedCode")
            out.push(mark("cm-note-muted").range(n.from, n.to));
          return;
        case "FencedCode":
        case "CodeBlock":
          for (let p = n.from; p <= n.to; ) {
            const l = state.doc.lineAt(p);
            out.push(line("cm-note-codeblock").range(l.from));
            p = l.to + 1;
          }
          return;
        case "Blockquote":
          for (let p = n.from; p <= n.to; ) {
            const l = state.doc.lineAt(p);
            out.push(line("cm-note-quote").range(l.from));
            p = l.to + 1;
          }
          return;
        case "QuoteMark":
          if (!on(n.from)) {
            const after = state.sliceDoc(n.to, n.to + 1) === " " ? 1 : 0;
            out.push(hide.range(n.from, n.to + after));
          }
          return;
        case "ListItem":
          out.push(line("cm-note-li").range(state.doc.lineAt(n.from).from));
          return;
        case "ListMark":
          if (n.node.parent?.parent?.name === "BulletList" && !on(n.from))
            out.push(bullet.range(n.from, n.to));
          else out.push(mark("cm-note-muted").range(n.from, n.to));
          return;
        case "HorizontalRule":
          out.push(line("cm-note-hr").range(state.doc.lineAt(n.from).from));
          if (!on(n.from))
            out.push(mark("cm-note-hr-text").range(n.from, n.to));
          return;
        case "Link": {
          const url = n.node.getChild("URL");
          out.push(mark("cm-note-link").range(n.from, n.to));
          if (!on(n.from) && !on(n.to)) {
            for (const m of n.node.getChildren("LinkMark"))
              out.push(hide.range(m.from, m.to));
            if (url) out.push(hide.range(url.from, url.to));
            const title = n.node.getChild("LinkTitle");
            if (title) out.push(hide.range(title.from, title.to));
            // the space between the URL and its title
            if (url && title && title.from > url.to)
              out.push(hide.range(url.to, title.from));
          }
          return false;
        }
        case "Image": {
          const url = n.node.getChild("URL");
          const src = url ? state.sliceDoc(url.from, url.to) : "";
          const path = src ? noteImagePath(note, src) : null;
          if (path && !on(n.from) && !on(n.to)) {
            const marks = n.node.getChildren("LinkMark");
            const alt =
              marks.length >= 2
                ? state.sliceDoc(marks[0].to, marks[1].from)
                : "";
            out.push(
              Decoration.replace({
                widget: new Picture(path, noteImageUrl(path, modified), alt),
              }).range(n.from, n.to),
            );
          } else out.push(mark("cm-note-muted").range(n.from, n.to));
          return false;
        }
        case "URL":
          if (n.node.parent?.name !== "Link" && n.node.parent?.name !== "Image")
            out.push(mark("cm-note-link").range(n.from, n.to));
          return;
      }
    },
  });
  return Decoration.set(out, true);
}

/** Whether the editor has the keyboard: until it does, the whole note reads as rendered, its first line included. */
export const focusChanged = StateEffect.define<boolean>();
const focused = StateField.define<boolean>({
  create: () => false,
  update(v, tr) {
    for (const e of tr.effects) if (e.is(focusChanged)) return e.value;
    return v;
  },
});

const preview = StateField.define<DecorationSet>({
  create: livePreview,
  update(deco, tr: Transaction) {
    if (
      tr.docChanged ||
      tr.selection ||
      tr.effects.some((e) => e.is(focusChanged)) ||
      syntaxTree(tr.startState) !== syntaxTree(tr.state)
    )
      return livePreview(tr.state);
    return deco;
  },
  provide: (f) => EditorView.decorations.from(f),
});

/** Everything the note's editor needs besides the view: the file's line ending, Markdown with GitHub's additions, and
 * the drawing above. */
export function noteExtensions(
  text: string,
  note: string,
  modified: string,
): Extension[] {
  return [
    EditorState.lineSeparator.of(lineEnding(text)),
    noteFacet.of({ note, modified }),
    markdown({ base: markdownLanguage }),
    focused,
    EditorView.focusChangeEffect.of((_, on) => focusChanged.of(on)),
    preview,
  ];
}
