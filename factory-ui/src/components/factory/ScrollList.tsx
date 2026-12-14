import {
  ScrollArea,
  ScrollAreaContent,
  ScrollAreaScrollbar,
  ScrollAreaThumb,
  ScrollAreaViewport,
} from "@ui-sdk/react/scroll-area";
import type { ReactNode } from "react";
import {
  Drawer,
  DrawerContent,
  DrawerHeader,
  DrawerTitle,
  DrawerTrigger,
} from "@/components/ui/drawer";

// A Stats list (task stats-cleanup): every row one height, in a card of fixed height that scrolls on a computer; a phone
// shows the first rows and opens all of them in a bottom sheet. Which rows show is CSS (.st-scroll), so nothing moves
// once the page is drawn.

/** How many rows a phone shows before "Show all"; .st-scroll hides the rest. */
export const PHONE_ROWS = 5;

export function ScrollList<T>({
  label,
  rows,
  rowKey,
  row,
  rowClass,
}: {
  /** names the list for screen readers and titles the phone's sheet */
  label: string;
  rows: T[];
  rowKey: (r: T) => string;
  row: (r: T) => ReactNode;
  rowClass?: (r: T) => string | undefined;
}) {
  const items = (
    <ul className="st-list">
      {rows.map((r) => (
        <li key={rowKey(r)} className={rowClass?.(r)}>
          {row(r)}
        </li>
      ))}
    </ul>
  );
  return (
    <>
      <ScrollArea type="auto" className="st-scroll">
        <ScrollAreaViewport role="region" aria-label={label}>
          <ScrollAreaContent>{items}</ScrollAreaContent>
        </ScrollAreaViewport>
        <ScrollAreaScrollbar>
          <ScrollAreaThumb />
        </ScrollAreaScrollbar>
      </ScrollArea>
      {rows.length > PHONE_ROWS ? (
        <Drawer>
          <DrawerTrigger className="st-more st-all">
            Show all {rows.length} ›
          </DrawerTrigger>
          <DrawerContent className="bg-card">
            <DrawerHeader>
              <DrawerTitle>{label}</DrawerTitle>
            </DrawerHeader>
            <div className="st-sheet overflow-y-auto overscroll-contain px-4 pb-[max(1rem,env(safe-area-inset-bottom))]">
              {items}
            </div>
          </DrawerContent>
        </Drawer>
      ) : null}
    </>
  );
}
