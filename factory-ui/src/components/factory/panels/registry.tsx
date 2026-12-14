import type { ReactNode } from "react";
import {
  type Layout,
  PANEL_IDS,
  type PanelId,
  type PanelOptions,
  type Slot,
} from "@/lib/front-desk-layout";
import { Cards } from "./Cards";
import { Chat } from "./Chat";
import { DeskNote } from "./DeskNote";
import { Filters } from "./Filters";
import { Loops } from "./Loops";
import { Progress } from "./Progress";
import { Tasks } from "./Tasks";
import { TopBar } from "./TopBar";
import type { PanelContext } from "./context";

export const PANELS: Record<
  PanelId,
  {
    slots: readonly Slot[];
    Panel: (props: { ctx: PanelContext; options: PanelOptions }) => ReactNode;
  }
> = {
  "top-bar": { slots: ["top"], Panel: TopBar },
  tasks: { slots: ["left"], Panel: Tasks },
  filters: { slots: ["left-header"], Panel: Filters },
  loops: { slots: ["left-header"], Panel: Loops },
  "desk-note": { slots: ["main-note"], Panel: DeskNote },
  "desk-progress": { slots: ["main-header"], Panel: Progress },
  chat: { slots: ["main"], Panel: Chat },
  cards: { slots: ["right"], Panel: Cards },
};

/** Resolve entries supported by this build without changing their order. */
export function panelsIn(layout: Layout, slot: Slot) {
  return layout.panels.flatMap((entry) => {
    if (entry.slot !== slot || !Object.hasOwn(PANELS, entry.id)) return [];
    const id = entry.id as PanelId;
    const { slots, Panel } = PANELS[id];
    return slots.includes(slot) ? [{ ...entry, id, Panel }] : [];
  });
}

/** "Cards shown once" (factory-ui-taste): an open card's line keeps its title and link but not its buttons, for every
 * viewer, wherever a card can still be answered without its chat buttons: the layout has the cards panel (Approvals)
 * and the task list (the phone's Inbox). */
export function cardOnceFor(layout: Layout) {
  return hasPanel(layout, "cards") && hasPanel(layout, "tasks");
}

export function hasPanel(layout: Layout, id: PanelId) {
  return PANELS[id].slots.some((slot) =>
    panelsIn(layout, slot).some((entry) => entry.id === id),
  );
}

/** A person's own desks show as a switch where their layout has the loops panel and they own more than one. */
export const showsDeskSwitch = (layout: Layout, mine: readonly unknown[]) =>
  mine.length > 1 && hasPanel(layout, "loops");

export const isRequiredPanel = (id: PanelId) =>
  id === "top-bar" || id === "chat";

export function setPanelEnabled(
  layout: Layout,
  id: PanelId,
  enabled: boolean,
): Layout {
  if (!enabled && isRequiredPanel(id)) return layout;
  if (!enabled)
    return { panels: layout.panels.filter((entry) => entry.id !== id) };
  if (hasPanel(layout, id)) return layout;

  const slot = PANELS[id].slots[0];
  const order = PANEL_IDS.indexOf(id);
  const panels = [...layout.panels];
  const follows = (entry: Layout["panels"][number]) =>
    PANEL_IDS.indexOf(entry.id as PanelId) > order;
  const nextInSlot = panels.findIndex(
    (entry) => entry.slot === slot && follows(entry),
  );
  const lastInSlot = panels.findLastIndex((entry) => entry.slot === slot);
  const next =
    nextInSlot >= 0
      ? nextInSlot
      : lastInSlot >= 0
        ? lastInSlot + 1
        : panels.findIndex(follows);
  panels.splice(next >= 0 ? next : panels.length, 0, { id, slot });
  return { panels };
}

export function renderSlot(layout: Layout, slot: Slot, ctx: PanelContext) {
  const occurrences = new Map<PanelId, number>();
  return panelsIn(layout, slot).map(({ id, options, Panel }) => {
    const occurrence = occurrences.get(id) ?? 0;
    occurrences.set(id, occurrence + 1);
    return (
      <Panel key={`${id}:${occurrence}`} ctx={ctx} options={options ?? {}} />
    );
  });
}
