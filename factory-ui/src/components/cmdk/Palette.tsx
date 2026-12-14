import { useNavigate } from "@tanstack/react-router";
import { useCallback, useEffect, useRef, useState } from "react";
import { PhoneOverlay, useDrawers } from "@/components/factory/PhoneOverlay";
import { kxFonts } from "@/lib/kpi/fonts";
import { navFor } from "@/lib/kx-nav";
import { useStaff } from "@/lib/staff";

export default function Palette({
  initial,
  onClose,
}: {
  initial?: string;
  onClose: () => void;
}) {
  const navigate = useNavigate();
  const staff = useStaff();
  const drawer = useDrawers();
  const input = useRef<HTMLInputElement>(null);
  const res = useRef<HTMLDivElement>(null);
  const [raw, setRaw] = useState(initial ?? "");
  const [sel, setSel] = useState(0);
  const query = raw.trim().toLowerCase();
  const pages = navFor(staff?.gateAdmin).filter((page) =>
    `${page.name} ${page.key}`.toLowerCase().includes(query),
  );

  const focusInput = useCallback(() => {
    input.current?.focus();
    input.current?.select();
  }, []);
  useEffect(focusInput, [focusInput]);
  useEffect(() => {
    res.current?.querySelector(".sel")?.scrollIntoView({ block: "nearest" });
  }, [sel]);

  const go = (href: string, newTab: boolean) => {
    if (newTab) window.open(href, "_blank", "noopener");
    else {
      void navigate({ href });
      onClose();
    }
  };
  const onKey = (event: React.KeyboardEvent) => {
    if (event.key === "Escape") {
      event.preventDefault();
      onClose();
    } else if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault();
      const step = event.key === "ArrowDown" ? 1 : -1;
      setSel((current) =>
        Math.max(0, Math.min(pages.length - 1, current + step)),
      );
    } else if (event.key === "Enter" && pages[sel]) {
      event.preventDefault();
      go(pages[sel].href, event.metaKey || event.ctrlKey);
    }
  };

  const panel = (
    <div
      className="box"
      {...(drawer ? {} : { role: "dialog", "aria-label": "Search" })}
    >
      <input
        ref={input}
        placeholder="Find a Factory page"
        autoComplete="off"
        spellCheck={false}
        value={raw}
        onChange={(event) => {
          setRaw(event.target.value);
          setSel(0);
        }}
        onKeyDown={onKey}
      />
      <div className="res" ref={res}>
        {pages.length ? (
          <section>
            <div className="sh">Go to</div>
            {pages.map((page, index) => (
              <a
                key={page.href}
                className={`row${index === sel ? " sel" : ""}`}
                href={page.href}
                onMouseMove={() => index !== sel && setSel(index)}
                onClick={(event) => {
                  if (event.metaKey || event.ctrlKey || event.shiftKey) return;
                  event.preventDefault();
                  go(page.href, false);
                }}
              >
                <span className="tag">Page</span>
                <span className="main">
                  <span className="t">{page.name}</span>
                </span>
              </a>
            ))}
          </section>
        ) : (
          <div className="none">No match for {query}</div>
        )}
      </div>
      <div className="ft">
        <span>
          <kbd>↑↓</kbd> move
        </span>
        <span>
          <kbd>enter</kbd> open
        </span>
        <span>
          <kbd>⌘ enter</kbd> new tab
        </span>
        <span>
          <kbd>esc</kbd> close
        </span>
      </div>
    </div>
  );
  if (drawer)
    return (
      <PhoneOverlay
        open
        onClose={onClose}
        title="Search"
        initialFocus={focusInput}
      >
        <div className={`kx ${kxFonts} flex min-h-0 flex-1 flex-col`}>
          <div className="kx-k kx-k-sheet">{panel}</div>
        </div>
      </PhoneOverlay>
    );
  return (
    // biome-ignore lint/a11y/useKeyWithClickEvents: esc closes from the input
    // biome-ignore lint/a11y/noStaticElementInteractions: backdrop click closes
    <div
      className={`kx kx-k ${kxFonts}`}
      onClick={(event) => event.target === event.currentTarget && onClose()}
    >
      {panel}
    </div>
  );
}
