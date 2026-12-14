import { useSyncExternalStore } from "react";
import { AGENT_OPTION } from "./front-desk-layout";

/** A person's look for the Factory: Settings › Appearance (task factory-appearance). Every value has a default that is
 * today's look, so a person who never picks anything sees the page exactly as before. */
export type Mode = "paper" | "dark" | "system";
export type Accent = "ember" | "moss" | "tide" | "iris" | "rose" | "graphite";
export type UiFont = "geist" | "inter" | "system";
export type ChatFont = "same" | "serif";
export type CodeFont = "geist-mono" | "jetbrains" | "system-mono";
export type TextSize = "small" | "default" | "large" | "larger";
export type ReportStyle = "quiet" | "artifact";

export type Appearance = {
  mode: Mode;
  accent: Accent;
  uiFont: UiFont;
  chatFont: ChatFont;
  codeFont: CodeFont;
  textSize: TextSize;
  report: ReportStyle;
};

export const DEFAULT_APPEARANCE: Appearance = {
  mode: "dark",
  accent: "ember",
  uiFont: "geist",
  chatFont: "same",
  codeFont: "geist-mono",
  textSize: "default",
  report: "quiet",
};

/** Each accent's colour on dark and on paper; ember is today's --primary on both. */
export const ACCENTS: Record<
  Accent,
  { name: string; dark: string; paper: string }
> = {
  ember: { name: "Ember", dark: "#e08455", paper: "#b8532b" },
  moss: { name: "Moss", dark: "#93b874", paper: "#4c7532" },
  tide: { name: "Tide", dark: "#6fa9d8", paper: "#2c6797" },
  iris: { name: "Iris", dark: "#a68fe2", paper: "#6a4db5" },
  rose: { name: "Rose", dark: "#e47d96", paper: "#ad3b58" },
  graphite: { name: "Graphite", dark: "#cdc6bc", paper: "#48423c" },
};

export const UI_FONTS: Record<UiFont, { name: string; stack: string }> = {
  geist: {
    name: "Geist",
    stack: '"Geist", "Geist Fallback", ui-sans-serif, system-ui, sans-serif',
  },
  inter: {
    name: "Inter",
    stack: '"Inter", ui-sans-serif, system-ui, sans-serif',
  },
  system: { name: "System", stack: "ui-sans-serif, system-ui, sans-serif" },
};

export const CHAT_FONTS: Record<ChatFont, { name: string; stack?: string }> = {
  same: { name: "Same as interface" },
  serif: { name: "Serif", stack: '"Source Serif 4", ui-serif, Georgia, serif' },
};

export const CODE_FONTS: Record<CodeFont, { name: string; stack: string }> = {
  "geist-mono": {
    name: "Geist Mono",
    stack: '"Geist Mono", "Geist Mono Fallback", ui-monospace, monospace',
  },
  jetbrains: {
    name: "JetBrains Mono",
    stack: '"JetBrains Mono", ui-monospace, monospace',
  },
  "system-mono": {
    name: "System mono",
    stack: "ui-monospace, SFMono-Regular, Menlo, monospace",
  },
};

/** The desktop type scale (row 15: 12, 13, 14, 16, 22) times each size, rounded to whole pixels in CSS. The phone keeps
 * its own sizes. */
export const TEXT_SIZES: Record<TextSize, { name: string; factor: number }> = {
  small: { name: "Small", factor: 0.92 },
  default: { name: "Default", factor: 1 },
  large: { name: "Large", factor: 1.08 },
  larger: { name: "Larger", factor: 1.16 },
};

/** How the reports, results and card pages the factory makes look to this person (task report-style-setting): Quiet,
 * the plain-number look of the profit study, or Artifact, the serif blog post look card pages had before. */
export const REPORT_STYLES: Record<ReportStyle, { name: string }> = {
  quiet: { name: "Quiet" },
  artifact: { name: "Artifact" },
};

const CHOICES: { [K in keyof Appearance]: readonly Appearance[K][] } = {
  mode: ["paper", "dark", "system"],
  accent: Object.keys(ACCENTS) as Accent[],
  uiFont: Object.keys(UI_FONTS) as UiFont[],
  chatFont: Object.keys(CHAT_FONTS) as ChatFont[],
  codeFont: Object.keys(CODE_FONTS) as CodeFont[],
  textSize: Object.keys(TEXT_SIZES) as TextSize[],
  report: Object.keys(REPORT_STYLES) as ReportStyle[],
};
const FIELDS = Object.keys(DEFAULT_APPEARANCE) as (keyof Appearance)[];

