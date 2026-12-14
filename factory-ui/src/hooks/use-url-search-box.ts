import { useEffect, useState } from "react";

/** A search box that writes the URL's q 300 ms after typing stops; Back and Forward restore q without typing, so the box follows the URL. */
export function useUrlSearchBox(
  q: string,
  set: (q: string, replace: boolean) => void,
) {
  const [typed, setTyped] = useState(q);
  useEffect(() => {
    setTyped((t) => (t.trim() === q ? t : q));
  }, [q]);
  useEffect(() => {
    const t = setTimeout(() => {
      const next = typed.trim();
      // the first keystroke of a search gets its own history entry; edits replace it
      if (next !== q) set(next, q !== "");
    }, 300);
    return () => clearTimeout(t);
  }, [typed, q]);
  return [typed, setTyped] as const;
}
