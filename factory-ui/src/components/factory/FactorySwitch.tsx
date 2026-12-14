import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Switch } from "@/components/ui/switch";
import { apiService } from "@/lib/api";
import { useDashboardRead } from "@/lib/dashboard-query";
import { useDashboardScope } from "@/lib/dashboard-scope";
import { type FactorySwitch, senderName, switchKey } from "@/lib/front-desk";
import { useConfirm } from "@/components/factory/ConfirmDialog";
import { localTime } from "@/lib/time-zone";

/** The factory switch in Settings (on until first flipped); it asks first before turning the factory off. */
const def = {
  key: switchKey,
  get: (signal?: AbortSignal) => apiService.getFrontDeskSwitch(signal),
  set: (state: "on" | "off") => apiService.setFrontDeskSwitch(state),
  ask: {
    title: "Turn the factory off?",
    body: "Every session stops after its current step: no new work, merges, deploys or releases. Front desk and the production watch keep running.",
    label: "Turn off",
    done: "Factory off",
  },
} as const;

/** The switch's state; null until it has loaded. `stale` is set when the latest refresh failed, so what shows may be out
 * of date. */
export function useFactorySwitch():
  | (FactorySwitch & { stale: boolean })
  | null {
  const q = useDashboardRead(def.key, (signal) => def.get(signal));
  return q.data ? { ...q.data, stale: q.isError } : null;
}

const name = (by?: string) => senderName(by ?? "");

/** "Factory on — since 17:20 IST, by the user": the tooltip; empty details before the switch was ever flipped. */
export function switchTitle(sw: FactorySwitch) {
  const word = `Factory ${sw.state === "off" ? "off" : "on"}`;
  if (!sw.at) return word;
  return `${word} — since ${localTime(sw.at)}${sw.by ? `, by ${name(sw.by)}` : ""}`;
}

/** "On since 17:20 IST, by the user"; empty before the switch was ever flipped. */
export function switchSince(sw: FactorySwitch) {
  if (!sw.at) return "";
  return `${sw.state === "off" ? "Off" : "On"} since ${localTime(sw.at)}${sw.by ? `, by ${name(sw.by)}` : ""}`;
}

/** The factory's on/off switch in Settings. */
export function FactorySwitchToggle() {
  const sw = useFactorySwitch();
  const { confirm, toast } = useConfirm();
  const scope = useDashboardScope();
  const qc = useQueryClient();
  const key = [...scope.key, ...def.key];
  // the switch moves at once; a failed flip moves it back and says so
  const flip = useMutation({
    mutationFn: (state: "on" | "off") => def.set(state),
    onMutate: async (state) => {
      await qc.cancelQueries({ queryKey: key });
      const before = qc.getQueryData<FactorySwitch>(key);
      qc.setQueryData<FactorySwitch>(key, (d) => d && { ...d, state });
      return before;
    },
    onError: (_e, _state, before) => {
      if (before) qc.setQueryData(key, before);
      toast("Could not switch the factory. Try again.");
    },
    onSettled: () => void qc.invalidateQueries({ queryKey: key }),
  });
  if (!sw) return null;
  const on = sw.state === "on";
  const title = sw.stale
    ? `${switchTitle(sw)}. Can't refresh the switch; this may be out of date.`
    : switchTitle(sw);
  const next = on ? "off" : "on";
  const toggle = () =>
    next === "off"
      ? confirm({
          title: def.ask.title,
          body: def.ask.body,
          label: def.ask.label,
          danger: true,
          run: async () => {
            await flip.mutateAsync(next);
            return def.ask.done;
          },
        })
      : flip.mutate(next);
  return (
    <Switch
      checked={on}
      data-testid="factory-switch"
      aria-label={title}
      title={title}
      disabled={flip.isPending || sw.stale}
      onCheckedChange={toggle}
    />
  );
}
