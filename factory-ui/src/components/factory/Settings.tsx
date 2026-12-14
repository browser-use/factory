// Settings: one dialog with a section list and grouped rows on a computer; on a phone or tablet a full-screen drawer
// whose section list pushes into each section. Opened from the account menu and from the phone's side drawer.
import {
  Bell,
  CaretLeft,
  CaretRight,
  Check,
  Devices,
  Factory,
  Gauge,
  GearSix,
  Keyboard,
  Layout as LayoutIcon,
  MagnifyingGlass,
  Palette,
  UserCircle,
  UsersThree,
} from "@phosphor-icons/react";
import { useId, createRef, type ReactNode, useState } from "react";
import { ConfirmHost } from "@/components/factory/ConfirmDialog";
import {
  pickDesk,
  resolveDesks,
  useFrontDeskDesks,
  usePickedDesk,
} from "@/components/factory/DeskSelector";
import {
  FactorySwitchToggle,
  switchSince,
  useFactorySwitch,
} from "@/components/factory/FactorySwitch";
import { PhoneOverlay, useDrawers } from "@/components/factory/PhoneOverlay";
import { usePushRow } from "@/components/factory/PushNotifications";
import { AddAccount, NAMES } from "@/components/factory/AddAccount";
import { GateSessions } from "@/components/factory/GateSessions";
import { cardRemindersRow } from "@/components/factory/CardReminders";
import { gptLiveVoiceRow } from "@/components/factory/GptLiveVoice";
import { ROUTING_NOTE, useAIUsage } from "@/components/factory/AIUsage";
import {
  SILENCE_CHOICES,
  useSilenceSeconds,
  useSpeechSupported,
} from "@/components/factory/useDictation";
import { useLiveDictationOn } from "@/components/factory/useLiveTap";
import {
  CHAT_CONTEXT_LINE,
  useCatchUpOption,
  useVoiceChatContext,
  useVoiceEngine,
} from "@/components/factory/useVoiceCall";
import {
  VOICE_ENGINES,
  type VoiceEngine,
} from "@/components/factory/voiceCall";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Kbd } from "@/components/ui/kbd";
import { Switch } from "@/components/ui/switch";
import { Tab, Tabs } from "./ViewPicker";
import { AGENTS, AgentFace, type AgentKind } from "./Agent";
import { count } from "@/lib/format";
import { type AccountProvider, deskName } from "@/lib/front-desk";
import {
  type Layout,
  PANEL_IDS,
  PANEL_INFO,
  PANEL_OPTIONS,
  optionIn,
  withOption,
  DEFAULT_LAYOUT,
  type PanelId,
} from "@/lib/front-desk-layout";
import { clearPersisted } from "@/lib/query-persist";
import { signOut, useStaff } from "@/lib/staff";
import {
  setAppearance,
  TEXT_SIZES,
  UI_FONTS,
  CHAT_FONTS,
  CODE_FONTS,
  useAppearance,
} from "@/lib/appearance";
import {
  AccentPicker,
  ReportStylePicker,
  AppearancePreview,
  Choice,
  chatFontStyle,
  codeFontStyle,
  ModePicker,
  PageZoomControl,
  sizeStyle,
  uiFontStyle,
  useAccountAgent,
  useResetAppearance,
} from "./Appearance";
import {
  type LayoutChange,
  useFrontDeskLayoutState,
  useSaveFrontDeskLayout,
} from "@/lib/use-front-desk-layout";
import { useMedia } from "@/lib/use-media";
import { cn } from "@/lib/utils";
import { MyPagePreview } from "./MyPagePreview";
import {
  GROUP_BOX,
  IconTile,
  PopUpSelect,
  SettingsGroup,
  SettingsRow,
} from "./settings/SettingsList";
import { hasPanel, isRequiredPanel, setPanelEnabled } from "./panels/registry";

/** One setting: a title, one grey line, and its control on the right; a row with onSelect is pressable as a whole. */
export type SettingRow = {
  key: string;
  title: string;
  hint?: string;
  control?: ReactNode;
  onSelect?: () => void;
  /** The hint reports the result of the row's action, so screen readers announce it. */
  live?: boolean;
  previewPanel?: PanelId;
  /** Drawn instead of the row above; search still reads its title and hint. */
  body?: ReactNode;
  /** A wide control (several choices): on a phone it goes on its own line under the text. */
  wide?: boolean;
  /** The current value, shown on the right before a drill-in's caret. */
  value?: string;
  /** An action row: its name is the action (Sign out), with no caret. */
  tone?: "action" | "destructive";
};
/** A titled group of rows. Its footer explains the group, so its rows drop their own lines, unless `lines` says the
 * rows' second lines are data (a status, an account) that the footer doesn't repeat. */
