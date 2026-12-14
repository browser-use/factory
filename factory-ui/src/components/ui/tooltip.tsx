"use client";

import { useHydrated } from "@tanstack/react-router";
import * as TooltipPrimitive from "@ui-sdk/react/tooltip";
import type { ComponentProps } from "react";

import { cn } from "@/lib/utils";

export function Tooltip({
  delay = 700,
  type = "description",
  ...props
}: ComponentProps<typeof TooltipPrimitive.Tooltip>) {
  return <TooltipPrimitive.Tooltip delay={delay} type={type} {...props} />;
}

export const TooltipTrigger = TooltipPrimitive.TooltipTrigger;

export function TooltipContent({
  className,
  collisionPadding = 0,
  container,
  side = "top",
  sideOffset = 4,
  ...props
}: Omit<ComponentProps<typeof TooltipPrimitive.TooltipContent>, "className"> & {
  className?: string;
}) {
  const body = useHydrated() ? document.body : undefined;
  return (
    <TooltipPrimitive.TooltipContent
      collisionPadding={collisionPadding}
      container={container === undefined ? body : container}
      side={side}
      sideOffset={sideOffset}
      className={cn(
        "z-50 overflow-hidden rounded-md bg-primary px-3 py-1.5 text-xs text-primary-foreground origin-(--transform-origin) transition-[opacity,scale] duration-125 ease-[cubic-bezier(0.23,1,0.32,1)] data-starting-style:opacity-0 data-ending-style:opacity-0 motion-safe:data-starting-style:scale-97 motion-safe:data-ending-style:scale-97 data-instant:duration-0",
        className,
      )}
      {...props}
    />
  );
}
