// Settings › Appearance: the colour mode, accent, fonts, text size, the agent and the Front desk layout, in one page
// with a live preview of the desk at the top (task factory-appearance).
import { useEffect, useId, useRef } from "react";
import { Button } from "@/components/ui/button";
import {
  ACCENTS,
  adoptAppearance,
  agentFromAccount,
  followSystem,
  keepAgent,
  LOOK_OPTION,
  setPersist,
  useAppearance,
  type Accent,
  type Appearance,
  CHAT_FONTS,
  CODE_FONTS,
  DEFAULT_APPEARANCE,
  type Mode,
  setAppearance,
  TEXT_SIZES,
  type TextSize,
  REPORT_STYLES,
  type ReportStyle,
  UI_FONTS,
} from "@/lib/appearance";
import {
  AGENT_OPTION,
  DEFAULT_LAYOUT,
  stringOption,
  withOption,
} from "@/lib/front-desk-layout";
import { useStaff } from "@/lib/staff";
import {
  useFrontDeskLayoutState,
  useSaveFrontDeskLayout,
} from "@/lib/use-front-desk-layout";
import { cn } from "@/lib/utils";
import {
  AGENTS,
  AgentFace,
  type AgentKind,
  DEFAULT_AGENT,
  isAgentKind,
  useAgent,
} from "./Agent";
import { useCurrentDesk } from "./DeskSelector";
import { usePageZoom } from "./usePageZoom";
import { PopUpSelect } from "./settings/SettingsList";

/** The desk in miniature, drawn with the page's own tokens, so every choice shows here as it will on the page. */
export function AppearancePreview({ agent }: { agent: AgentKind }) {
  return (
    <div
      aria-hidden
      className="flex h-[200px] overflow-hidden rounded-[var(--fd-radius-md)] border border-border bg-background text-foreground"
    >
      <div className="flex w-[34%] shrink-0 flex-col gap-1 border-r border-border bg-card p-2.5">
        <div className="mb-1 text-[length:var(--fd-text-xs)] text-muted-foreground">
          Tasks
        </div>
        {[
          ["Export button", "Needs you", true],
          ["Color picker", "Building", false],
          ["Gallery search", "On staging", false],
        ].map(([title, line, needs]) => (
          <div
            key={title as string}
            className={cn(
              "rounded-[var(--fd-radius-sm)] px-2 py-1.5",
              needs && "bg-muted",
            )}
          >
            <div className="truncate text-[length:var(--fd-text-sm)]">
              {title}
            </div>
            <div
              className={cn(
                "truncate text-[length:var(--fd-text-xs)]",
                needs ? "text-primary" : "text-muted-foreground",
              )}
            >
              {line}
            </div>
          </div>
        ))}
      </div>
      <div className="flex min-w-0 flex-1 flex-col gap-2 p-3">
        <div className="flex items-center gap-2 text-[length:var(--fd-text-xs)] text-muted-foreground">
          <AgentFace kind={agent} size={20} still decorative />
          <span className="font-medium text-foreground">
            {AGENTS[agent].name}
          </span>
          <span>2 min</span>
        </div>
        <div className="fd-md text-[length:var(--fd-text-base)] leading-snug">
          <p>
            Both are running. <strong>The export layout stays the same</strong>
            until you approve the preview.
          </p>
        </div>
        <div className="flex items-center gap-2 rounded-[var(--fd-radius-sm)] border border-border bg-card px-2.5 py-1.5">
          <span className="min-w-0 flex-1 truncate text-[length:var(--fd-text-sm)]">
            Pick a layout for the export button
          </span>
          <span className="rounded-[var(--fd-radius-sm)] bg-primary px-2 py-0.5 text-[length:var(--fd-text-xs)] text-primary-foreground">
            Approve
          </span>
        </div>
        <div className="mt-auto rounded-full border border-border bg-card px-3 py-1.5 text-[length:var(--fd-text-sm)] text-muted-foreground">
          Ask {AGENTS[agent].name} anything
        </div>
      </div>
    </div>
  );
}