type Group = {
  title?: string;
  footer?: string;
  lines?: boolean;
  rows: SettingRow[];
};
type Section = {
  id: string;
  title: string;
  icon: typeof GearSix;
  side: "Personal" | "Factory";
  groups: Group[];
  /** A red dot beside the section's name: something there needs a sign-in. */
  alert?: boolean;
  /** Shown instead of rows when the section has none, e.g. the sign-ins before their first check. */
  empty?: string;
  /** One grey line under the section's title, e.g. when the sign-ins were last checked. */
  /** A page inside another section, opened from one of its rows: not in the section list, with a way back to it. */
  parent?: string;
  /** Shown instead of rows, e.g. the steps of adding an account. */
  body?: ReactNode;
  /** Shown above the rows, e.g. the Claude and Codex pool cards. */
  top?: ReactNode;
  /** A short line where a parent page links here, e.g. Appearance's "5 panels" for the Front desk layout. */
  summary?: string;
  /** The top stays in view while the rows scroll, e.g. the Appearance preview. */
  stickyTop?: boolean;
};

/** Each section's tile colour, as System Settings shows them; the same in paper and dark. */
const HUES: Record<string, string> = {
  appearance: "#5e5ce6",
  general: "#8e8e93",
  notifications: "#ff3b30",
  shortcuts: "#8e8e93",
  account: "#0a84ff",
  factory: "#ff9500",
  sessions: "#30b0c7",
  accounts: "#af52de",
  desks: "#ff2d55",
};

function myPageGroups(
  layout: Layout,
  save: (change: LayoutChange) => void,
  disabled: boolean,
): Group[] {
  const onPage: Group = { title: "On your page", rows: [] };
  const addPanel: Group = { title: "Add a panel", rows: [] };
  for (const id of PANEL_IDS) {
    const info = PANEL_INFO[id];
    const enabled = hasPanel(layout, id);
    const control = createRef<HTMLButtonElement>();
    const change = () => {
      if (disabled || isRequiredPanel(id)) return;
      const button = control.current;
      const list = button?.closest("[data-my-page-list]");
      if (button && list && button === document.activeElement) {
        const preventScroll = !button.matches(":focus-visible");
        requestAnimationFrame(() =>
          list
            .querySelector<HTMLButtonElement>(
              `[data-preview-row="${id}"] button`,
            )
            ?.focus({ preventScroll }),
        );
      }
      save((current) =>
        setPanelEnabled(withRequiredPanels(current), id, !enabled),
      );
    };
    const group = enabled ? onPage : addPanel;
    const options = enabled
      ? PANEL_OPTIONS.filter((option) => option.panel === id).map(
          (option): SettingRow => {
            const on = optionIn(layout, option.panel, option.key);
            return {
              key: `${id}:${option.key}`,
              title: option.title,
              hint: option.hint,
              previewPanel: id,
              control: (
                <Switch
                  aria-label={option.title}
                  checked={on}
                  disabled={disabled}
                  onCheckedChange={(checked) =>
                    save((current) =>
                      withOption(
                        withRequiredPanels(current),
                        id,
                        option.key,
                        checked,
                      ),
                    )
                  }
                />
              ),
            };
          },
        )
      : [];
    group.rows.push({
      key: id,
      ...info,
      previewPanel: id,
      control: enabled ? (
        <Switch
          ref={control}
          aria-label={info.title}
          checked
          disabled={disabled || isRequiredPanel(id)}
          onCheckedChange={change}
        />
      ) : (
        <Button
          ref={control}
          type="button"
          variant="outline"
          size="sm"
          aria-label={`Add ${info.title}`}
          disabled={disabled}
          onClick={change}
        >
          Add
        </Button>
      ),
    });
    group.rows.push(...options);
  }
  return [onPage, addPanel].filter((group) => group.rows.length);
}

const SHORTCUTS: [string, string[]][] = [
  ["Search", ["⌘", "K"]],
  ["Front desk chat beside the page", ["⌥", "S"]],
  ["Notifications", ["⌥", "N"]],
  ["Approvals", ["⌥", "A"]],
  ["Right panel's tabs", ["⌥", "1", "–", "9"]],
  ["Show or hide the sidebar", ["⌘", "B"]],
  ["Show or hide the right panel", ["⌘", "\\"]],
  ["Back · forward", ["⌘", "[", "]"]],
  ["Switch theme", ["T"]],
];
const CHAT_SHORTCUTS: [string, string[]][] = [
  ["Pick an ask's choice", ["1", "–", "9"]],
  ["Approve a card, or take its recommendation", ["⌘", "↵"]],
  ["Pick a card's choice", ["⌥", "⇧", "1", "–", "9"]],
  ["Jump to the newest message", ["⌘", "↓"]],
  ["New side chat", ["⌥", "⌘", "S"]],
  ["Copy the task's link", ["⌥", "⌘", "L"]],
  ["Open the task in a new tab", ["⌥", "⌘", "O"]],
];
const keyRow = ([title, keys]: [string, string[]]): SettingRow => ({
  key: title,
  title,
  control: (
    <span className="flex shrink-0 gap-1">
      {keys.map((k) => (
        <Kbd
          key={k}
          className="h-6 min-w-6 rounded-md text-[length:var(--fd-text-sm)]"
        >
          {k}
        </Kbd>
      ))}
    </span>
  ),
});

