"use client";

import { Separator as SdkSeparator } from "@ui-sdk/react/separator";
import type { ComponentProps } from "react";
import { cn } from "@/lib/utils";

function Separator({
  className,
  orientation = "horizontal",
  decorative = true,
  ...props
}: Omit<ComponentProps<typeof SdkSeparator>, "className"> & {
  className?: string;
}) {
  return (
    <SdkSeparator
      decorative={decorative}
      orientation={orientation}
      className={cn(
        "shrink-0 bg-border",
        orientation === "horizontal" ? "h-[1px] w-full" : "h-full w-[1px]",
        className,
      )}
      {...props}
    />
  );
}

export { Separator };
