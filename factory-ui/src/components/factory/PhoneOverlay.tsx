import { ChevronLeft, X } from "lucide-react";
import {
  type ComponentProps,
  createContext,
  type ReactNode,
  useContext,
} from "react";
import { RoundButton } from "@/components/factory/FrontDeskPhone";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  Drawer,
  DrawerClose,
  DrawerContent,
  DrawerDescription,
  DrawerTitle,
} from "@/components/ui/drawer";
import { useMedia } from "@/lib/use-media";
import { cn } from "@/lib/utils";

/** Phones and anything with a touch screen (an iPad at any width, with or without a trackpad) get drawers; a computer with only a mouse keeps its dialogs. */
export const useDrawers = () =>
  useMedia("(max-width: 767px), (any-pointer: coarse)");

/** A drawer that fills the screen below the status bar (fd-full-sheet: the chat launcher steps aside, globals.css). */
const FULL_SCREEN =
  "fd-full-sheet h-[calc(100dvh-env(safe-area-inset-top))] pb-[env(safe-area-inset-bottom)] outline-none [touch-action:pinch-zoom]! data-[side=bottom]:mt-0 data-[side=bottom]:max-h-none";

/** A chat drawer that leaves the status bar's strip above it, with a larger grab bar; phone only (fd-phone-sheet: the
 * chat launcher steps aside there, globals.css). */
export const PHONE_SHEET =
  "fd-desktop fd-phone-sheet h-[calc(100dvh-max(0.75rem,env(safe-area-inset-top)))] rounded-t-[var(--phone-radius)] border-0 data-[side=bottom]:mt-0 data-[side=bottom]:max-h-none data-[side=bottom]:rounded-t-[var(--phone-radius)] data-[side=bottom]:border-t-0 md:hidden [&>div:first-child]:mt-2.5 [&>div:first-child]:h-1.5 [&>div:first-child]:w-12";

/** A phone drawer's title row: a round close button, the title and a grey line under it (read aloud only when there is
 * none), then any round buttons. `className` replaces the row's bottom rule and padding. */
export function DrawerHead({
  title,
  subtitle,
  actions,
  onBack,
  close = "Close",
  closeClassName,
  className = "border-b border-border pt-2 pb-3",
}: {
  title: string;
  subtitle?: ReactNode;
  actions?: ReactNode;
  /** A page inside the drawer: a back chevron on the left and Done on the right, in place of the close button. */
  onBack?: () => void;
  close?: string;
  closeClassName?: string;
  className?: string;
}) {
  return (
    <div
      className={cn(
        "flex shrink-0 items-center gap-3 px-[var(--phone-gutter)]",
        className,
      )}
    >
      {onBack ? (
        <RoundButton label="Back" onClick={onBack} className={closeClassName}>
          <ChevronLeft strokeWidth={1.5} />
        </RoundButton>
      ) : (
        <DrawerClose
          render={
            <RoundButton label={close} className={closeClassName}>
              <X strokeWidth={1.5} />
            </RoundButton>
          }
        />
      )}
      <div className="min-w-0 flex-1">
        <DrawerTitle className="truncate text-[length:var(--phone-title)] leading-tight">
          {title}
        </DrawerTitle>
        <DrawerDescription
          className={cn(
            "truncate text-[length:var(--phone-small)] leading-tight",
            !subtitle && "sr-only",
          )}
        >
          {subtitle || title}
        </DrawerDescription>
      </div>
      {actions}
      {onBack ? (
        <DrawerClose className="h-10 shrink-0 rounded-full px-3 text-[length:var(--phone-ui)] font-semibold">
          Done
        </DrawerClose>
      ) : null}
    </div>
  );
}

const InDrawer = createContext(false);

export function ResponsiveDialogHeading({ title }: { title: string }) {
  return useContext(InDrawer) ? (
    <DrawerHead title={title} />
  ) : (
    <DialogTitle>{title}</DialogTitle>
  );
}

