import { useHydrated } from "@tanstack/react-router";
import * as PopoverPrimitive from "@ui-sdk/react/popover";
import type { ComponentProps } from "react";
import { cn } from "@/lib/utils";

export const Popover = PopoverPrimitive.Popover;
export const PopoverTrigger = PopoverPrimitive.PopoverTrigger;

export function PopoverContent({
  className,
  align = "center",
  collisionPadding = 0,
  container,
  side = "bottom",
  sideOffset = 4,
  ...props
}: Omit<ComponentProps<typeof PopoverPrimitive.PopoverContent>, "className"> & {
  className?: string;
}) {
  const body = useHydrated() ? document.body : undefined;
  return (
    <PopoverPrimitive.PopoverContent
      align={align}
      collisionPadding={collisionPadding}
      container={container === undefined ? body : container}
      side={side}
      sideOffset={sideOffset}
      className={cn(
        // as a popover it springs from its trigger like a menu (fd-spring's timing); as a sheet (presentation "auto" on a
        // small touch screen) the sheet runs its own slide, so it gets none of this
        "z-50 rounded-md border border-border bg-card p-4 text-card-foreground shadow-md outline-hidden origin-(--transform-origin)",
        "data-[presentation=popover]:transition-[scale,opacity] data-[presentation=popover]:duration-(--spring-time) data-[presentation=popover]:ease-(--spring)",
        "data-[presentation=popover]:data-starting-style:opacity-0 data-[presentation=popover]:data-ending-style:opacity-0",
        "motion-safe:data-[presentation=popover]:data-starting-style:scale-96 motion-safe:data-[presentation=popover]:data-ending-style:scale-96",
        "[html[data-instant]_&]:transition-none!",
        // a sheet gets no --available-height (that comes from placing a popover), so a max-h made of it caps nothing and
        // tall content would rise past the top of the screen; capped like ui-sdk's drawers, it scrolls inside instead
        "data-[presentation=sheet]:max-h-[85dvh] data-[presentation=sheet]:overflow-y-auto",
        className,
      )}
      {...props}
    />
  );
}