/** One colour mode as a small picture of the desk in that mode. */
const MODE_COLORS = {
  paper: { bg: "#f6f2eb", side: "#e7e0d4", line: "#d6ccbc", ink: "#2a241f" },
  dark: { bg: "#1b1917", side: "#131210", line: "#2d2a27", ink: "#ebe6df" },
};
function ModeThumb({ mode }: { mode: "paper" | "dark" }) {
  const c = MODE_COLORS[mode];
  return (
    <span className="flex h-full w-full" style={{ background: c.bg }}>
      <span
        className="w-[32%] border-r p-1.5"
        style={{ background: c.side, borderColor: c.line }}
      >
        <span
          className="block h-1 w-4/5 rounded-full opacity-60"
          style={{ background: c.ink }}
        />
        <span
          className="mt-1.5 block h-1 w-3/5 rounded-full opacity-30"
          style={{ background: c.ink }}
        />
        <span
          className="mt-1.5 block h-1 w-2/3 rounded-full opacity-30"
          style={{ background: c.ink }}
        />
      </span>
      <span className="flex flex-1 flex-col gap-1.5 p-1.5">
        <span
          className="block h-1 w-5/6 rounded-full opacity-60"
          style={{ background: c.ink }}
        />
        <span
          className="block h-1 w-2/3 rounded-full opacity-30"
          style={{ background: c.ink }}
        />
        <span className="mt-auto block h-1.5 w-1/3 self-end rounded-full bg-primary" />
      </span>
    </span>
  );
}

export function ModePicker({ value }: { value: Mode }) {
  const name = useId();
  const modes: [Mode, string][] = [
    ["paper", "Paper"],
    ["dark", "Dark"],
    ["system", "Match system"],
  ];
  return (
    <fieldset className="flex gap-3">
      <legend className="sr-only">Colour mode</legend>
      {modes.map(([m, label]) => (
        <label
          key={m}
          className="flex cursor-pointer flex-col items-center gap-1.5"
        >
          <input
            type="radio"
            name={name}
            className="peer sr-only"
            checked={value === m}
            onChange={() => setAppearance({ mode: m })}
          />
          <span className="flex h-[56px] w-[84px] overflow-hidden rounded-[var(--fd-radius-sm)] border border-border transition-transform duration-150 ease-strong-out active:scale-[0.97] peer-checked:border-transparent peer-checked:ring-[1.5px] peer-checked:ring-primary peer-focus-visible:outline-2 peer-focus-visible:outline-ring">
            {m === "system" ? (
              <span className="relative block h-full w-full">
                <span className="absolute inset-0">
                  <ModeThumb mode="paper" />
                </span>
                <span className="absolute inset-0 [clip-path:polygon(100%_0,100%_100%,0_100%)]">
                  <ModeThumb mode="dark" />
                </span>
              </span>
            ) : (
              <ModeThumb mode={m} />
            )}
          </span>
          <span className="text-[length:var(--fd-text-xs)] text-muted-foreground peer-checked:text-foreground">
            {label}
          </span>
        </label>
      ))}
    </fieldset>
  );
}

export function AccentPicker({ value }: { value: Accent }) {
  const name = useId();
  return (
    <fieldset className="flex items-center gap-2">
      <legend className="sr-only">Accent</legend>
      {(Object.keys(ACCENTS) as Accent[]).map((a) => (
        <label key={a} title={ACCENTS[a].name} className="cursor-pointer">
          <input
            type="radio"
            name={name}
            className="peer sr-only"
            aria-label={ACCENTS[a].name}
            checked={value === a}
            onChange={() => setAppearance({ accent: a })}
          />
          <span
            className="block size-6 rounded-full bg-[var(--sw-d)] transition-transform duration-150 ease-strong-out active:scale-[0.94] ring-offset-2 ring-offset-card peer-checked:ring-[1.5px] peer-checked:ring-foreground peer-focus-visible:outline-2 peer-focus-visible:outline-ring [html[data-theme=paper]_&]:bg-[var(--sw-p)]"
            style={
              {
                "--sw-d": ACCENTS[a].dark,
                "--sw-p": ACCENTS[a].paper,
              } as React.CSSProperties
            }
          />
        </label>
      ))}
    </fieldset>
  );
}

