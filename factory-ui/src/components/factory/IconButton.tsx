import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

export function IconButton({
  label,
  badged,
  className,
  ...props
}: React.ComponentProps<typeof Button> & { label?: string; badged?: boolean }) {
  return (
    <Button
      variant="ghost"
      size="icon"
      aria-label={label}
      className={cn(
        "size-8 rounded-[var(--fd-radius-sm)] text-muted-foreground hover:text-foreground [&_svg]:size-[var(--fd-icon)]",
        badged && "relative data-open:bg-accent data-open:text-foreground",
        className,
      )}
      {...props}
    />
  );
}
