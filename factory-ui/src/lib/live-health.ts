// When the live tasks stream (front-desk-stream.ts) last heard from the service: an event or its heartbeat, sent every 10 s
// on a quiet stream. While it is this recent the stream is alive and keeps its reads current, so they skip the reread on
// a tab's return (dashboard-query.tsx, live); a stream that died without a word, or a service without heartbeats, gets
// the reread as before (ios-safari-perf).
let heard = 0;
const ALIVE_MS = 20_000;

export const liveHeard = (at = Date.now()) => {
  heard = at;
};

export const liveStreamAlive = () => Date.now() - heard < ALIVE_MS;
