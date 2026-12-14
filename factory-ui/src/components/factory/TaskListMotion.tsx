import {
  type ReactNode,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";

import type { Task } from "@/lib/front-desk";
import { cn } from "@/lib/utils";

const MOVE_MS = 200;
const EXIT_MS = 150;
const EASE_OUT = "var(--ease-strong-out)";

const calm = () =>
  typeof window !== "undefined" &&
  window.matchMedia("(prefers-reduced-motion: reduce)").matches;

type Ghost = { task: Task; index: number; at: number };
type Rows = { prev: Task[]; ghosts: Map<string, Ghost>; entered: Set<string> };

/**
 * The rows to render: the tasks, plus each task that just left for EXIT_MS so it can fade out,
 * and which ids are new since the list was first shown (they fade in; the first paint does not).
 */
export function useTaskRows(tasks: Task[]) {
  const [rows, setRows] = useState<Rows>(() => ({
    prev: tasks,
    ghosts: new Map(),
    entered: new Set(),
  }));
  if (rows.prev !== tasks) {
    const ids = new Set(tasks.map((t) => t.id));
    const before = new Set(rows.prev.map((t) => t.id));
    const ghosts = new Map(rows.ghosts);
    const entered = new Set(rows.entered);
    if (!calm()) {
      rows.prev.forEach((t, index) => {
        if (ids.has(t.id) || ghosts.has(t.id)) return;
        ghosts.set(t.id, { task: t, index, at: performance.now() });
        entered.delete(t.id);
      });
      for (const t of tasks) if (!before.has(t.id)) entered.add(t.id);
    }
    for (const id of ids) ghosts.delete(id);
    setRows({ prev: tasks, ghosts, entered });
  }

  useEffect(() => {
    if (!rows.ghosts.size) return;
    const next = Math.min(...[...rows.ghosts.values()].map((g) => g.at));
    const timer = setTimeout(
      () => {
        const now = performance.now();
        setRows((r) => ({
          ...r,
          ghosts: new Map(
            [...r.ghosts].filter(([, g]) => now - g.at < EXIT_MS),
          ),
        }));
      },
      Math.max(0, next + EXIT_MS - performance.now()),
    );
    return () => clearTimeout(timer);
  }, [rows.ghosts]);

  const shown = tasks.map((task) => ({ task, leaving: false }));
  const gone = [...rows.ghosts.values()].sort((a, b) => a.index - b.index);
  for (const g of gone)
    shown.splice(Math.min(g.index, shown.length), 0, {
      task: g.task,
      leaving: true,
    });
  return { shown, entered: rows.entered };
}

/** Classes for a row's own enter and exit animation. */
export const rowMotion = (entering: boolean, leaving: boolean) =>
  leaving
    ? "pointer-events-none animate-out fade-out fill-mode-forwards duration-150 motion-reduce:animate-none"
    : entering
      ? "animate-in fade-in slide-in-from-top-1 duration-200 motion-reduce:animate-none"
      : "";

/**
 * FLIP: after each render, a row whose layout position changed starts at its old spot and slides to the new one.
 * A row already sliding picks up from where it is on screen, and a render that moves nothing leaves slides alone.
 */
export function useFlip<T extends HTMLElement>() {
  const ref = useRef<T>(null);
  const tops = useRef(new Map<string, number>());
  useLayoutEffect(() => {
    const list = ref.current;
    if (!list) return;
    const next = new Map<string, number>();
    const still = calm();
    for (const el of Array.from(list.children) as HTMLElement[]) {
      const id = el.dataset.id;
      if (!id) continue;
      const top = el.offsetTop;
      next.set(id, top);
      const was = tops.current.get(id);
      if (was === undefined || was === top || still) continue;
      const sliding = new DOMMatrix(getComputedStyle(el).transform).m42;
      el.style.transition = "none";
      el.style.transform = `translateY(${was - top + sliding}px)`;
      el.getBoundingClientRect();
      el.style.transition = `transform ${MOVE_MS}ms ${EASE_OUT}`;
      el.style.transform = "";
    }
    tops.current = next;
  });
  return ref;
}

/** Shows `children`; when `value` changes the old content fades out while the new fades in, in place. */
export function CrossFade({
  value,
  children,
  className,
  innerClassName,
}: {
  value: string;
  children: ReactNode;
  className?: string;
  innerClassName?: string;
}) {
  const last = useRef(children);
  const [s, setS] = useState<{ value: string; old: ReactNode; n: number }>({
    value,
    old: null,
    n: 0,
  });
  if (s.value !== value)
    setS({ value, old: calm() ? null : last.current, n: s.n + 1 });
  useEffect(() => {
    last.current = children;
  });
  useEffect(() => {
    if (!s.old) return;
    const timer = setTimeout(() => setS((c) => ({ ...c, old: null })), MOVE_MS);
    return () => clearTimeout(timer);
  }, [s.n, s.old]);
  return (
    <span className={cn("relative grid", className)}>
      {s.old ? (
        <span
          key={`old${s.n}`}
          aria-hidden="true"
          className={cn(
            "absolute left-0 top-0 animate-out fade-out fill-mode-forwards duration-200",
            innerClassName,
          )}
        >
          {s.old}
        </span>
      ) : null}
      <span
        key={`new${s.n}`}
        className={cn(
          "col-start-1 row-start-1",
          s.n > 0 &&
            "animate-in fade-in duration-200 motion-reduce:animate-none",
          innerClassName,
        )}
      >
        {children}
      </span>
    </span>
  );
}
