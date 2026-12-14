import { createListeners } from "./listeners";

export function createPersonStore<T>({
  prefix,
  parse,
  empty,
  keepUnstored = true,
}: {
  prefix: string;
  parse: (value: unknown) => T;
  empty: T;
  keepUnstored?: boolean;
}) {
  const listeners = createListeners();
  const cache = new Map<
    string,
    { raw: string | null; value: T; unstored?: boolean }
  >();

  function read(who: string): T {
    const key = prefix + who;
    const was = cache.get(key);
    if (was?.unstored) return was.value;
    let raw: string | null;
    try {
      raw = localStorage.getItem(key);
    } catch {
      return was?.value ?? empty;
    }
    if (was && raw === was.raw) return was.value;
    let value: T;
    try {
      value = parse(raw ? JSON.parse(raw) : null);
    } catch {
      value = parse(null);
    }
    cache.set(key, { raw, value });
    return value;
  }

  function write(who: string, value: T) {
    const key = prefix + who;
    const raw = JSON.stringify(value);
    const next = { raw, value, unstored: false };
    if (keepUnstored) cache.set(key, next);
    try {
      localStorage.setItem(key, raw);
      if (!keepUnstored) cache.set(key, next);
    } catch {
      if (!keepUnstored) return;
      next.unstored = true;
    }
    listeners.emit();
  }

  function subscribe(listener: () => void) {
    const unsubscribe = listeners.subscribe(listener);
    const onStorage = (event: StorageEvent) =>
      (event.key === null || event.key.startsWith(prefix)) && listener();
    window.addEventListener("storage", onStorage);
    return () => {
      unsubscribe();
      window.removeEventListener("storage", onStorage);
    };
  }

  return { read, write, subscribe };
}
