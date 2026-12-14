import type { QueryClient } from "@tanstack/react-query";
import { useSyncExternalStore } from "react";
import { createListeners } from "@/lib/listeners";
import {
  approvalsKey,
  cardHistoryKey,
  type FrontDeskApprovals,
} from "@/lib/front-desk";

/** How long a card stays off the list once its answer is sent: the service closes an ask answered in the chat seconds later,
 * and an answer it does not take brings the card back. */
const SETTLE_MS = 60_000;

/** The cards answered from this page, off the open list from the press on, with the timer that ends it once the answer is
 * sent. Every way to answer a card goes through these three: the press, a failed send, a sent answer. */
const answered = new Map<string, ReturnType<typeof setTimeout> | undefined>();
let ids: readonly string[] = [];
const { subscribe, emit } = createListeners();
function set(id: string, on: boolean, timer?: ReturnType<typeof setTimeout>) {
  clearTimeout(answered.get(id));
  if (on) answered.set(id, timer);
  else answered.delete(id);
  ids = [...answered.keys()];
  emit();
}
const read = () => ids;
export const useAnsweredCards = () =>
  useSyncExternalStore(subscribe, read, read);

/** What each answer sent from this page said, so the card's chat line can keep showing it once the card has left the open
 * list (a reload drops it; the chat's own "card answered" line stays the record). */
let said: ReadonlyMap<string, string> = new Map();
const readSaid = () => said;
export const useAnswersSaid = () =>
  useSyncExternalStore(subscribe, readSaid, readSaid);
export function rememberAnswer(id: string, text: string) {
  said = new Map(said).set(id, text);
  emit();
}

let openedStepUps: ReadonlySet<string> = new Set();
const readOpenedStepUps = () => openedStepUps;
export const useOpenedStepUps = () =>
  useSyncExternalStore(subscribe, readOpenedStepUps, readOpenedStepUps);
export function rememberStepUp(id: string) {
  if (openedStepUps.has(id)) return;
  openedStepUps = new Set(openedStepUps).add(id);
  emit();
}

/** An answer was pressed: its card leaves the list and the count at once. */
export const takeCard = (id: string) => set(id, true);

/** The send failed: the card is back. */
export const putCardBack = (id: string) => set(id, false);

/** The service has the answer, so a reload must not paint the card and the next read starts after it. */
export function cardSent(
  qc: QueryClient,
  scope: readonly unknown[],
  id: string,
) {
  set(
    id,
    true,
    setTimeout(() => set(id, false), SETTLE_MS),
  );
  qc.setQueryData<FrontDeskApprovals>(
    [...scope, ...approvalsKey],
    (d) => d && { ...d, approvals: d.approvals.filter((x) => x.id !== id) },
  );
  void qc.invalidateQueries({ queryKey: [...scope, ...approvalsKey] });
  void qc.invalidateQueries({ queryKey: [...scope, ...cardHistoryKey] });
}
