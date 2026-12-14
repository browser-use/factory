import { useEffect, useRef } from "react";

/** True once the page was in the background (document.visibilityState "hidden") while outage held, counting the moment
 * it began. It keeps its value after the outage ends, for the report that closes it, and starts again with the next. */
export function useHiddenDuring(outage: boolean) {
  const hidden = useRef(false);
  useEffect(() => {
    if (!outage) return;
    const mark = () => {
      if (document.visibilityState === "hidden") hidden.current = true;
    };
    hidden.current = false;
    mark();
    document.addEventListener("visibilitychange", mark);
    return () => document.removeEventListener("visibilitychange", mark);
  }, [outage]);
  return hidden;
}
