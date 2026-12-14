import { createContext, useContext } from "react";
import { Badge } from "@/components/ui/badge";
import { TabBar, TabCount } from "./ViewPicker";
import type { Approval, Desk, Task } from "@/lib/front-desk";
import { pickDesk } from "./DeskSelector";

/** A person's own desk is their Tech desk; any other desk they own goes by its name, which is its loop. */
export const TECH = "Tech";
export const deskLoop = (d: Desk) => (d.loop ? d.name : TECH);
export const taskLoop = (t: Task) => t.loop || TECH;
export const cardLoopOf = (a: Approval) => a.loop || TECH;

/** Which cards the page shows, and the desk to name on one: a person with several desks sees the cards of the desk on
 * screen, plus a card a link opened, which names its desk; everyone else sees every card, unnamed. */
export const CardDesk = createContext<{
  shown: (a: Approval) => boolean;
  label: (a: Approval) => string | undefined;
}>({ shown: () => true, label: () => undefined });

/** A card's desk, as a small outlined label. */
export function LoopBadge({
  loop,
  className,
}: {
  loop?: string;
  className?: string;
}) {
  return loop ? (
    <Badge variant="pill" className={className}>
      {loop}
    </Badge>
  ) : null;
}

export function CardLoopBadge({
  approval,
  className,
}: {
  approval: Approval;
  className?: string;
}) {
  return (
    <LoopBadge
      loop={useContext(CardDesk).label(approval)}
      className={className}
    />
  );
}

/** The one desk picker of a person with several desks, under the Front desk title: their own desk first, then their
 * loop desks, one tap each. */
export function DeskSwitch({
  desks,
  desk,
  onPick = (id) => pickDesk(id, true),
  className,
}: {
  desks: Desk[];
  desk: Desk;
  onPick?: (id: string) => void;
  className?: string;
}) {
  return (
    <TabBar
      label="Front desk"
      opts={desks.map(
        (d) =>
          [
            d.id,
            d.unread > 0 && d.id !== desk.id ? (
              <>
                {deskLoop(d)} <TabCount n={d.unread} />
              </>
            ) : (
              deskLoop(d)
            ),
          ] as const,
      )}
      cur={desk.id}
      onPick={(id) => id !== desk.id && onPick(id)}
      className={className}
    />
  );
}
