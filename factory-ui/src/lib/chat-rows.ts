// Fold automatic events and their replies together using the service’s auto marker.
import type { ChatItem } from "@/lib/front-desk";

/** The service's line about a card or a waiting worker ("card posted · task · title · link"). */
export const CARDS_SENDER = "factory-cards";

export const isReportLine = (it: ChatItem) =>
  it.sender === CARDS_SENDER && /^(files|report) posted · /.test(it.text);

/** The senders of lines no person wrote: the service's card lines and GitHub. */
const SERVICE_SENDERS = new Set([CARDS_SENDER, "github"]);

/** A line no person wrote: a card line or GitHub. */
export const isServiceLine = (it: { sender: string }) =>
  SERVICE_SENDERS.has(it.sender);

/** A message a person wrote. */
export const isPerson = (it: { role: string; sender: string }) =>
  it.role === "user" && !SERVICE_SENDERS.has(it.sender);

/** A line of the conversation itself: a person's message, a file report, or a desk reply not tidied away or marked quiet.
 * The filters always keep these (lib/chat-filters.ts), folded or not. */
export const inConversation = (it: ChatItem) =>
  it.role === "user"
    ? isPerson(it) || isReportLine(it)
    : !it.hidden && !it.quiet;

/** Whether a line shows in full: a line of the conversation that is not part of an automatic event. */
export const shownInFull = (it: ChatItem) => !it.auto && inConversation(it);

/** Whether a line folds to one line: what does not show in full, but a card line, which is one already. */
export const foldsToOneLine = (it: ChatItem) =>
  !shownInFull(it) && it.sender !== CARDS_SENDER;

/** The chat as it is drawn: a line on its own, or a run of folded lines that shows as one line until it is opened. */
export type ChatSegment =
  | { kind: "line"; item: ChatItem }
  | { kind: "run"; items: ChatItem[] };

/** Whether a line has words: spaces and invisible marks are none. */
const hasWords = (text: string) => /[\p{L}\p{N}]/u.test(text);

/** Front desk's own summary in an update group: a desk reply with words, or one still being written, not quiet and not tidied
 * away. */
export const isPostSummary = (it: ChatItem) =>
  it.role === "front-desk" &&
  !it.quiet &&
  !it.hidden &&
  (!!it.running || hasWords(it.text) || !!it.started?.length);

/** A desk reply that says nothing: no words, nothing it carries or started and nothing that reached it. It adds no line. */
const saysNothing = (it: ChatItem) =>
  it.role === "front-desk" &&
  !it.running &&
  !hasWords(it.text) &&
  !it.received?.length &&
  !it.files?.length &&
  !it.media?.length &&
  !it.linked?.length &&
  !it.views?.length &&
  !it.started?.length;

/**
 * Groups each run of two or more lines that don't show in full into one update group, so the chat between his messages reads as one group per run. An automatic event is a
 * group even alone. A line for which standsAlone is true (an
 * open card) stays on its own and splits the run: nothing waiting for him hides inside one. A reply that says nothing
 * adds no line, and a group without a word from Front desk joins the group before it instead of standing alone.
 */
export function chatSegments(
  items: ChatItem[],
  standsAlone: (it: ChatItem) => boolean,
): ChatSegment[] {
  const out: ChatSegment[] = [];
  let run: ChatItem[] = [];
  let group: ChatItem[] | undefined;
  const end = () => {
    if (run.length > 1 || run.some((it) => it.auto)) {
      if (group && !run.some(isPostSummary)) group.push(...run);
      else {
        group = run;
        out.push({ kind: "run", items: run });
      }
    } else for (const item of run) out.push({ kind: "line", item });
    run = [];
  };
  for (const item of items) {
    if (shownInFull(item) || standsAlone(item)) {
      end();
      out.push({ kind: "line", item });
    } else if (!saysNothing(item)) run.push(item);
  }
  end();
  return out;
}

/** The card a card line is about, from its link ("… · /factory?card=<id>"). */
export const cardLineId = (it: ChatItem) =>
  it.sender === CARDS_SENDER && !isReportLine(it)
    ? it.text.match(/[?&]card=([\d.]+)$/)?.[1]
    : undefined;

/** The time a run spans, from its first and last line's local times, the zone named once: "10:56–11:04 IST". */
export function runSpan(first: string, last: string) {
  if (first === last) return last;
  const zone = last.slice(last.lastIndexOf(" "));
  return `${first.endsWith(zone) ? first.slice(0, -zone.length) : first}–${last}`;
}

/** Whether a run is open: any of its lines was opened, so it stays open as lines join it at either end. */
export const runOpen = (opened: ReadonlySet<string>, run: ChatItem[]) =>
  run.some((it) => opened.has(it.id));

/** The lines opened once a run is opened or closed: all of its lines, or none of them. */
export function setRunOpen(
  opened: ReadonlySet<string>,
  run: ChatItem[],
  open: boolean,
): ReadonlySet<string> {
  const now = new Set(opened);
  for (const it of run) open ? now.add(it.id) : now.delete(it.id);
  return now;
}

/**
 * A run's React key: the line before it (two runs are never next to each other), so it stays the same as lines join the
 * run at either end, from a newer message or an older page, and what was opened inside it stays open.
 */
export const runKey = (segments: ChatSegment[], at: number) => {
  const before = segments[at - 1];
  return before?.kind === "line" ? `run:after:${before.item.id}` : "run:start";
};