function useSections(
  touch: boolean,
  open: (id: string) => void,
  phone: boolean,
  onPickDesk?: () => void,
): Section[] {
  const look = useAppearance();
  const push = usePushRow();
  const speech = useSpeechSupported();
  const [silence, setSilence] = useSilenceSeconds();
  // live dictation comes with the person's layout; it has nothing to set here
  const liveOn = useLiveDictationOn();
  // which provider voice calls use (task voice-desk): both work the same way, they differ in sound and price
  // the tabs wait for the saved layout, so a pick never saves over a layout not yet read
  const [voiceEngine, setVoiceEngine, voiceReady] = useVoiceEngine();
  const voiceRow: SettingRow = {
    key: "voice-engine",
    title: "Voice engine",
    hint: VOICE_ENGINES[voiceEngine].line,
    control: (
      <Tabs
        type="single"
        value={voiceEngine}
        onValueChange={(v) => v && setVoiceEngine(v as VoiceEngine)}
        aria-label="Voice engine"
        disabled={!voiceReady}
        className="max-md:flex-wrap"
      >
        {(Object.keys(VOICE_ENGINES) as VoiceEngine[]).map((k) => (
          <Tab key={k} value={k}>
            {VOICE_ENGINES[k].name}
          </Tab>
        ))}
      </Tabs>
    ),
  };
  // what a call starts with (task voice-seed-context): the recent chat when on, else the earlier calls' turns alone
  const [chatContext, setChatContext, chatContextReady] = useVoiceChatContext();
  const chatContextRow: SettingRow = {
    key: "voice-chat-context",
    title: "Use recent chat as context",
    hint: CHAT_CONTEXT_LINE,
    control: (
      <Switch
        aria-label="Use recent chat as context"
        checked={chatContext}
        disabled={!chatContextReady}
        onCheckedChange={setChatContext}
      />
    ),
  };
  const [catchUp, setCatchUp, catchUpReady] = useCatchUpOption();
  const catchUpRow: SettingRow = {
    key: "catch-up",
    title: "Catch me up when I open Front desk",
    control: (
      <Switch
        aria-label="Catch me up when I open Front desk"
        checked={catchUp}
        disabled={!catchUpReady}
        onCheckedChange={setCatchUp}
      />
    ),
  };
  const staff = useStaff();
  const admin = staff?.gateAdmin === true;
  const email = staff?.email;
  const [agent, setAgent] = useAccountAgent(email);
  const resetLook = useResetAppearance(email);
  // the drawer (phone or tablet) picks the look from tabs in the row; the dialog on a computer from a large choice
  // for each look
  const agentRow: SettingRow = {
    key: "agent",
    title: "Look",
    wide: true,
    hint: `${AGENTS[agent].line}; only the look and name change`,
    control: (
      <Tabs
        type="single"
        value={agent}
        onValueChange={(v) => v && setAgent(v as AgentKind)}
        aria-label="Your agent"
        className="max-md:flex-wrap"
      >
        {(Object.keys(AGENTS) as AgentKind[]).map((k) => (
          <Tab key={k} value={k}>
            <AgentFace kind={k} size={20} still decorative />
            {AGENTS[k].look}
          </Tab>
        ))}
      </Tabs>
    ),
  };
  const desks = useFrontDeskDesks().data;
  const myPage = useMyPageSection(phone);
  const picked = usePickedDesk();
  // usage is the user’s only: nobody else asks for it
  // Sign in again on a row opens that provider's Add page: signing in with the same account puts it back in its place
  const usage = useAIUsage(admin, (provider) => open(`add-${provider}`));
  const factory = useFactorySwitch();
  const { desk, ordered } = desks
    ? resolveDesks(desks.viewer, desks.desks, picked)
    : { desk: undefined, ordered: [] };
  const own = ordered[0];

  // adding an account changes what every session runs on: the user’s alone, as the service and the dashboard check
  const addRow = (provider: AccountProvider): SettingRow => ({
    key: `add-${provider}`,
    title: `${NAMES[provider]} account`,
    hint:
      provider === "codex"
        ? "Sign in with a code"
        : "Sign in, then paste a code",
    onSelect: () => open(`add-${provider}`),
  });
  const addRows = [addRow("claude"), addRow("codex"), addRow("google")];
  const addPage = (provider: AccountProvider): Section => ({
    id: `add-${provider}`,
    title: `Add a ${NAMES[provider]} account`,
    icon: Gauge,
    side: "Factory",
    parent: "accounts",
    groups: [],
    body: <AddAccount key={provider} provider={provider} />,
  });
  const appearance: Section = {
    id: "appearance",
    title: "Appearance",
    icon: Palette,
    side: "Personal",
    top: <AppearancePreview agent={agent} />,
    stickyTop: true,
    groups: [
      {
        title: "Colour",
        footer: touch
          ? "Paper, dark, or follow this device. The accent colours buttons, links and what needs you."
          : "Paper, dark, or follow this device; press T anywhere to switch. The accent colours buttons, links and what needs you.",
        rows: [
          {
            key: "mode",
            title: "Colour mode",
            hint: touch
              ? "Paper, dark, or follow this device"
              : "Paper, dark, or follow this device; T switches",
            wide: true,
            control: <ModePicker value={look.mode} />,
          },
          {
            key: "accent",
            title: "Accent",
            hint: "Buttons, links and what needs you",
            wide: true,
            control: <AccentPicker value={look.accent} />,
          },
        ],
      },
      {
        title: "Text",
        footer: phone
          ? "Interface: menus, lists and buttons. Chat: replies and card text. Code: commands and IDs."
          : "Interface: menus, lists and buttons. Chat: replies and card text. Code: commands and IDs. Text size scales every size on a computer.",
        rows: [
          {
            key: "ui-font",
            title: "Interface font",
            hint: "Menus, lists and buttons",
            wide: true,
            control: (
              <Choice
                label="Interface font"
                value={look.uiFont}
                options={UI_FONTS}
                onPick={(uiFont) => setAppearance({ uiFont })}
                style={uiFontStyle}
              />
            ),
          },
          {
            key: "chat-font",
            title: "Chat font",
            hint: "Replies and card text",
            wide: true,
            control: (
              <Choice
                label="Chat font"
                value={look.chatFont}
                options={CHAT_FONTS}
                onPick={(chatFont) => setAppearance({ chatFont })}
                style={chatFontStyle}
              />
            ),
          },
          {
            key: "code-font",
            title: "Code font",
            hint: "Code, commands and IDs",
            wide: true,
            control: (
              <Choice
                label="Code font"
                value={look.codeFont}
                options={CODE_FONTS}
                onPick={(codeFont) => setAppearance({ codeFont })}
                style={codeFontStyle}
              />
            ),
          },
          ...(phone
            ? []
            : [
                {
                  key: "text-size",
                  title: "Text size",
                  hint: "Every size on the page, on a computer",
                  wide: true,
                  control: (
                    <Choice
                      label="Text size"
                      value={look.textSize}
                      options={TEXT_SIZES}
                      onPick={(textSize) => setAppearance({ textSize })}
                      style={sizeStyle}
                    />
                  ),
                },
              ]),
        ],
      },
      {
        title: "Reports",
        footer:
          "Every report, result and card page made for you uses this style.",
        rows: [
          {
            key: "report-style",
            title: "Report style",
            hint: "Every report, result and card page made for you",
            wide: true,
            control: <ReportStylePicker value={look.report} />,
          },
        ],
      },
      {
        title: "Your agent",
        // on a phone the tabs show no line of their own, so the note names the picked look
        footer: phone
          ? `${AGENTS[agent].line}. Only the look and name change.`
          : "Only the look and name change.",
        rows: [
          phone
            ? agentRow
            : {
                ...agentRow,
                body: <AgentChoices agent={agent} onPick={setAgent} />,
              },
        ],
      },
      {
        title: "Front desk",
        footer:
          "Layout holds the panels and their options, such as Cards in Approvals. Zoom is set by zooming a card page.",
        rows: [
          {
            key: "layout",
            title: "Layout",
            hint: "Panels and their options, such as Cards in Approvals",
            value: myPage.summary ?? "",
            onSelect: () => open("my-page"),
          },
          {
            key: "page-zoom",
            title: "Card page zoom",
            hint: "Set by zooming a card page",
            control: <PageZoomControl />,
          },
        ],
      },
      {
        footer:
          "Every look choice here goes back to how it started; the layout has its own reset.",
        rows: [
          {
            key: "reset",
            title: "Reset to default",
            hint: "Every look choice here back to how it started; the layout has its own reset",
            control: (
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={!resetLook.changed}
                onClick={resetLook.reset}
              >
                Reset
              </Button>
            ),
          },
        ],
      },
    ],
  };
  return [
    appearance,
    { ...myPage, parent: "appearance", title: "Front desk layout" },
    {
      id: "general",
      title: "General",
      icon: GearSix,
      side: "Personal",
      groups: [
        {
          title: "Voice",
          footer: `${VOICE_ENGINES[voiceEngine].line}. Both work the same way; they differ in sound and price. Each call remembers your earlier calls.`,
          // the voice list is OpenAI's, so it shows only with GPT-Live
          rows:
            voiceEngine === "gpt-live"
              ? [voiceRow, gptLiveVoiceRow]
              : [voiceRow],
        },
        // no note of its own, so the disclosure shows under the switch
        { rows: [chatContextRow, catchUpRow] },
        {
          title: "Dictation",
          footer:
            "How long the mic waits after your last word before it sends.",
          rows: [
            // only where the chat bar shows the phone's own mic
            ...(touch && speech && !liveOn
              ? [
                  {
                    key: "silence",
                    title: "Mic sends after silence",
                    hint: "How long the mic waits after your last word",
                    control: (
                      <PopUpSelect
                        label="Mic sends after silence"
                        value={String(silence)}
                        options={SILENCE_CHOICES.map(
                          (n) => [String(n), `${n} s`] as const,
                        )}
                        onPick={(v) => setSilence(Number(v))}
                        className="w-24"
                      />
                    ),
                  },
                ]
              : []),
          ],
        },
      ],
    },
    {
      id: "notifications",
      title: "Notifications",
      icon: Bell,
      side: "Personal",
      groups: [
        { title: "This device", rows: [push] },
        {
          title: "Cards",
          footer: "How often a card waiting on you notifies you again.",
          rows: [cardRemindersRow],
        },
      ],
    },
    ...(touch
      ? []
      : [
          {
            id: "shortcuts",
            title: "Keyboard shortcuts",
            icon: Keyboard,
            side: "Personal" as const,
            groups: [
              { title: "Everywhere", rows: SHORTCUTS.map(keyRow) },
              { title: "Chat and cards", rows: CHAT_SHORTCUTS.map(keyRow) },
            ],
          },
        ]),
    {
      id: "account",
      title: "Account",
      icon: UserCircle,
      side: "Personal",
      groups: [
        {
          footer: own ? "Your messages go to your desk." : undefined,
          rows: [
            { key: "email", title: "Signed in as", value: email ?? "—" },
            ...(own
              ? [
                  {
                    key: "desk",
                    title: "Your desk",
                    hint: "Where your messages go",
                    value: `Front desk – ${own.name}`,
                  },
                ]
              : []),
          ],
        },
        {
          footer:
            "Clearing reloads every page fresh on this device; signing out clears it too.",
          rows: [
            {
              key: "cache",
              title: "Clear cached data",
              hint: "Reloads every page fresh on this device",
              tone: "action" as const,
              onSelect: () =>
                void clearPersisted().finally(() => location.reload()),
            },
            {
              key: "signout",
              title: "Sign out",
              hint: "Also clears this device's cache",
              tone: "destructive" as const,
              onSelect: () => void clearPersisted().finally(() => signOut()),
            },
          ],
        },
      ],
    },
    {
      id: "factory",
      title: "Factory switch",
      icon: Factory,
      side: "Factory",
      groups: [
        {
          title: "Switches",
          footer: "Off stops every session after its current step.",
          lines: true,
          rows: [
            {
              key: "factory",
              title: "Factory",
              hint: factory ? switchSince(factory) : "",
              control: <FactorySwitchToggle />,
            },
          ],
        },
      ],
    },
    {
      id: "sessions",
      title: "Active sessions",
      icon: Devices,
      side: "Factory" as const,
      groups: [
        {
          rows: [
            {
              key: "manage-sessions",
              title: "Manage active sessions",
              hint: "View your sessions, end a session, or sign out",
              onSelect: () => open("sessions"),
            },
            {
              key: "add-passkey",
              title: "Add a spare passkey",
              hint: "Register a passkey for another device",
              onSelect: () => open("sessions"),
            },
            ...(staff?.gateAdmin
              ? [
                  {
                    key: "staff-passkeys",
                    title: "Manage staff passkeys",
                    hint: "Approve a first passkey, allow a new passkey, or set a 12-hour limit",
                    onSelect: () => open("sessions"),
                  },
                ]
              : []),
          ],
        },
      ],
      body: <GateSessions />,
    },
    // the accounts and their usage are the user’s alone, so nobody else sees the page
    ...(admin
      ? [
          {
            id: "accounts",
            title: "AI subscriptions",
            icon: Gauge,
            side: "Factory" as const,
            // search reads the rows; the page shows the table above the Add rows
            groups: [
              {
                title: "Subscriptions",
                footer: ROUTING_NOTE,
                rows: usage.searchRows,
              },
              { title: "Add an account", rows: addRows },
            ],
            body: (
              <div className="flex flex-col gap-7">
                {usage.table ?? (
                  <p className="text-sm text-muted-foreground">{usage.empty}</p>
                )}
                <Groups
                  groups={[
                    {
                      title: "Add an account",
                      footer:
                        "Claude and Google: sign in, then paste the code. Codex: sign in with a code.",
                      rows: addRows,
                    },
                  ]}
                />
              </div>
            ),
          },
          addPage("claude"),
          addPage("codex"),
          addPage("google"),
        ]
      : []),
    ...(desks?.viewer.admin && ordered.length > 1
      ? [
          {
            id: "desks",
            title: "Desks",
            icon: UsersThree,
            side: "Factory" as const,
            groups: [
              {
                title: "Show the chat of",
                rows: ordered.map((d) => ({
                  key: d.id,
                  title: deskName(d, desks.viewer.login),
                  hint: [d.state, d.unread ? `${count(d.unread)} new` : ""]
                    .filter(Boolean)
                    .join(" · "),
                  control:
                    d.id === desk?.id ? (
                      <Check aria-label="Showing" className="size-4" />
                    ) : null,
                  onSelect: () => {
                    pickDesk(d.id);
                    onPickDesk?.();
                  },
                })),
              },
            ],
          },
        ]
      : []),
  ];
}