/** The account's copy: an option of the chat panel in the person's layout (which every layout keeps), like pageZoom. */
export const LOOK_OPTION = "look";
/** This device's copy, read by the server for the first paint, so a page opens in the person's look with nothing jumping. */
export const LOOK_COOKIE = "kx_look";

/** A look as text, `mode:paper.accent:tide`: the mode always, every other field only when it isn't its default. Only
 * cookie-safe characters, so the cookie carries it as is and the server reads it without decoding. */
export function formatLook(a: Appearance): string {
  return FIELDS.filter((k) => k === "mode" || a[k] !== DEFAULT_APPEARANCE[k])
    .map((k) => `${k}:${a[k]}`)
    .join(".");
}

/** The look a text holds: unknown fields and values (another build's) fall back to their default. Undefined for no text. */
export function parseLook(text: string | undefined): Appearance | undefined {
  if (!text) return undefined;
  const look: Appearance = { ...DEFAULT_APPEARANCE };
  for (const part of text.split(".")) {
    const [k, v] = part.split(":") as [keyof Appearance, string];
    if (FIELDS.includes(k) && (CHOICES[k] as readonly string[]).includes(v))
      (look as Record<keyof Appearance, string>)[k] = v;
  }
  return look;
}

/** Google Fonts families a choice needs beyond Geist, which the root already links. */
const FONT_FAMILIES: Partial<Record<UiFont | ChatFont | CodeFont, string>> = {
  inter: "Inter:wght@400;500;600",
  serif: "Source+Serif+4:opsz,wght@8..60,400;8..60,600",
  jetbrains: "JetBrains+Mono:wght@400;500",
};

/** The style sheets a look needs, by choice: rendered in the server's head and added on the client when picked. */
export function fontLinks(a: Appearance): { key: string; href: string }[] {
  return [a.uiFont, a.chatFont, a.codeFont].flatMap((key) => {
    const family = FONT_FAMILIES[key];
    return family
      ? [
          {
            key,
            href: `https://fonts.googleapis.com/css2?family=${family}&display=swap`,
          },
        ]
      : [];
  });
}

/** What <html> carries for a look besides its theme: data attributes the stylesheet keys on, and the values they read.
 * Every default leaves its attribute off, so the default is today's page exactly. */
export function lookAttributes(a: Appearance): {
  data: Record<
    "data-accent" | "data-chat-font" | "data-text-size" | "data-report",
    string | undefined
  >;
  vars: Record<string, string>;
} {
  const vars: Record<string, string> = {};
  if (a.accent !== "ember") {
    vars["--look-accent-dark"] = ACCENTS[a.accent].dark;
    vars["--look-accent-paper"] = ACCENTS[a.accent].paper;
  }
  if (a.uiFont !== "geist") vars["--font-geist"] = UI_FONTS[a.uiFont].stack;
  const chat = CHAT_FONTS[a.chatFont].stack;
  if (chat) vars["--look-chat-font"] = chat;
  if (a.codeFont !== "geist-mono")
    vars["--font-geist-mono"] = CODE_FONTS[a.codeFont].stack;
  if (a.textSize !== "default")
    vars["--fd-size"] = String(TEXT_SIZES[a.textSize].factor);
  return {
    data: {
      "data-accent": a.accent === "ember" ? undefined : a.accent,
      "data-chat-font": a.chatFont === "same" ? undefined : a.chatFont,
      "data-text-size": a.textSize === "default" ? undefined : a.textSize,
      // read by card pages (card-theme.ts); the Factory's own page doesn't change
      "data-report": a.report === "quiet" ? undefined : a.report,
    },
    vars,
  };
}

/** The theme a mode shows; Match system on the server keeps the theme this device last showed (systemDark undefined). */
export function themeOf(
  mode: Mode,
  systemDark: boolean | undefined,
  last: "paper" | "dark",
): "paper" | "dark" {
  if (mode !== "system") return mode;
  if (systemDark === undefined) return last;
  return systemDark ? "dark" : "paper";
}

// Client state. The page starts with the look the server drew (the cookie), then the account's once the layout is read.
let current: Appearance = DEFAULT_APPEARANCE;
/** Whether the person changed the look on this page, so the account's copy, read later, never undoes it. */
let picked = false;
/** Whether the person picked an agent on this page, so the account's, read later, never undoes it. */
let agentPicked = false;
/** Saves an option of the chat panel to the account; undefined until the layout is read. */
let persist: ((option: string, value: string) => void) | undefined;
/** Picks made before the layout was read, saved the moment it is. */
const unsaved = new Map<string, string>();

function keep(option: string, value: string) {
  if (persist) persist(option, value);
  else unsaved.set(option, value);
}
const listeners = new Set<() => void>();

