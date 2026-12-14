import { DeskProgressStrip } from "../DeskProgress";
import { pickDesk } from "../DeskSelector";
import type { PanelContext } from "./context";

export function Progress({ ctx }: { ctx: PanelContext }) {
  const { desk, mine, switching } = ctx;
  return switching ? (
    <DeskProgressStrip
      desk={desk}
      mine={mine}
      onPick={(id) => pickDesk(id, true)}
    />
  ) : null;
}
