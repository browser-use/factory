"use client";

import * as DialogPrimitive from "@ui-sdk/react/dialog";
import { X } from "lucide-react";
import {
  type ComponentProps,
  type ReactNode,
  useEffect,
  useState,
} from "react";
import { createPortal } from "react-dom";
import { cn } from "@/lib/utils";

export function Dialog(props: ComponentProps<typeof DialogPrimitive.Dialog>) {
  return (
    <DialogPrimitive.Dialog
      persistentElements={["[data-chat-launcher]", "[data-sonner-toaster]"]}
      {...props}
    />
  );
}

export const { DialogTrigger, DialogClose } = DialogPrimitive;

export function DialogPortal({ children }: { children: ReactNode }) {
  const [mounted, setMounted] = useState(false);
  useEffect(() => setMounted(true), []);
  return mounted ? createPortal(children, document.body) : null;
}

export function DialogBackdrop() {
  return (
    <DialogPrimitive.DialogBackdrop className="fd-scrim fixed inset-0 z-50 transition-opacity ease-[ease] data-ending-style:opacity-0 data-starting-style:opacity-0 [html[data-instant]_&]:transition-none!" />
  );
}

export const DialogContent = ({
  className,
  children,
  showCloseButton = true,
  ...props
}: Omit<ComponentProps<typeof DialogPrimitive.DialogContent>, "children"> & {
  children?: ReactNode;
  showCloseButton?: boolean;
}) => (
  <DialogPortal>
    <DialogBackdrop />
    <DialogPrimitive.DialogContent
      className={cn(
        "fixed left-1/2 top-1/2 z-50 grid w-full max-w-lg -translate-x-1/2 -translate-y-1/2 gap-4 border bg-background p-6 shadow-[var(--panel-shadow)] fd-spring [--spring-scale:0.96] sm:rounded-lg [html[data-instant]_&]:transition-none!",
        className,
      )}
      {...props}
    >
      {children}
      {showCloseButton ? (
        <DialogClose className="fd-glass fd-press absolute right-3 top-3 grid size-8 place-items-center rounded-full text-muted-foreground hover:text-foreground focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring disabled:pointer-events-none">
          <X className="h-4 w-4" />
          <span className="sr-only">Close</span>
        </DialogClose>
      ) : null}
    </DialogPrimitive.DialogContent>
  </DialogPortal>
);

export function DialogTitle({
  className,
  ...props
}: ComponentProps<typeof DialogPrimitive.DialogTitle>) {
  return (
    <DialogPrimitive.DialogTitle
      className={cn("text-lg font-semibold leading-none", className)}
      {...props}
    />
  );
}

export function DialogDescription({
  className,
  ...props
}: ComponentProps<typeof DialogPrimitive.DialogDescription>) {
  return (
    <DialogPrimitive.DialogDescription
      className={cn("text-sm text-muted-foreground", className)}
      {...props}
    />
  );
}