/** hinted: some row of the group has a hint, so every row keeps a two-line hint slot and the group keeps one row height. */
/** Settings › Your agent on a computer: a large choice for each look, its face, name and line, the default marked. */
export function AgentChoices({
  agent,
  onPick,
}: {
  agent: AgentKind;
  onPick: (kind: AgentKind) => void;
}) {
  // one radio group per Settings on the page: two open at once never share their choice
  const name = useId();
  return (
    <fieldset className="grid auto-rows-fr grid-cols-2 gap-3 p-4">
      <legend className="sr-only">Your agent</legend>
      {(Object.keys(AGENTS) as AgentKind[]).map((k) => (
        <label
          key={k}
          className="relative flex cursor-pointer flex-col items-center gap-1 rounded-[var(--fd-radius-lg)] border border-border bg-background px-3 pt-5 pb-4 text-center hover:bg-accent/40 has-checked:border-transparent has-checked:ring-[1.5px] has-checked:ring-primary has-focus-visible:outline-2 has-focus-visible:outline-ring"
        >
          <input
            type="radio"
            name={name}
            value={k}
            checked={agent === k}
            onChange={() => onPick(k)}
            className="sr-only"
          />
          {k === "heirloom" ? (
            <span className="absolute top-2.5 right-3 text-[length:var(--fd-text-xs)] text-primary">
              Default
            </span>
          ) : null}
          <AgentFace kind={k} size={64} still decorative />
          <span className="mt-2 text-[length:var(--fd-text-base)] font-medium text-foreground">
            {AGENTS[k].look}
          </span>
          <span className="text-[length:var(--fd-text-sm)] text-muted-foreground">
            {AGENTS[k].line}
          </span>
        </label>
      ))}
    </fieldset>
  );
}

