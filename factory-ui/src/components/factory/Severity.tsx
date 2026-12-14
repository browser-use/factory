import {
  Menu,
  MenuCheckboxItem,
  MenuContent,
  MenuTrigger,
} from "@/components/ui/menu";
import { SEVERITIES, type Severity } from "@/lib/factory";
import { PRIORITY_NAME, PriorityIcon } from "./Icons";

/** The priority icon, opening a picker whose choice saves at once; 1-5 pick while it is open. */
export function SeverityPicker({
  cur,
  reported,
  open,
  onOpen,
  onPick,
  label = false,
}: {
  cur: Severity;
  /** what the reviewer said, when staff changed it */
  reported?: Severity;
  open: boolean;
  onOpen: (open: boolean) => void;
  onPick: (s: Severity) => void;
  label?: boolean;
}) {
  return (
    <Menu open={open} onOpenChange={onOpen}>
      <MenuTrigger
        render={
          <button
            type="button"
            className="ib"
            title={`${PRIORITY_NAME[cur]} (p)${reported ? `; the reviewer said ${PRIORITY_NAME[reported]}` : ""}`}
            aria-label={`Priority: ${PRIORITY_NAME[cur]}`}
          />
        }
      >
        <PriorityIcon p={cur} />
        {label ? PRIORITY_NAME[cur] : null}
      </MenuTrigger>
      <MenuContent
        align="start"
        // focus left on the trigger would take the next Enter from the row keys
        finalFocus="none"
      >
        {SEVERITIES.map((s, n) => (
          <MenuCheckboxItem
            key={s}
            value={s}
            checked={s === cur}
            closeOnSelect
            onCheckedChange={() => onPick(s)}
          >
            <span className="mi">
              <PriorityIcon p={s} />
              {PRIORITY_NAME[s]}
            </span>
            <kbd className="ml-auto pl-4 dim">{n + 1}</kbd>
          </MenuCheckboxItem>
        ))}
      </MenuContent>
    </Menu>
  );
}
