import * as DrawerPrimitive from "@ui-sdk/react/drawer";
import type { ComponentProps, ReactNode } from "react";
import { DialogPortal } from "@/components/ui/dialog";
import { cn } from "@/lib/utils";

export function Drawer(props: ComponentProps<typeof DrawerPrimitive.Drawer>) {
  return (
    <DrawerPrimitive.Drawer
      driver="pointer"
      persistentElements={["[data-chat-launcher]", "[data-sonner-toaster]"]}
      {...props}
    />
  );
}

export const { DrawerClose, DrawerTrigger } = DrawerPrimitive;

export function DrawerContent({
  className,
  children,
  ...props
}: Omit<ComponentProps<typeof DrawerPrimitive.DrawerContent>, "children"> & {
  children?: ReactNode;
}) {
  return (
    <DialogPortal>
      <DrawerPrimitive.DrawerBackdrop className="fd-scrim fixed inset-0 z-50" />
      <DrawerPrimitive.DrawerContent
        className={cn(
          "group/drawer-content flex h-auto flex-col bg-background",
          "data-[side=top]:mb-24 data-[side=top]:max-h-[80dvh] data-[side=top]:rounded-b-lg data-[side=top]:border-b",
          "data-[side=bottom]:mt-24 data-[side=bottom]:max-h-[80dvh] data-[side=bottom]:rounded-t-lg data-[side=bottom]:border-t",
          "data-[side=right]:w-3/4 data-[side=right]:border-l data-[side=right]:sm:max-w-sm",
          "data-[side=left]:w-3/4 data-[side=left]:border-r data-[side=left]:sm:max-w-sm",
          className,
        )}
        {...props}
      >
        <div
          aria-hidden
          className="mx-auto mt-4 hidden h-2 w-[100px] shrink-0 rounded-full bg-muted group-data-[side=bottom]/drawer-content:block"
        />
        {children}
        <DrawerClose hidden />
      </DrawerPrimitive.DrawerContent>
    </DialogPortal>
  );
}

export function DrawerHeader({ className, ...props }: ComponentProps<"div">) {
  return (
    <div
      data-slot="drawer-header"
      className={cn(
        "flex flex-col gap-0.5 p-4 group-data-[side=bottom]/drawer-content:text-center group-data-[side=top]/drawer-content:text-center md:gap-1.5 md:text-left",
        className,
      )}
      {...props}
    />
  );
}

export function DrawerTitle({
  className,
  ...props
}: ComponentProps<typeof DrawerPrimitive.DrawerTitle>) {
  return (
    <DrawerPrimitive.DrawerTitle
      className={cn("font-semibold text-foreground", className)}
      {...props}
    />
  );
}

export function DrawerDescription({
  className,
  ...props
}: ComponentProps<typeof DrawerPrimitive.DrawerDescription>) {
  return (
    <DrawerPrimitive.DrawerDescription
      className={cn("text-sm text-muted-foreground", className)}
      {...props}
    />
  );
}
