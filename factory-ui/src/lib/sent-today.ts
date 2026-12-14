// The messages this page sent that the stats don't hold yet, so the top bar's "N today" goes up at once on each send: the
// service counts a message when it saves it (/live/activity `sent`). A send counts here from the moment it starts until a
// read that started after it settled; when it settles, the stats are read again, so the service's own count, or none for a
// failed send, takes over.
import { useSyncExternalStore } from "react";

/** start is when the send started (ms); landed, when it settled, as a mark (nextMark). */
type Send = { start: number; landed?: number };

// marks order a send settling and a read starting even within one millisecond
let mark = 0;

/** The next mark: a read takes one as it starts, a send as it settles. */
export function nextMark() {
  mark += 1;
  return mark;
}

let sends: readonly Send[] = [];
const listeners = new Set<() => void>();
const landed = new Set<() => void>();

const changed = () => {
  for (const f of listeners) f();
};

/** Notes a message as sent now, and has the stats read again once the send settles. */
export function noteSent<T>(send: Promise<T>): Promise<T> {
  const s: Send = { start: Date.now() };
  sends = [...sends, s];
  changed();
  return send.finally(() => {
    sends = sends.map((x) => (x === s ? { ...x, landed: nextMark() } : x));
    changed();
    for (const f of landed) f();
  });
}

function subscribe(f: () => void) {
  listeners.add(f);
  return () => listeners.delete(f);
}

/** The sends this page made, oldest first. */
export function useSends() {
  return useSyncExternalStore(
    subscribe,
    () => sends,
    () => sends,
  );
}

/** Calls f each time a noted send settles; returns the unsubscribe. */
export function onLanded(f: () => void) {
  landed.add(f);
  return () => {
    landed.delete(f);
  };
}

/** The sends of today (the local day of now) that the read that started at mark read can't hold: those still under way,
 * and those that settled after it started. */
export function pendingToday(list: readonly Send[], read: number, now: Date) {
  const day = new Date(
    now.getFullYear(),
    now.getMonth(),
    now.getDate(),
  ).getTime();
  return list.filter(
    (s) => s.start >= day && (s.landed === undefined || s.landed > read),
  ).length;
}
