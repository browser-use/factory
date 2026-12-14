import { useLocation } from "@tanstack/react-router";
import { type ComponentType, useEffect, useRef, useState } from "react";
import { useDashboardScope } from "@/lib/dashboard-scope";

type PaletteT = ComponentType<{ initial?: string; onClose: () => void }>;
const load = () => import("./Palette").then((m) => m.default as PaletteT);
const appPage = (p: string) => !p.startsWith("/auth");

/** ⌘K opens the palette anywhere and / on any signed-in page; the chunk loads on idle and the index when it opens. */
export default function Hotkeys() {
  const path = useLocation({ select: (l) => l.pathname });
  const scope = useDashboardScope();
  const [Palette, setPalette] = useState<PaletteT | null>(null);
  const [open, setOpen] = useState<{ q?: string } | null>(null);
  const pathRef = useRef(path);
  pathRef.current = path;

  useEffect(() => {
    if (!appPage(path) || !scope.enabled) return;
    const warm = () => void load().then((P) => setPalette(() => P));
    const id =
      "requestIdleCallback" in window
        ? requestIdleCallback(warm, { timeout: 3000 })
        : setTimeout(warm, 1500);
    return () =>
      "cancelIdleCallback" in window
        ? cancelIdleCallback(id as number)
        : clearTimeout(id as ReturnType<typeof setTimeout>);
  }, [path, scope.enabled]);

  useEffect(() => {
    const show = (q?: string) => {
      setOpen({ q });
      if (!Palette) void load().then((P) => setPalette(() => P));
    };
    const onKey = (e: KeyboardEvent) => {
      const typing =
        /input|textarea|select/i.test(
          (e.target as HTMLElement)?.tagName ?? "",
        ) || (e.target as HTMLElement)?.isContentEditable;
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        e.stopImmediatePropagation();
        setOpen((o) => (o ? null : { q: undefined }));
        if (!Palette) void load().then((P) => setPalette(() => P));
        return;
      }
      if (
        e.key === "/" &&
        appPage(pathRef.current) &&
        !typing &&
        !e.metaKey &&
        !e.ctrlKey &&
        !open
      ) {
        e.preventDefault();
        show();
      }
    };
    const onEvent = (e: Event) =>
      show((e as CustomEvent<string | undefined>).detail);
    document.addEventListener("keydown", onKey, true);
    window.addEventListener("kx:palette", onEvent);
    return () => {
      document.removeEventListener("keydown", onKey, true);
      window.removeEventListener("kx:palette", onEvent);
    };
  }, [Palette, open]);

  useEffect(() => setOpen(null), [path]);

  return open && Palette ? (
    <Palette initial={open.q} onClose={() => setOpen(null)} />
  ) : null;
}
