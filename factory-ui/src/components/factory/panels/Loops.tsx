import { DeskSwitch } from "../Loops";
import type { PanelContext } from "./context";

export function Loops({ ctx }: { ctx: PanelContext }) {
  const { switching, deskSwitch, mine, desk, placement, pickPhoneDesk } = ctx;
  // an admin picks from the task list's title on a computer; a phone has no such title, so the switch shows there
  if (placement === "phone" ? !deskSwitch : !switching) return null;
  return placement === "phone" ? (
    <DeskSwitch
      desks={mine}
      desk={desk}
      onPick={pickPhoneDesk}
      className="mx-[var(--phone-gutter)] mt-3"
    />
  ) : (
    <DeskSwitch desks={mine} desk={desk} className="mx-4 mb-3" />
  );
}
