import { carried, carry } from "./carried-drafts";
import { type CardReference, MAX_FILES } from "./front-desk";

export type Draft = {
  text: string;
  files: File[];
  ref: CardReference | null;
  /** The task the message is about; id "" for one another desk asked for, which the message names by title instead. */
  task: { id: string; title: string } | null;
  error: string | null;
  pending: boolean;
};
export const emptyDraft: Draft = {
  text: "",
  files: [],
  ref: null,
  task: null,
  error: null,
  pending: false,
};
const CARRY = "front-desk-drafts";
const drafts = new Map(
  carried<Pick<Draft, "text" | "ref" | "task">>(CARRY).map(([id, d]) => [
    id,
    { ...emptyDraft, ...d },
  ]),
);
const draftListeners = new Set<() => void>();
export const subscribeDraft = (listener: () => void) => {
  draftListeners.add(listener);
  return () => {
    draftListeners.delete(listener);
  };
};
export function updateDraft(id: string, update: (draft: Draft) => Draft) {
  drafts.set(id, update(drafts.get(id) ?? emptyDraft));
  for (const listener of draftListeners) listener();
}

export const getDraft = (id: string) => drafts.get(id) ?? emptyDraft;

/** Reply on a card: the desk's next message names it. Only that press attaches a card; opening one never does. */
export const replyTo = (id: string, ref: CardReference) =>
  updateDraft(id, (d) => ({ ...d, ref, task: null }));

export const attachTask = (id: string, task: Draft["task"]) =>
  updateDraft(id, (d) => ({ ...d, task, ref: task ? null : d.ref }));

/** × on the chip: the next message names no card. */
export const dropReference = (id: string) =>
  updateDraft(id, (d) => ({ ...d, ref: null }));

export function restoreDraft(
  id: string,
  failed: Pick<Draft, "text" | "files" | "ref" | "task">,
  error: string,
) {
  updateDraft(id, (d) => ({
    text: d.text.trim() ? `${failed.text}\n\n${d.text}` : failed.text,
    files: [...failed.files, ...d.files].slice(0, MAX_FILES),
    ref: failed.ref ?? (failed.task ? null : d.ref),
    task: failed.task ?? (failed.ref ? null : d.task),
    error,
    pending: false,
  }));
}

/** Whether a draft holds what a reload can't carry: files, or a message still being sent. */
export const draftsHold = () =>
  [...drafts.values()].some((d) => d.pending || d.files.length > 0);

export const draftTexts = () => [...drafts.values()].map((d) => d.text);

/** Keeps each draft's text and reference over the reload that follows. */
export const carryDrafts = () =>
  carry(
    CARRY,
    [...drafts].map(([id, { text, ref, task }]) => [id, { text, ref, task }]),
  );

export const dropCarriedDrafts = () => void carried(CARRY);