export function ResponsiveDialog(
  props: Pick<
    ComponentProps<typeof Drawer>,
    "open" | "children" | "onOpenChange"
  >,
) {
  const drawer = useDrawers();
  return (
    <InDrawer.Provider value={drawer}>
      {drawer ? <Drawer {...props} /> : <Dialog {...props} />}
    </InDrawer.Provider>
  );
}

/** A ResponsiveDialog's title, description and close button follow its root, never a media query of their own: on a resize
 * across the phone width each component hears the change at its own time, and a drawer part over a dialog root throws. */
export function ResponsiveDialogTitle(
  props: ComponentProps<typeof DialogTitle>,
) {
  return useContext(InDrawer) ? (
    <DrawerTitle {...props} />
  ) : (
    <DialogTitle {...props} />
  );
}

export function ResponsiveDialogDescription(
  props: ComponentProps<typeof DialogDescription>,
) {
  return useContext(InDrawer) ? (
    <DrawerDescription {...props} />
  ) : (
    <DialogDescription {...props} />
  );
}

export function ResponsiveDialogClose(
  props: ComponentProps<typeof DialogClose>,
) {
  return useContext(InDrawer) ? (
    <DrawerClose {...props} />
  ) : (
    <DialogClose {...props} />
  );
}

export function ResponsiveDialogContent({
  className,
  drawerClassName,
  initialFocus,
  finalFocus,
  children,
  ref,
  ...props
}: ComponentProps<typeof DialogContent> & {
  drawerClassName?: string;
}) {
  return useContext(InDrawer) ? (
    <DrawerContent
      ref={ref}
      initialFocus={initialFocus}
      finalFocus={finalFocus}
      className={FULL_SCREEN}
    >
      <div className={cn("flex min-h-0 flex-1 flex-col", drawerClassName)}>
        {children}
      </div>
    </DrawerContent>
  ) : (
    <DialogContent
      ref={ref}
      initialFocus={initialFocus}
      finalFocus={finalFocus}
      {...props}
      className={className}
    >
      {children}
    </DialogContent>
  );
}

/** Every overlay on a phone or tablet: a full-screen bottom drawer with a round close button, a title and a line under it, as
 * in the side chat. */
export function PhoneOverlay({
  open,
  onClose,
  onClosed,
  title,
  subtitle,
  actions,
  onBack,
  initialFocus,
  returnFocus,
  footer,
  viewer,
  children,
}: {
  open: boolean;
  onClose: () => void;
  /** Once it has finished closing. */
  onClosed?: () => void;
  title: string;
  subtitle?: ReactNode;
  /** Round buttons at the right of the title row. */
  actions?: ReactNode;
  /** A page inside the overlay: back on the left, Done on the right (DrawerHead). */
  onBack?: () => void;
  initialFocus?: () => void;
  /** Where focus goes on close, when what opened the drawer is not its trigger. */
  returnFocus?: () => HTMLElement | null;
  /** Under the content, outside its scroll: a box that stays put while the content scrolls. */
  footer?: ReactNode;
  /** A file or card page: the sheet colour (.fd-viewer). */
  viewer?: boolean;
  children: ReactNode;
}) {
  return (
    <Drawer
      open={open}
      onOpenChange={(o) => !o && onClose()}
      onOpenChangeComplete={(o) => !o && onClosed?.()}
    >
      <DrawerContent
        initialFocus={
          initialFocus
            ? () => {
                initialFocus();
                return document.activeElement instanceof HTMLElement
                  ? document.activeElement
                  : null;
              }
            : "content"
        }
        finalFocus={returnFocus}
        className={cn(FULL_SCREEN, viewer && "fd-viewer")}
      >
        <DrawerHead
          title={title}
          subtitle={subtitle}
          actions={actions}
          onBack={onBack}
        />
        <div className="flex min-h-0 flex-1 flex-col overflow-y-auto overscroll-contain">
          {children}
        </div>
        {footer ? (
          <div className="shrink-0 border-t border-border pt-2">{footer}</div>
        ) : null}
      </DrawerContent>
    </Drawer>
  );
}