export function Row({
  row,
  hinted,
  quiet,
}: {
  row: SettingRow;
  hinted?: boolean;
  /** The group's note explains it, so the row shows no line of its own (a status line still shows). */
  quiet?: boolean;
}) {
  if (row.body) return <div data-row>{row.body}</div>;
  const hint = quiet && !row.live ? undefined : row.hint;
  const below = row.wide && WIDE_BELOW.has(row.key);
  return (
    <SettingsRow
      title={row.title}
      hint={hint}
      hinted={hinted}
      live={row.live}
      value={row.value}
      control={below ? undefined : row.control}
      below={below ? row.control : undefined}
      onSelect={row.onSelect}
      tone={row.tone}
      previewPanel={row.previewPanel}
    />
  );
}

/** Wide pictures (the modes, the report styles, the agent's looks on a phone) sit under their name; every other
 * control stays on the right. */
const WIDE_BELOW = new Set(["mode", "report-style", "agent"]);

function Groups({ groups }: { groups: Group[] }) {
  return (
    <div className="flex flex-col gap-7">
      {groups
        .filter((g) => g.rows.length)
        .map((g, i) => {
          const quiet = g.footer !== undefined && !g.lines;
          // a row with a line of its own keeps that line's space in every row of the group, so they keep one height
          const hinted = g.rows.some((r) => r.hint && (!quiet || r.live));
          return (
            <SettingsGroup key={g.title ?? i} title={g.title} footer={g.footer}>
              {g.rows.map((r) => (
                <Row key={r.key} row={r} quiet={quiet} hinted={hinted} />
              ))}
            </SettingsGroup>
          );
        })}
    </div>
  );
}

