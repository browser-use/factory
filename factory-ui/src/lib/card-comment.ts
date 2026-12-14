/** Click to comment on a card's page: what the page's frame reports about the
 * element a person clicked in Comment mode (FRAME_COMMENT in HtmlPage), and the card chat line it becomes. */

/** The element a person picked, as the frame reports it: its tag, its visible words (cut short), the nearest heading
 * above it, a short CSS path, and its box in the frame. The id names it to the frame, which draws its pin. */
export type CommentPick = {
  id: string;
  tag: string;
  text: string;
  h2: string;
  path: string;
};

const TEXT_MAX = 120;
const H2_MAX = 80;
const PATH_MAX = 300;

const cut = (s: string, max: number) => {
  const one = s.replace(/\s+/g, " ").trim();
  return one.length > max ? `${one.slice(0, max - 1)}…` : one;
};

/** A frame's report, checked: anything else in the message, or a field of the wrong shape, and it is dropped. Strings
 * are cut again here, as the line goes to a worker. */
export function parsePick(data: unknown): CommentPick | undefined {
  if (typeof data !== "object" || data === null) return undefined;
  const d = data as Record<string, unknown>;
  const { id, tag, text, h2, path } = d;
  if (
    typeof id !== "string" ||
    !/^[a-z0-9]{1,16}$/.test(id) ||
    typeof tag !== "string" ||
    // SVG keeps its mixed case (textPath, foreignObject)
    !/^[A-Za-z][A-Za-z0-9-]{0,31}$/.test(tag) ||
    typeof text !== "string" ||
    typeof h2 !== "string" ||
    typeof path !== "string" ||
    !path
  )
    return undefined;
  return {
    id,
    tag,
    text: cut(text, TEXT_MAX),
    h2: cut(h2, H2_MAX),
    path: cut(path, PATH_MAX),
  };
}

/** The card chat line for one pin: `On <tag> "<text>" (under "<h2>", path <css>): <comment>`; the text and heading are
 * left out when the element has none. */
export function commentLine(p: CommentPick, note: string) {
  const text = p.text ? ` "${p.text}"` : "";
  const under = p.h2 ? `under "${p.h2}", ` : "";
  return `On ${p.tag}${text} (${under}path ${p.path}): ${note.trim()}`;
}

/** The short name a pin shows beside its number. */
export function pinLabel(p: CommentPick) {
  const what = p.text ? `“${cut(p.text, 48)}”` : p.tag;
  return p.h2 ? `${what} · under ${cut(p.h2, 40)}` : what;
}
