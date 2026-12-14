import { type ReactNode, useEffect, useState } from "react";
import { PageBar } from "@/components/factory/Toolbar";
import { kxFonts } from "@/lib/kpi/fonts";
import { ConfirmHost } from "@/components/factory/ConfirmDialog";
import { openPalette } from "@/components/cmdk/open-palette";
import { ShortcutHelp, type Shortcut } from "@/components/ui/shortcut-help";
import { ignoreKey } from "@/lib/keys";

/** Header, keyboard help and the confirm/toast host shared by Factory pages. */
export function Shell({
  title,
  sub,
  keys = [],
  children,
}: {
  title: string;
  sub?: ReactNode;
  keys?: Shortcut[];
  children: ReactNode;
}) {
  const [help, setHelp] = useState(false);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") return setHelp(false);
      if (e.key === "?" && !ignoreKey(e)) setHelp((h) => !h);
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);
  const tools = (
    <span>
      <button
        type="button"
        className="search"
        aria-label="Find a Factory page"
        onClick={() => openPalette()}
      >
        <span>Find a Factory page</span>
        <kbd>⌘K</kbd>
      </button>
      <button
        type="button"
        className="keys"
        aria-label="Shortcuts"
        onClick={() => setHelp(true)}
      >
        <kbd>?</kbd> shortcuts
      </button>
    </span>
  );
  return (
    <div className={`kx kx-app ${kxFonts}`}>
      <ConfirmHost>
        <div className="wrap">
          <PageBar title={title} sub={sub}>
            {tools}
          </PageBar>
          {children}
        </div>
        {help ? (
          <ShortcutHelp
            groups={[
              ...keys,
              [
                "Page",
                [
                  ["⌘K /", "find a Factory page"],
                  ["u", "back to the Front desk"],
                  ["?", "this help"],
                  ["esc", "close"],
                ],
              ],
            ]}
            onClose={() => setHelp(false)}
          />
        ) : null}
      </ConfirmHost>
    </div>
  );
}