function MyPageEditor({
  groups,
  layout,
  phone,
  disabled,
  reset,
}: {
  groups: Group[];
  layout: Layout;
  phone: boolean;
  disabled: boolean;
  reset: () => void;
}) {
  const [hovered, setHovered] = useState<PanelId>();
  const [focused, setFocused] = useState<PanelId>();
  const panelAt = (target: EventTarget) =>
    target instanceof Element
      ? (target.closest<HTMLElement>("[data-preview-row]")?.dataset
          .previewRow as PanelId | undefined)
      : undefined;
  return (
    <div
      className={cn(
        !phone &&
          "grid grid-cols-[minmax(0,1fr)_300px] items-start gap-4 xl:grid-cols-[minmax(0,1fr)_324px] xl:gap-6",
      )}
    >
      <div
        className={cn(
          "sticky top-0 z-10 bg-background",
          phone ? "pb-4" : "col-start-2 row-start-1",
        )}
      >
        <MyPagePreview
          layout={layout}
          phone={phone}
          disabled={disabled}
          active={disabled ? undefined : (hovered ?? focused)}
        />
      </div>
      <fieldset
        aria-label="Page panels"
        disabled={disabled}
        data-my-page-list
        onPointerOver={(event) => {
          if (event.pointerType !== "touch") setHovered(panelAt(event.target));
        }}
        onPointerLeave={() => setHovered(undefined)}
        onFocus={(event) => setFocused(panelAt(event.target))}
        onBlur={() => setFocused(undefined)}
        className={cn(
          "min-w-0",
          phone
            ? "[&_button]:scroll-mt-[min(285px,calc(48dvh+65px))]"
            : "col-start-1 row-start-1",
        )}
      >
        <Groups groups={groups} />
        <Button
          type="button"
          variant="ghost"
          size="sm"
          className="mt-3"
          disabled={disabled}
          onClick={reset}
        >
          Reset to default
        </Button>
      </fieldset>
    </div>
  );
}

