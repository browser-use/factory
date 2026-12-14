import { useEffect, useRef, useState } from "react";

/** A blip (a read that fails once, a stream the host recycles) is read again within seconds; the page says it is
 * reconnecting only once the reads have failed for this long. */
export const RECONNECT_GRACE_MS = 10_000;
/** A notice on screen this long is reported at once, so Front desk's health alert fires while it lasts. */
export const RECONNECT_REPORT_MS = 10_000;
/** How often failing reads are retried; the page would otherwise wait for its next poll, up to a minute. */
export const RECONNECT_RETRY_MS = 2_000;
/** A restart can take minutes while the service warms up: the chat keeps its last copy and reconnects for this long
 * before it says Front desk is unavailable. */
export const CHAT_DOWN_MS = 120_000;

/**
 * When a read started failing, given its last state: a failure starts the clock, and only a read that succeeds after
 * it (okAt, the time of its newest data, moves past the one the clock started at) stops it. A retry in flight, which
 * leaves a read with no data pending and its failure count at zero, keeps the clock running.
 */
export function failingSince(
  was: { at: number; okAt: number } | null,
  failed: boolean,
  okAt: number,
  now: number,
): { at: number; okAt: number } | null {
  if (was && okAt > was.okAt) was = null;
  if (failed && !was) return { at: now, okAt };
  return was;
}

/** The earlier of two failure clocks; null (not failing) only when both are. */
export const earliest = (a: number | null, b: number | null) =>
  a === null ? b : b === null ? a : Math.min(a, b);

/** When a read started failing (Date.now() time), or null while it reads fine: failingSince, kept across renders. A
 * new key (another query read in its place) starts it again. */
export function useFailingSince(
  failed: boolean,
  okAt: number,
  key = "",
): number | null {
  const was = useRef<{ at: number; okAt: number; key: string } | null>(null);
  const prev = was.current?.key === key ? was.current : null;
  const next = failingSince(prev, failed, okAt, Date.now());
  was.current = next && { ...next, key };
  return next?.at ?? null;
}

/** Whether ms have passed since since (null: never), rendering again when they do. */
export function useLasted(since: number | null, ms: number): boolean {
  const [, rerender] = useState(0);
  const over = since !== null && Date.now() - since >= ms;
  useEffect(() => {
    if (since === null || over) return;
    const timer = setTimeout(
      () => rerender((n) => n + 1),
      Math.max(0, ms - (Date.now() - since)),
    );
    return () => clearTimeout(timer);
  }, [since, over, ms]);
  return over;
}

/**
 * Whether to show the reconnect notice, given when the reads started failing (null: they read fine): it shows once they
 * have failed for the whole grace, and retry reads them again meanwhile. recovered gets how long the reads failed, once
 * they recover from an outage that showed the notice.
 */
export function useReconnectNotice(
  since: number | null,
  retry: () => void,
  recovered?: (ms: number) => void,
): boolean {
  const show = useLasted(since, RECONNECT_GRACE_MS);
  const shownSince = useRef<number | null>(null);
  useEffect(() => {
    if (show) shownSince.current ??= since;
  }, [show, since]);
  const failing = since !== null;
  const recoveredRef = useRef(recovered);
  recoveredRef.current = recovered;
  useEffect(() => {
    if (failing || shownSince.current === null) return;
    const ms = Date.now() - shownSince.current;
    shownSince.current = null;
    recoveredRef.current?.(ms);
  }, [failing]);
  const retryRef = useRef(retry);
  retryRef.current = retry;
  useEffect(() => {
    if (!failing) return;
    const timer = setInterval(() => retryRef.current(), RECONNECT_RETRY_MS);
    return () => clearInterval(timer);
  }, [failing]);
  return show;
}
