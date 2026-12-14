import type { ComponentProps, ReactNode } from "react";
import {
  Drawer,
  DrawerContent,
  DrawerHeader,
  DrawerTitle,
} from "@/components/ui/drawer";

export function PhoneListDrawer({
  open,
  onOpenChange,
  title,
  finalFocus,
  padded,
  children,
}: Pick<ComponentProps<typeof Drawer>, "open" | "onOpenChange"> &
  Pick<ComponentProps<typeof DrawerContent>, "finalFocus"> & {
    title: string;
    padded?: boolean;
    children: ReactNode;
  }) {
  const body = padded
    ? "min-h-0 px-5 pb-[max(1.5rem,env(safe-area-inset-bottom))] pt-3 text-[length:var(--phone-ui)]"
    : "px-2 pb-[max(1rem,env(safe-area-inset-bottom))] pt-2";
  return (
    <Drawer open={open} onOpenChange={onOpenChange}>
      {/* solid: a full-height list read over the chat; glass let the chat show through it */}
      <DrawerContent className="bg-card" finalFocus={finalFocus}>
        <DrawerHeader className="sr-only">
          <DrawerTitle>{title}</DrawerTitle>
        </DrawerHeader>
        <div className={`overflow-y-auto overscroll-contain ${body}`}>
          {children}
        </div>
      </DrawerContent>
    </Drawer>
  );
}