function withRequiredPanels(layout: Layout) {
  return setPanelEnabled(
    setPanelEnabled(layout, "top-bar", true),
    "chat",
    true,
  );
}

function useMyPageSection(phone: boolean): Section {
  const { saved, pending, failed } = useFrontDeskLayoutState();
  const personDefault = DEFAULT_LAYOUT;
  const { save } = useSaveFrontDeskLayout(personDefault);
  const layout = withRequiredPanels(saved ?? personDefault);
  // a failed first read leaves nothing to edit from: saving the fallback would replace what they stored
  const disabled = pending || failed;
  const groups = myPageGroups(layout, save, disabled);
  return {
    id: "my-page",
    title: "My page",
    side: "Personal",
    icon: LayoutIcon,
    summary: `${new Set(layout.panels.map((p) => p.id)).size} panels`,
    groups,
    body: (
      <MyPageEditor
        groups={groups}
        layout={layout}
        phone={phone}
        disabled={disabled}
        reset={() => save(() => personDefault)}
      />
    ),
  };
}

function SectionBody({ section }: { section: Section }) {
  if (section.body) return section.body;
  if (!section.top && !section.groups.some((g) => g.rows.length))
    return (
      <p className="text-sm text-muted-foreground">
        {section.empty ?? "Nothing here yet."}
      </p>
    );
  return (
    <>
      {section.top ? (
        <div
          className={cn(
            "mb-6",
            section.stickyTop &&
              "sticky -top-9 z-10 -mx-1 bg-background px-1 pt-1 pb-3 max-md:static max-md:bg-transparent",
          )}
        >
          {section.top}
        </div>
      ) : null}
      <Groups groups={section.groups} />
    </>
  );
}

/** Every row whose words match, under its section's name. */
function Results({ sections, query }: { sections: Section[]; query: string }) {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  const groups = sections
    // sub-pages are forms reached from their parent; the Front desk layout's switches stay findable as before it moved
    .filter((s) => !s.parent || s.id === "my-page")
    .map((s) => ({
      title: s.title,
      rows: s.groups.flatMap((g) =>
        g.rows.filter((r) => {
          const text =
            `${s.title} ${g.title ?? ""} ${g.footer ?? ""} ${r.title} ${r.hint ?? ""}`.toLowerCase();
          return words.every((w) => text.includes(w));
        }),
      ),
    }))
    .filter((g) => g.rows.length);
  if (!groups.length)
    return <p className="text-sm text-muted-foreground">No settings match.</p>;
  return <Groups groups={groups} />;
}

function Search({
  value,
  onChange,
  className,
}: {
  value: string;
  onChange: (v: string) => void;
  className?: string;
}) {
  return (
    <div className={cn("relative", className)}>
      <MagnifyingGlass className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
      <Input
        type="search"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder="Search"
        aria-label="Search settings"
        className="border-0 bg-muted pl-9 shadow-none max-md:h-11 max-md:text-base"
      />
    </div>
  );
}

function SectionList({
  sections,
  current,
  onPick,
  phone,
}: {
  sections: Section[];
  current?: string;
  onPick: (id: string) => void;
  phone?: boolean;
}) {
  return (
    <nav aria-label="Settings sections" className="flex flex-col gap-3">
      {(["Personal", "Factory"] as const).map((side) => (
        <div key={side} className="flex flex-col gap-0.5">
          <div
            className={cn(
              "px-3 pb-1 text-muted-foreground",
              phone ? "text-[length:var(--phone-small)]" : "text-xs",
            )}
          >
            {side}
          </div>
          <div className={cn(phone && GROUP_BOX)}>
            {sections
              .filter((s) => s.side === side && !s.parent)
              .map((s) => (
                <button
                  key={s.id}
                  data-row
                  type="button"
                  aria-current={s.id === current ? "page" : undefined}
                  onClick={() => onPick(s.id)}
                  className={cn(
                    "flex w-full items-center gap-2.5 text-left",
                    phone
                      ? "h-[var(--phone-list-row)] px-4 text-[length:var(--phone-body)]"
                      : "h-8 rounded-md px-3 text-sm hover:bg-muted/60 lg:h-10 lg:text-base",
                    !phone &&
                      s.id === current &&
                      "bg-primary font-medium text-primary-foreground hover:bg-primary",
                  )}
                >
                  <IconTile hue={HUES[s.id] ?? "#8e8e93"}>
                    <s.icon weight="fill" />
                  </IconTile>
                  <span title={s.title} className="flex-1 truncate">
                    {s.title}
                  </span>
                  {s.alert ? (
                    <span
                      role="img"
                      aria-label="Needs a sign-in"
                      className="size-2 rounded-full bg-red-500"
                    />
                  ) : null}
                  {phone ? (
                    <CaretRight className="size-4 text-muted-foreground" />
                  ) : null}
                </button>
              ))}
          </div>
        </div>
      ))}
    </nav>
  );
}

