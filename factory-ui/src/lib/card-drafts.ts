import { carried, carry } from "./carried-drafts";

/** What was typed and chosen and not sent on each card this visit, by the card's chat root, so closing the chat or moving to
 * another card keeps it. Every box on screen for a card reads the same draft: the Inbox's box, a file's box and the chat
 * beside the card. */
export type CardDraft = { text: string; files: File[] };
export const emptyCardDraft: CardDraft = { text: "", files: [] };

const CARRY = "card-drafts";
const drafts = new Map(
  carried<string>(CARRY).map(([root, text]): [string, CardDraft] => [
    root,
    { text, files: [] },
  ]),
);
const listeners = new Set<() => void>();

export const subscribeCardDrafts = (listener: () => void) => {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
};

export const cardDraft = (root: string) => drafts.get(root) ?? emptyCardDraft;

export function updateCardDraft(
  root: string,
  update: (d: CardDraft) => CardDraft,
) {
  drafts.set(root, update(cardDraft(root)));
  for (const listener of listeners) listener();
}

/** Whether a card's draft holds files, which a reload can't carry. */
export const cardDraftsHold = () =>
  [...drafts.values()].some((d) => d.files.length > 0);

export const cardDraftTexts = () => [...drafts.values()].map((d) => d.text);

/** Keeps each card's typed text over the reload that follows. */
export const carryCardDrafts = () =>
  carry(
    CARRY,
    [...drafts].map(([root, d]) => [root, d.text]),
  );

export const dropCarriedCardDrafts = () => void carried(CARRY);
