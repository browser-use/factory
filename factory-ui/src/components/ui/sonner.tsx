import { bindPersistentLayer } from "@ui-sdk/core";
import { Toaster as Sonner, type ToasterProps } from "sonner";

function keepToastsAbovePopups(region: HTMLElement | null) {
  if (!region?.showPopover) return;
  region.setAttribute("data-toast-layer", "");
  region.setAttribute("popover", "manual");
  const unbind = bindPersistentLayer(region);
  region.showPopover();
  return unbind;
}

// Colours come from the card tokens, which already follow the dashboard theme.
const Toaster = (props: ToasterProps) => (
  <Sonner
    ref={keepToastsAbovePopups}
    style={
      {
        "--width": "min(22rem, calc(100vw - 2rem))",
        "--normal-bg": "var(--card)",
        "--normal-text": "var(--card-foreground)",
        "--normal-border": "var(--border)",
        "--border-radius": "var(--radius)",
      } as React.CSSProperties
    }
    {...props}
  />
);

export { Toaster };