/** A choice of a few as a pop-up, the chosen one (and each option, where the browser draws them) in what it picks: a font
 * in that font, a size at that size. */
export function Choice<K extends string>({
  label,
  value,
  options,
  onPick,
  style,
}: {
  label: string;
  value: K;
  options: Record<K, { name: string }>;
  onPick: (k: K) => void;
  style?: (k: K) => React.CSSProperties | undefined;
}) {
  return (
    <PopUpSelect
      label={label}
      value={value}
      options={(Object.keys(options) as K[]).map(
        (k) => [k, options[k].name] as const,
      )}
      onPick={onPick}
      style={style}
      className="w-48 max-md:w-40"
    />
  );
}

export const sizeStyle = (k: TextSize) => ({
  fontSize: `${Math.round(14 * TEXT_SIZES[k].factor)}px`,
});
export const uiFontStyle = (k: keyof typeof UI_FONTS) => ({
  fontFamily: UI_FONTS[k].stack,
});
export const chatFontStyle = (k: keyof typeof CHAT_FONTS) => ({
  fontFamily: CHAT_FONTS[k].stack,
});
export const codeFontStyle = (k: keyof typeof CODE_FONTS) => ({
  fontFamily: CODE_FONTS[k].stack,
});

export const isDefault = (a: Appearance) =>
  (Object.keys(DEFAULT_APPEARANCE) as (keyof Appearance)[]).every(
    (k) => a[k] === DEFAULT_APPEARANCE[k],
  );

/** Keeps the look in the account: shows the account's once the layout is read, and saves each pick to it (an option of
 * the chat panel, like pageZoom), so it follows the person to every computer. Renders nothing. */
export function AppearanceSync() {
  const { saved, pending, failed } = useFrontDeskLayoutState();
  const login = useCurrentDesk().data?.viewer.login;
  const email = useStaff()?.email;
  const fallback = DEFAULT_LAYOUT;
  const { save } = useSaveFrontDeskLayout(fallback);
  const ready = !pending && !failed && login !== undefined;
  const layout = saved ?? fallback;
  const look = ready ? stringOption(layout, "chat", LOOK_OPTION) : undefined;
  const savedAgent = ready
    ? stringOption(layout, "chat", AGENT_OPTION)
    : undefined;
  const [, setAgent] = useAgent(email);
  const keep = useRef(save);
  keep.current = save;
  useEffect(() => {
    if (ready) adoptAppearance(look);
  }, [ready, look]);
  // the account's agent replaces this browser's copy; a person who never picked keeps this browser's
  const adoptAgent = useRef(setAgent);
  adoptAgent.current = setAgent;
  useEffect(() => {
    if (savedAgent && isAgentKind(savedAgent) && agentFromAccount())
      adoptAgent.current(savedAgent);
  }, [savedAgent]);
  useEffect(followSystem, []);
  useEffect(() => {
    if (!ready) return;
    setPersist((option, value) =>
      keep.current((current) => withOption(current, "chat", option, value)),
    );
    return () => setPersist(undefined);
  }, [ready]);
  return null;
}

/** The person's agent and a pick that keeps it in this browser and in the account. */
export function useAccountAgent(email: string | undefined) {
  const [agent, setAgent] = useAgent(email);
  const pick = (kind: AgentKind) => {
    setAgent(kind);
    keepAgent(kind);
  };
  return [agent, pick] as const;
}