const THEME_COOKIE = "kx_theme";

function readCookie(name: string) {
  const hit = document.cookie.split("; ").find((c) => c.startsWith(`${name}=`));
  return hit?.slice(name.length + 1);
}

function writeCookie(name: string, value: string) {
  // biome-ignore lint/suspicious/noDocumentCookie: non-sensitive pref cookies; the Cookie Store API is missing in Safari < 18.4
  document.cookie = `${name}=${value}; path=/; max-age=31536000; samesite=lax`;
}

const systemQuery = () => window.matchMedia("(prefers-color-scheme: dark)");

if (typeof document !== "undefined") {
  const theme =
    document.documentElement.dataset.theme === "paper" ? "paper" : "dark";
  current = parseLook(readCookie(LOOK_COOKIE)) ?? {
    ...DEFAULT_APPEARANCE,
    mode: theme,
  };
  systemQuery().addEventListener?.("change", () => {
    if (current.mode === "system") apply(current);
  });
  if (document.readyState === "loading")
    document.addEventListener("DOMContentLoaded", syncThemeColor, {
      once: true,
    });
  else syncThemeColor();
}

function apply(a: Appearance) {
  const html = document.documentElement;
  const theme = themeOf(a.mode, systemQuery().matches, "dark");
  html.dataset.theme = theme;
  html.classList.toggle("dark", theme === "dark");
  const { data, vars } = lookAttributes(a);
  for (const [name, value] of Object.entries(data))
    value === undefined
      ? html.removeAttribute(name)
      : html.setAttribute(name, value);
  for (const name of [
    "--look-accent-dark",
    "--look-accent-paper",
    "--font-geist",
    "--look-chat-font",
    "--font-geist-mono",
    "--fd-size",
  ])
    vars[name] === undefined
      ? html.style.removeProperty(name)
      : html.style.setProperty(name, vars[name]);
  for (const { key, href } of fontLinks(a)) {
    if (document.querySelector(`link[data-font="${key}"]`)) continue;
    const link = document.createElement("link");
    link.rel = "stylesheet";
    link.dataset.font = key;
    link.href = href;
    document.head.append(link);
  }
  writeCookie(THEME_COOKIE, theme);
  writeCookie(LOOK_COOKIE, formatLook(a));
  syncThemeColor();
}

/** The phone's status bar and the browser's toolbar take the page's own background, so the paper theme no longer sits
 * under a dark bar (mobile-native). The server draws the dark one; this follows the theme on load and on every change. */
export function syncThemeColor() {
  if (typeof document === "undefined") return;
  const meta = document.querySelector('meta[name="theme-color"]');
  if (meta && document.body)
    meta.setAttribute(
      "content",
      getComputedStyle(document.body).backgroundColor,
    );
}

function show(a: Appearance) {
  current = a;
  apply(a);
  for (const on of listeners) on();
}

/** A pick on the Appearance page (or the T key): shown at once, kept on this device and in the account. */
export function setAppearance(change: Partial<Appearance>) {
  picked = true;
  show({ ...current, ...change });
  keep(LOOK_OPTION, formatLook(current));
}

/** The account's look, once the layout is read: shown unless the person already picked on this page. An account with
 * no look keeps this device's, as before the Appearance page. */
export function adoptAppearance(saved: string | undefined) {
  const look = parseLook(saved);
  if (!look || picked || formatLook(look) === formatLook(current)) return;
  show(look);
}

/** Where picks are saved to the account (AppearanceSync); undefined while the layout isn't read. */
export function setPersist(
  save: ((option: string, value: string) => void) | undefined,
) {
  persist = save;
  if (!save) return;
  for (const [option, value] of unsaved) save(option, value);
  unsaved.clear();
}

/** An agent pick (Settings › Appearance), kept in the account beside the look. */
export function keepAgent(kind: string) {
  agentPicked = true;
  keep(AGENT_OPTION, kind);
}

/** Whether the account's agent, read after load, may replace this browser's. */
export const agentFromAccount = () => !agentPicked;

/** Match system after a load: the server drew the theme this device last showed, so follow the device if it changed. */
export function followSystem() {
  if (current.mode === "system") apply(current);
}

/** The T key: paper and dark swap, whatever the mode was. */
export function toggleMode() {
  setAppearance({
    mode: document.documentElement.dataset.theme === "paper" ? "dark" : "paper",
  });
}

export function useAppearance(): Appearance {
  return useSyncExternalStore(
    (on) => {
      listeners.add(on);
      return () => listeners.delete(on);
    },
    () => current,
    () => DEFAULT_APPEARANCE,
  );
}