/** Settings, as a dialog on a computer and a full-screen drawer on a phone or tablet. `onPickDesk` runs after an admin
 * picks another desk, e.g. to close the phone's side drawer as well. */
export function SettingsDialog({
  open = true,
  onClose,
  onClosed,
  onPickDesk,
}: {
  /** false while it closes, kept mounted until onClosed (usePresence) so it leaves with its motion */
  open?: boolean;
  onClose: () => void;
  onClosed?: () => void;
  onPickDesk?: () => void;
}) {
  const drawer = useDrawers();
  // the mic setting and the shortcuts depend on the pointer, not on the width
  const touch = useMedia("(any-pointer: coarse)");
  const [current, setCurrent] = useState<string>();
  const [query, setQuery] = useState("");
  const sections = useSections(
    touch,
    (id) => {
      // a row picked from search results opens its page, not the results again
      setQuery("");
      setCurrent(id);
    },
    drawer,
    () => {
      onClose();
      onPickDesk?.();
    },
  );
  const section = sections.find((s) => s.id === current);
  const searching = query.trim() !== "";
  if (drawer)
    return (
      <PhoneOverlay
        open={open}
        onClose={onClose}
        onClosed={onClosed}
        title={section?.title ?? "Settings"}
        onBack={section ? () => setCurrent(section.parent) : undefined}
      >
        <ConfirmHost>
          <div className="flex flex-1 flex-col gap-4 px-[var(--phone-gutter)] py-4">
            {section ? (
              <SectionBody section={section} />
            ) : (
              <>
                <Search value={query} onChange={setQuery} />
                {searching ? (
                  <Results sections={sections} query={query} />
                ) : (
                  <SectionList phone sections={sections} onPick={setCurrent} />
                )}
              </>
            )}
          </div>
        </ConfirmHost>
      </PhoneOverlay>
    );
  const shown = section ?? sections[0];
  return (
    <Dialog
      open={open}
      onOpenChange={(o) => !o && onClose()}
      onOpenChangeComplete={(o) => !o && onClosed?.()}
    >
      <DialogContent
        initialFocus="content"
        tabIndex={-1}
        // large, so many options show at once, and one height for every section, so switching doesn't jump; the rows'
        // text one step up the page's scale (so it still follows the person's Text size)
        className="flex h-[min(880px,90dvh)] w-[min(1320px,94vw)] max-w-none gap-0 overflow-hidden p-0 outline-none [--fd-t-15:var(--fd-t-17)] [--fd-text-sm:var(--fd-text-base)] sm:max-w-none"
      >
        <DialogDescription className="sr-only">
          Your settings and the factory switch
        </DialogDescription>
        <ConfirmHost>
          <aside className="flex w-40 shrink-0 flex-col gap-3 overflow-y-auto border-r border-border bg-muted/30 p-3 lg:w-60 xl:w-72 xl:p-4">
            <DialogTitle className="px-3 pt-1 text-base lg:text-lg">
              Settings
            </DialogTitle>
            <Search
              value={query}
              onChange={setQuery}
              className="lg:[&_input]:h-10 lg:[&_input]:text-base"
            />
            <SectionList
              sections={sections}
              current={searching ? undefined : (shown.parent ?? shown.id)}
              onPick={(id) => {
                setQuery("");
                setCurrent(id);
              }}
            />
          </aside>
          <div className="min-w-0 flex-1 overflow-y-auto px-5 pt-9 pb-10 [scrollbar-gutter:stable] [mask-image:linear-gradient(to_bottom,black_calc(100%-2rem),transparent)] lg:px-10 xl:px-12">
            {shown.parent && !searching ? (
              <button
                type="button"
                onClick={() => setCurrent(shown.parent)}
                className="-mt-4 mb-3 flex items-center gap-1 rounded-md text-sm text-muted-foreground hover:text-foreground"
              >
                <CaretLeft className="size-4" />
                {sections.find((s) => s.id === shown.parent)?.title}
              </button>
            ) : null}
            <div
              // one readable column, as System Settings keeps its pages
              className="mx-auto w-full max-w-[720px]"
            >
              <h2 className="mb-6 text-2xl leading-tight font-bold tracking-[-0.02em]">
                {searching ? "Results" : shown.title}
              </h2>
              {searching ? (
                <Results sections={sections} query={query} />
              ) : (
                <SectionBody section={shown} />
              )}
            </div>
          </div>
        </ConfirmHost>
      </DialogContent>
    </Dialog>
  );
}
