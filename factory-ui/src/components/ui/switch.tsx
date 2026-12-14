import { Switch as SdkSwitch, SwitchThumb } from "@ui-sdk/react/switch";
import type { ComponentProps } from "react";
import { cn } from "@/lib/utils";

function Switch({
  checked,
  className,
  onKeyDown,
  ...props
}: Omit<ComponentProps<typeof SdkSwitch>, "checked" | "className"> & {
  checked: boolean;
  className?: string;
}) {
  return (
    <SdkSwitch
      checked={checked}
      onKeyDown={(event) => {
        onKeyDown?.(event);
        if (event.key === "Enter" && !event.defaultPrevented) {
          event.preventDefault();
          event.currentTarget.click();
        }
      }}
      className={cn(
        "peer inline-flex h-6 w-10 shrink-0 items-center rounded-full outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50",
        checked ? "bg-foreground" : "bg-muted-foreground/30",
        className,
      )}
      {...props}
    >
      <SwitchThumb
        className={cn(
          "pointer-events-none block size-5 rounded-full bg-background shadow-sm transition-transform",
          checked ? "translate-x-[18px]" : "translate-x-0.5",
        )}
      />
    </SdkSwitch>
  );
}

export { Switch };
