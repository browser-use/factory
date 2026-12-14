import type { ReactNode } from "react";
import { Kbd, KbdGroup } from "@/components/ui/kbd";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";

/** The wrapper keeps the tooltip's data-open off the control and supports hovering disabled buttons. */
export function ShortcutTip({
  label,
  keys,
  className,
  open,
  onOpenChange,
  children,
}: {
  label: string;
  keys: string[];
  className?: string;
  /** For a control that must close its tip itself; left out, the tip follows hover and focus alone. */
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  children: ReactNode;
}) {
  return (
    <Tooltip delay={300} open={open} onOpenChange={onOpenChange}>
      <TooltipTrigger render={<span className={className} />}>
        {children}
      </TooltipTrigger>
      <TooltipContent className="flex items-center gap-2">
        {label}
        <KbdGroup>
          {keys.map((k) => (
            <Kbd key={k}>{k}</Kbd>
          ))}
        </KbdGroup>
      </TooltipContent>
    </Tooltip>
  );
}
