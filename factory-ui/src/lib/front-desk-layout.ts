export const PANEL_IDS = [
  "top-bar",
  "tasks",
  "filters",
  "loops",
  "desk-note",
  "desk-progress",
  "chat",
  "cards",
] as const;
export type PanelId = (typeof PANEL_IDS)[number];

export const PANEL_INFO: Record<PanelId, { title: string; hint: string }> = {
  "top-bar": { title: "Top bar", hint: "Title, cards, bell and menu" },
  tasks: { title: "Task list", hint: "Your tasks beside the chat" },
  filters: {
    title: "Filter list",
    hint: "Pick which chat lines show by their task",
  },
  loops: { title: "Loop desks", hint: "Switch between your loop desks" },
  "desk-note": {
    title: "Private line",
    hint: "Says whose desk this is",
  },
  "desk-progress": {
    title: "Loop progress",
    hint: "Each loop desk's last run and next run",
  },
  chat: { title: "Chat", hint: "Messages and the message box" },
  cards: { title: "Cards", hint: "Approvals and the Inbox" },
};

export const SLOTS = [
  "top",
  "left",
  "left-header",
  "main-note",
  "main-header",
  "main",
  "right",
] as const;
export type Slot = (typeof SLOTS)[number];

export type PanelOptions = Record<string, string | number | boolean>;

/** A saved layout can refer to panels or slots from another build. */
export type PanelEntry = { id: string; slot: string; options?: PanelOptions };
export type Layout = { panels: PanelEntry[] };

/** The default layout before a person saves their own. */
export const DEFAULT_LAYOUT: Layout = {
  panels: [
    { id: "top-bar", slot: "top" },
    { id: "tasks", slot: "left" },
    { id: "desk-note", slot: "main-note" },
    { id: "chat", slot: "main" },
    { id: "cards", slot: "right" },
  ],
};

/** The default plus the switch between a person's loop desks and their progress strip. */
export const LOOP_DESKS_LAYOUT: Layout = {
  panels: [
    { id: "top-bar", slot: "top" },
    { id: "tasks", slot: "left" },
    { id: "loops", slot: "left-header" },
    { id: "desk-note", slot: "main-note" },
    { id: "desk-progress", slot: "main-header" },
    { id: "chat", slot: "main" },
    { id: "cards", slot: "right" },
  ],
};

