import * as MenuPrimitive from "@ui-sdk/react/menu";
import { Check } from "lucide-react";
import {
  type ComponentProps,
  type ReactNode,
  useEffect,
  useRef,
  useState,
} from "react";

import { cn } from "@/lib/utils";

export function Menu({
  modal = true,
  controller,
  open,
  onOpenChange,
  ...props
}: ComponentProps<typeof MenuPrimitive.Menu>) {
  const [fallbackController] = useState(
    MenuPrimitive.createMenuController<unknown>,
  );
  const activeController = controller ?? fallbackController;
  const openedByMenu = useRef(false);
  useEffect(() => {
    // Updating the controlled prop from a shortcut doesn't move focus by itself.
    if (open && !openedByMenu.current)
      void activeController.open({ focus: "first" });
    openedByMenu.current = false;
  }, [open, activeController]);
  return (
    <MenuPrimitive.Menu
      modal={modal}
      controller={activeController}
      open={open}
      onOpenChange={(next, details) => {
        if (next && open === false) openedByMenu.current = true;
        onOpenChange?.(next, details);
      }}
      {...props}
    />
  );
}

export const MenuTrigger = MenuPrimitive.MenuTrigger;
export const MenuGroup = MenuPrimitive.MenuGroup;

export function MenuContent({
  align = "center",
  className,
  collisionPadding = 0,
  sideOffset = 4,
  ...props
}: Omit<ComponentProps<typeof MenuPrimitive.MenuContent>, "className"> & {
  className?: string;
}) {
  return (
    <MenuPrimitive.MenuContent
      align={align}
      collisionPadding={collisionPadding}
      sideOffset={sideOffset}
      className={cn(
        "z-50 max-h-(--available-height) min-w-40 overflow-y-auto overflow-x-hidden rounded-md border border-border bg-card p-1 text-card-foreground shadow-md fd-spring [--spring-scale:0.96] origin-(--transform-origin) [html[data-instant]_&]:transition-none!",
        className,
      )}
      {...props}
    />
  );
}

export function MenuItem({
  className,
  ...props
}: Omit<ComponentProps<typeof MenuPrimitive.MenuItem>, "className"> & {
  className?: string;
}) {
  return (
    <MenuPrimitive.MenuItem
      className={cn(
        "relative flex cursor-default select-none items-center gap-2 rounded-sm px-2 py-1.5 text-xs outline-hidden transition-colors data-highlighted:bg-accent data-highlighted:text-accent-foreground data-disabled:pointer-events-none data-disabled:opacity-50 [&_svg]:pointer-events-none [&_svg]:size-3.5 [&_svg]:shrink-0",
        className,
      )}
      {...props}
    />
  );
}

export function MenuCheckboxItem({
  className,
  children,
  ...props
}: Omit<
  ComponentProps<typeof MenuPrimitive.MenuCheckboxItem>,
  "className" | "children"
> & { className?: string; children?: ReactNode }) {
  return (
    <MenuPrimitive.MenuCheckboxItem
      className={cn(
        "relative flex cursor-default select-none items-center rounded-sm py-1.5 pl-7 pr-2 text-xs outline-hidden transition-colors data-highlighted:bg-accent data-highlighted:text-accent-foreground data-disabled:pointer-events-none data-disabled:opacity-50",
        className,
      )}
      {...props}
    >
      <span className="absolute left-2 flex h-3.5 w-3.5 items-center justify-center">
        <MenuPrimitive.MenuItemIndicator
          keepMounted
          className="data-unchecked:hidden"
        >
          <Check className="h-3.5 w-3.5" />
        </MenuPrimitive.MenuItemIndicator>
      </span>
      {children}
    </MenuPrimitive.MenuCheckboxItem>
  );
}

export function MenuGroupLabel({
  className,
  ...props
}: Omit<ComponentProps<typeof MenuPrimitive.MenuGroupLabel>, "className"> & {
  className?: string;
}) {
  return (
    <MenuPrimitive.MenuGroupLabel
      className={cn(
        "px-2 py-1 text-[11px] font-medium text-muted-foreground",
        className,
      )}
      {...props}
    />
  );
}

export function MenuSeparator({
  className,
  ...props
}: Omit<ComponentProps<typeof MenuPrimitive.MenuSeparator>, "className"> & {
  className?: string;
}) {
  return (
    <MenuPrimitive.MenuSeparator
      className={cn("-mx-1 my-1 h-px bg-border", className)}
      {...props}
    />
  );
}
