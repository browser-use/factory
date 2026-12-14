import { useSyncExternalStore } from "react";
import type { ReportStyle } from "./appearance";

/** The look of a card's page: the card sheet's light or dark (templates/artifacts/artifact.css). */
export type PageTheme = "light" | "dark";

/** The Factory's look as a card page takes it: light on paper, dark on dark, and the card sheet's colours and
 * text size from the Factory's own. The frame's root carries `vars` as its style, so the sheet's :root
 * values give way to them. */
export type PageLook = {
  theme: PageTheme;
  /** the person's Report style (Settings › Appearance), which the card sheet keys on as <html data-report> */
  report: ReportStyle;
  vars: Record<string, string>;
};

/** Each card sheet variable and the Factory variable it takes (globals.css, appearance.ts). */
const FROM: Record<string, string> = {
  "--bg": "--fd-viewer",
  "--ink": "--foreground",
  "--muted": "--muted-foreground",
  "--rule": "--border",
  "--soft": "--muted",
  "--accent": "--primary",
  "--alert": "--destructive",
};
// Fonts stay the sheet's: the frame's policy loads fonts only from data: URIs, so a Factory font name would only fall
// back to the system's.

/** The look card pages show now, read from the Factory's root. */
export function readLook(
  root: HTMLElement = document.documentElement,
): PageLook {
  const css = getComputedStyle(root);
  const vars: Record<string, string> = {};
  for (const [to, from] of Object.entries(FROM)) {
    const v = css.getPropertyValue(from).trim();
    if (v) vars[to] = v;
  }
  if (vars["--accent"] && vars["--bg"])
    vars["--accent-soft"] =
      `color-mix(in srgb, ${vars["--accent"]} 16%, ${vars["--bg"]})`;
  // the sheet's sizes are rem, so the root's size carries the Factory's text size to all of them
  const size = Number.parseFloat(css.getPropertyValue("--fd-size"));
  if (Number.isFinite(size) && size > 0 && size !== 1)
    vars["font-size"] = `${Math.round(size * 1000) / 10}%`;
  return {
    theme: root.dataset.theme === "paper" ? "light" : "dark",
    report: root.dataset.report === "artifact" ? "artifact" : "quiet",
    vars,
  };
}

/** The style attribute a look writes on a page's root, quoted for an HTML attribute. */
export function lookStyle(look: PageLook) {
  return Object.entries(look.vars)
    .map(([k, v]) => `${k}:${v}`)
    .join(";")
    .replace(/&/g, "&amp;")
    .replace(/"/g, "&quot;")
    .replace(/</g, "&lt;");
}

let look: PageLook | undefined;
let lookKey = "";
const listeners = new Set<() => void>();
let flips: MutationObserver | undefined;

/** Calls changed whenever the Factory's look changes; returns the way to stop. Exported for the tests. */
export function subscribeLook(changed: () => void) {
  listeners.add(changed);
  if (!flips) {
    // the colour mode, accent, fonts and text size all land on the root (appearance.ts apply), the T key and Match
    // system too
    flips = new MutationObserver(() => {
      const next = readLook();
      const key = JSON.stringify(next);
      if (key === lookKey) return;
      look = next;
      lookKey = key;
      for (const on of listeners) on();
    });
    flips.observe(document.documentElement, {
      attributes: true,
      attributeFilter: [
        "data-theme",
        "class",
        "style",
        "data-accent",
        "data-text-size",
        "data-report",
      ],
    });
  }
  return () => {
    listeners.delete(changed);
    if (listeners.size) return;
    flips?.disconnect();
    flips = undefined;
    look = undefined; // read again on the next subscribe, as nothing watched the root meanwhile
  };
}

/** The look now, the same object until it changes. Exported for the tests. */
export function currentLook(): PageLook {
  if (!look) {
    look = readLook();
    lookKey = JSON.stringify(look);
  }
  return look;
}

const SERVER: PageLook = { theme: "dark", report: "quiet", vars: {} };

/** The Factory's look for card pages, which changes the moment the Factory's does. */
export function usePageLook(): PageLook {
  return useSyncExternalStore(subscribeLook, currentLook, () => SERVER);
}

/** Whether a page has a dark look of its own: the card sheet's `[data-theme=dark]`, or its own prefers-color-scheme
 * rules, in its style sheets (never its text, comments or quoted values). A page without one stays as it was drawn; its colours are
 * never inverted. */
export function hasDarkLook(html: string) {
  const page = html.replace(/<!--[\s\S]*?-->/g, "");
  for (const [, css] of page.matchAll(/<style\b[^>]*>([\s\S]*?)<\/style>/gi)) {
    // comments and quoted property values (content: "…") are not rules
    const rules = css
      .replace(/\/\*[\s\S]*?\*\//g, "")
      .replace(/:\s*(["'])(?:\\.|(?!\1)[^\\])*\1/g, ":");
    // the frame writes exactly dark, so the value matches by case (an i flag aside); media features don't
    if (
      /\[\s*data-theme\s*=\s*(["']?)dark\1\s*(?:[is]\s*)?\]/.test(rules) ||
      /\[\s*data-theme\s*=\s*(["']?)dark\1\s*i\s*\]/i.test(rules) ||
      /prefers-color-scheme\s*:\s*dark\s*\)/i.test(rules)
    )
      return true;
  }
  return false;
}