function isObject(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

function isOptions(value: unknown): value is PanelOptions {
  if (!isObject(value)) return false;
  const prototype = Object.getPrototypeOf(value);
  return (
    (prototype === Object.prototype || prototype === null) &&
    Object.values(value).every(
      (option) =>
        typeof option === "string" ||
        typeof option === "number" ||
        typeof option === "boolean",
    )
  );
}

/** Drop malformed entries without hiding well-formed entries from newer builds. */
export function parseLayout(raw: unknown): Layout | null {
  if (!isObject(raw) || !Array.isArray(raw.panels)) return null;
  const panels: PanelEntry[] = [];
  for (const entry of raw.panels) {
    if (!isObject(entry)) continue;
    const { id, slot } = entry;
    const options = isObject(entry.options)
      ? Object.fromEntries(
          Object.entries(entry.options).filter(
            ([key]) =>
              !(id === "tasks" && key === "threads") &&
              !(id === "chat" && key === "threadList"),
          ),
        )
      : entry.options;
    if (typeof id !== "string" || typeof slot !== "string") continue;
    panels.push(isOptions(options) ? { id, slot, options } : { id, slot });
  }
  return { panels };
}

/** The token meter in the top bar: the impact score and the last hour's tokens, the stats a click away. An option of the top-bar panel, off unless a layout sets it. */
export const TOKEN_METER = "tokenMeter";

/** The task list hides the done tasks the person has read, with a switch to show them. An option of the tasks
 * panel, off unless a layout sets it. */
export const HIDE_READ_DONE = "hideReadDone";
/** The task list holds the desk owner's own tasks and those with a card waiting on them; a search finds every desk's. An
 * option of the tasks panel, off unless a layout sets it. */
export const OWN_TASKS = "ownTasks";
export const CLEANUP = "cleanup";
export const CARDS_IN_APPROVALS = "cardsInApprovals";
export const FOLD_SENTENCE = "foldSentence";
/** A box under the phone's Inbox cards, and under a card's file opened from it, that sends feedback to the card on show
 * (task front-desk-card-viewer). An option of the cards panel, off unless a layout sets it. */
export const CARD_BOX = "cardBox";
/** The wide viewer: the chat a narrow column on the left, the
 * right panel always open beside it with Approvals as its first tab, and the task list folded away until opened. An
 * option of the cards panel: on for the user unless he turns it off, off for everyone else unless they turn it on. */
export const VIEWER_SPLIT = "viewerSplit";

/** The options My page can switch, each under its panel, in this order. */
export const PANEL_OPTIONS: {
  panel: PanelId;
  key: string;
  title: string;
  hint: string;
  /** The login whose page has it on until they switch it; everyone else's is off until they do. */
}[] = [
  {
    panel: "top-bar",
    key: TOKEN_METER,
    title: "Token meter",
    hint: "Your score and the last hour's tokens in the top bar",
  },
  {
    panel: "tasks",
    key: HIDE_READ_DONE,
    title: "Hide read done tasks",
    hint: "Done tasks you have opened leave the task list",
  },
  {
    panel: "tasks",
    key: OWN_TASKS,
    title: "Only my tasks",
    hint: "Tasks you asked for or with a card waiting on you",
  },
  {
    panel: "chat",
    key: CLEANUP,
    title: "Cleanup button",
    hint: "Fold service notices and quiet check-ins",
  },
  {
    panel: "chat",
    key: CARDS_IN_APPROVALS,
    title: "Cards in Approvals",
    hint: "Card lines open the Approvals panel",
  },
  {
    panel: "chat",
    key: FOLD_SENTENCE,
    title: "One-sentence replies",
    hint: "Desk replies show their first sentence until opened",
  },
  {
    panel: "cards",
    key: CARD_BOX,
    title: "Card feedback box",
    hint: "On a phone, type feedback under a card's file in the viewer",
  },
  {
    panel: "cards",
    key: VIEWER_SPLIT,
    title: "Wide viewer",
    hint: "Files and Approvals always open on the right; the task list folds away",
  },
];

/** How Progress draws its tasks for this person, "list" or "cards": a text option of the
 * tasks panel in their layout, so it stays on every computer and phone. List unless set. */
export const PROGRESS_VIEW = "progressView";

/** A person's own zoom for card and file pages, over the fit they open at (usePageZoom). A number option of the chat
 * panel (which every layout keeps), set by zooming a page, not in My page. */
export const PAGE_ZOOM = "pageZoom";

/** The number an option holds on the first panel entry of that id that sets one, if any. */
export const numberOption = (layout: Layout, panel: PanelId, key: string) => {
  const value = layout.panels.find(
    (p) => p.id === panel && typeof p.options?.[key] === "number",
  )?.options?.[key];
  return typeof value === "number" && Number.isFinite(value)
    ? value
    : undefined;
};

/** The text an option holds on the first panel entry of that id that sets one, if any. */
export const stringOption = (layout: Layout, panel: PanelId, key: string) => {
  const value = layout.panels.find(
    (p) => p.id === panel && typeof p.options?.[key] === "string",
  )?.options?.[key];
  return typeof value === "string" ? value : undefined;
};

/** A person's agent (Settings › Appearance), a text option of the chat panel beside their look (lib/appearance.ts
 * LOOK_OPTION): the chat panel is in every layout, so both follow the person to every computer. */
export const AGENT_OPTION = "agent";

/** Whether layout has the option on, on a panel entry of that id. */
export const optionIn = (layout: Layout, panel: PanelId, key: string) =>
  layout.panels.some((p) => p.id === panel && p.options?.[key] === true);

/** layout, with the option set on every entry of that panel. */
export const withOption = (
  layout: Layout,
  panel: PanelId,
  key: string,
  on: boolean | number | string,
): Layout => ({
  panels: layout.panels.map((p) =>
    p.id === panel ? { ...p, options: { ...p.options, [key]: on } } : p,
  ),
});

/** The voice engine of the person's voice calls (Settings › General): a text option of the chat panel, GPT-Live unless
 * set (components/factory/voiceCall.ts). */
export const VOICE_ENGINE_OPTION = "voiceEngine";

/** Whether voice calls start with the last turns of the whole chat rather than the earlier voice turns alone (Settings ›
 * General, task voice-seed-context): a true/false option of the chat panel. On for the user unless he turns it off, off for everyone else unless they turn it on. */
export const VOICE_CHAT_CONTEXT = "voiceChatContext";
export const CATCH_UP = "catchUp";

/** The true/false an option holds on the first panel entry of that id that sets one, if any. */
export const boolOption = (layout: Layout, panel: PanelId, key: string) => {
  const value = layout.panels.find(
    (p) => p.id === panel && typeof p.options?.[key] === "boolean",
  )?.options?.[key];
  return typeof value === "boolean" ? value : undefined;
};

/** Whether an option My page lists is on for the page of login: as set in layout, else its default for that login. */
export const LIVE_DICTATION = "liveDictation";

export const liveDictationIn = (layout: Layout) =>
  layout.panels.some(
    (p) =>
      // only a chat panel this build shows: its one slot is main (panels/registry.tsx)
      p.id === "chat" &&
      p.slot === "main" &&
      p.options?.[LIVE_DICTATION] === true,
  );

/** layout, with live dictation on in its chat panel. */