/** The zoom card and file pages open at, set by zooming a page; Reset puts it back to the fit. */
export function PageZoomControl() {
  const [level, keep, ready] = usePageZoom();
  return (
    <span className="flex items-center gap-2">
      <span className="text-[length:var(--fd-text-sm)] text-muted-foreground tabular-nums">
        {Math.round(level * 100)}%
      </span>
      <Button
        type="button"
        variant="outline"
        size="sm"
        disabled={!ready || level === 1}
        onClick={() => keep(1)}
      >
        Reset
      </Button>
    </span>
  );
}

/** Puts every Appearance choice back to its default: today's look, Front desk's Heirloom, the page fit.
 * Only once the account is read (usePageZoom's ready), so its agent or zoom, read later, can't come back over it. */
export function useResetAppearance(email: string | undefined) {
  const [agent, pickAgent] = useAccountAgent(email);
  const look = useAppearance();
  const [zoom, keepZoom, ready] = usePageZoom();
  const changed =
    ready && (!isDefault(look) || agent !== DEFAULT_AGENT || zoom !== 1);
  const reset = () => {
    setAppearance(DEFAULT_APPEARANCE);
    pickAgent(DEFAULT_AGENT);
    keepZoom(1);
  };
  return { changed, reset };
}

const SANS = '"Geist", ui-sans-serif, system-ui, sans-serif';
const SERIF = '"Source Serif 4", Georgia, "Times New Roman", serif';
const BARS = [0.35, 0.9, 0.55, 0.5, 0.3, 0.32, 1, 0.45];

/** A report page in miniature, in one style: its headline in that style's type and a small bar chart. */
function ReportThumb({ style }: { style: ReportStyle }) {
  const quiet = style === "quiet";
  return (
    <span className="flex h-full w-full flex-col gap-1 bg-card p-2 text-left text-foreground">
      <span className="block h-1 w-2/5 rounded-full bg-muted-foreground opacity-50" />
      <span
        className="block text-[12px] leading-[1.05]"
        style={
          quiet
            ? { fontFamily: SANS, fontWeight: 500, letterSpacing: "-0.03em" }
            : { fontFamily: SERIF, fontWeight: 600 }
        }
      >
        {quiet ? "320 postcards" : "The shop printed 320 postcards"}
      </span>
      <span className="mt-auto flex h-4 items-end gap-[2px]">
        {BARS.map((h, i) => (
          <span
            // biome-ignore lint/suspicious/noArrayIndexKey: a fixed drawing
            key={i}
            className={cn("block flex-1", !quiet && "rounded-t-[1px]")}
            style={{
              height: `${h * 100}%`,
              background: quiet
                ? i === 6
                  ? "#F97316"
                  : "var(--muted-foreground)"
                : "var(--primary)",
              opacity: quiet ? (i === 6 ? 1 : 0.55) : 0.85,
            }}
          />
        ))}
      </span>
    </span>
  );
}

/** The report style as two report thumbnails, like Colour mode above it. */
export function ReportStylePicker({ value }: { value: ReportStyle }) {
  const name = useId();
  return (
    <fieldset className="flex gap-3">
      <legend className="sr-only">Report style</legend>
      {(Object.keys(REPORT_STYLES) as ReportStyle[]).map((r) => (
        <label
          key={r}
          className="flex cursor-pointer flex-col items-center gap-1.5"
        >
          <input
            type="radio"
            name={name}
            className="peer sr-only"
            checked={value === r}
            onChange={() => setAppearance({ report: r })}
          />
          <span className="flex h-[72px] w-[108px] overflow-hidden rounded-[var(--fd-radius-sm)] border border-border transition-transform duration-150 ease-strong-out active:scale-[0.97] peer-checked:border-transparent peer-checked:ring-[1.5px] peer-checked:ring-primary peer-focus-visible:outline-2 peer-focus-visible:outline-ring">
            <ReportThumb style={r} />
          </span>
          <span className="text-[length:var(--fd-text-xs)] text-muted-foreground peer-checked:text-foreground">
            {REPORT_STYLES[r].name}
          </span>
        </label>
      ))}
    </fieldset>
  );
}
