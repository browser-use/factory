"use client";

import * as DialogPrimitive from "@ui-sdk/react/dialog";
import { cva, type VariantProps } from "class-variance-authority";
import { X } from "lucide-react";
import type { ComponentProps, ReactNode } from "react";

import {
  Dialog as Sheet,
  DialogBackdrop,
  DialogClose as SheetClose,
  DialogDescription as SheetDescription,
  DialogPortal,
} from "@/components/ui/dialog";
import { cn } from "@/lib/utils";

const sheetVariants = cva(
  "fd-spring fd-spring-slide fixed z-50 gap-4 bg-background p-6 shadow-lg [--spring-opacity:1]",
  {
    variants: {
      side: {
        top: "inset-x-0 top-0 border-b [--spring-y:-100%]",
        bottom: "inset-x-0 bottom-0 border-t [--spring-y:100%]",
        left: "inset-y-0 left-0 h-full w-3/4 border-r [--spring-x:-100%] sm:max-w-sm",
        right:
          "inset-y-0 right-0 h-full w-3/4 border-l [--spring-x:100%] sm:max-w-sm",
      },
    },
    defaultVariants: {
      side: "right",
    },
  },
);

const SheetContent = ({
  side = "right",
  className,
  children,
  ...props
}: Omit<ComponentProps<typeof DialogPrimitive.DialogContent>, "children"> &
  VariantProps<typeof sheetVariants> & { children?: ReactNode }) => (
  <DialogPortal>
    <DialogBackdrop />
    <DialogPrimitive.DialogContent
      className={cn(sheetVariants({ side }), className)}
      {...props}
    >
      <SheetClose className="absolute right-4 top-4 rounded-sm opacity-70 ring-offset-background transition-opacity hover:opacity-100 focus:outline-hidden focus:ring-2 focus:ring-ring focus:ring-offset-2 disabled:pointer-events-none data-open:bg-secondary">
        <X className="h-4 w-4" />
        <span className="sr-only">Close</span>
      </SheetClose>
      {children}
    </DialogPrimitive.DialogContent>
  </DialogPortal>
);

const SheetHeader = ({ className, ...props }: ComponentProps<"div">) => (
  <div
    className={cn(
      "flex flex-col space-y-2 text-center sm:text-left",
      className,
    )}
    {...props}
  />
);
const SheetTitle = ({
  className,
  ...props
}: ComponentProps<typeof DialogPrimitive.DialogTitle>) => (
  <DialogPrimitive.DialogTitle
    className={cn("text-lg font-semibold text-foreground", className)}
    {...props}
  />
);

export {
  Sheet,
  SheetClose,
  SheetContent,
  SheetHeader,
  SheetTitle,
  SheetDescription,
};
