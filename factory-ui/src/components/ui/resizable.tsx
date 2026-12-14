import * as ResizablePrimitive from "@ui-sdk/react/resizable";
import { GripVertical } from "lucide-react";
import { type ComponentProps, useEffect, useRef, useState } from "react";

import { cn } from "@/lib/utils";

type GroupProps = ComponentProps<typeof ResizablePrimitive.Resizable>;

function ResizablePanelGroup({
  className,
  controller,
  onLayoutChange,
  ...props
}: GroupProps & { pixelResize?: { panels: number; flexibleIndex: number } }) {
  const { pixelResize, ...groupProps } = props;
  const [ownController] = useState(
    ResizablePrimitive.createResizableController,
  );
  const activeController = controller ?? ownController;
  const group = useRef<HTMLDivElement>(null);
  const snapshot = useRef<{ width: number; layout: number[] }>(null);
  const { panels = 0, flexibleIndex = 0 } = pixelResize ?? {};

  useEffect(() => {
    const element = group.current;
    if (!element || panels < 2) return;
    const measure = () => {
      const dividers = element.querySelectorAll<HTMLElement>(
        ':scope > [data-slot="resizable-handle"]',
      );
      const width =
        element.clientWidth -
        Array.from(dividers).reduce(
          (total, divider) => total + divider.offsetWidth,
          0,
        );
      const layout = activeController.getLayout();
      if (width <= 0 || layout.length !== panels) return;
      const previous = snapshot.current;
      if (previous && width !== previous.width) {
        const next = previous.layout.map(
          (size) => (size * previous.width) / width,
        );
        next[flexibleIndex] +=
          100 - next.reduce((total, size) => total + size, 0);
        activeController.setLayout(next, { reason: "resize" });
      }
      snapshot.current = { width, layout: activeController.getLayout() };
    };
    measure();
    let frame = 0;
    const observer = new ResizeObserver(() => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(measure);
    });
    observer.observe(element);
    return () => {
      observer.disconnect();
      cancelAnimationFrame(frame);
      snapshot.current = null;
    };
  }, [activeController, flexibleIndex, panels]);

  return (
    <ResizablePrimitive.Resizable
      className={cn("flex h-full w-full", className)}
      controller={activeController}
      onLayoutChange={(layout, details) => {
        onLayoutChange?.(layout, details);
        if (snapshot.current && details.reason !== "resize")
          snapshot.current.layout = layout;
      }}
      {...groupProps}
      ref={group}
    />
  );
}

const ResizablePanel = ResizablePrimitive.ResizablePanel;

// shadcn's stock ResizableHandle (ui.shadcn.com/docs/components/resizable) on the UI SDK primitive, plus z-10: without
// it the card panel beside the handle paints over its ::after grab area, so the card frame takes those presses.
const ResizableHandle = ({
  withHandle,
  className,
  ...props
}: ComponentProps<typeof ResizablePrimitive.ResizableHandle> & {
  withHandle?: boolean;
}) => (
  <ResizablePrimitive.ResizableHandle
    className={cn(
      "relative z-10 flex w-px items-center justify-center bg-border after:absolute after:inset-y-0 after:left-1/2 after:w-1 after:-translate-x-1/2 focus-visible:outline-hidden focus-visible:ring-1 focus-visible:ring-ring focus-visible:ring-offset-1 data-[orientation=vertical]:h-px data-[orientation=vertical]:w-full data-[orientation=vertical]:after:left-0 data-[orientation=vertical]:after:h-1 data-[orientation=vertical]:after:w-full data-[orientation=vertical]:after:translate-x-0 data-[orientation=vertical]:after:-translate-y-1/2 [&[data-orientation=vertical]>div]:rotate-90",
      className,
    )}
    {...props}
  >
    {withHandle ? (
      <div className="z-10 flex h-4 w-3 items-center justify-center rounded-xs border bg-border">
        <GripVertical className="size-2.5" />
      </div>
    ) : null}
  </ResizablePrimitive.ResizableHandle>
);

export type LayoutStorage = ResizablePrimitive.ResizableStorage;

export function createLegacyLayoutStorage(
  id: string,
  panelSets: readonly (readonly string[])[],
): LayoutStorage {
  return {
    getItem(key) {
      if (typeof localStorage === "undefined") return null;
      let layouts: Record<string, unknown> = {};
      try {
        const saved = JSON.parse(localStorage.getItem(key) ?? "null");
        if (saved && typeof saved === "object" && !Array.isArray(saved))
          layouts = saved;
      } catch {}
      for (const ids of panelSets) {
        const panelKey = ids.join(",");
        if (Object.hasOwn(layouts, panelKey)) continue;
        try {
          const oldKey = `react-resizable-panels:${id}:${ids.join(":")}`;
          const old = JSON.parse(localStorage.getItem(oldKey) ?? "null");
          const sizes = ids.map((panel) => old?.[panel]);
          if (sizes.every((size) => Number.isFinite(size)))
            layouts[panelKey] = sizes;
        } catch {}
      }
      return JSON.stringify(layouts);
    },
    setItem(key, value) {
      if (typeof localStorage !== "undefined") localStorage.setItem(key, value);
    },
  };
}

export { ResizableHandle, ResizablePanel, ResizablePanelGroup };
