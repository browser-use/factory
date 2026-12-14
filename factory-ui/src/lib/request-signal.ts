export function requestSignal(timeoutMs: number, parent?: AbortSignal | null) {
  const deadline = AbortSignal.timeout(timeoutMs);
  return parent ? AbortSignal.any([parent, deadline]) : deadline;
}
