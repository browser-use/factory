import {
  useIsMutating,
  useMutation,
  useQueryClient,
} from "@tanstack/react-query";
import { useConfirm } from "@/components/factory/ConfirmDialog";
import type { SettingRow } from "@/components/factory/Settings";
import { apiService, type CardReminders } from "@/lib/api";
import { useDashboardRead } from "@/lib/dashboard-query";
import { useDashboardScope } from "@/lib/dashboard-scope";
import { PopUpSelect } from "./settings/SettingsList";

const CHOICES: [CardReminders, string][] = [
  ["hour", "Every hour"],
  ["4h", "Every 4 hours"],
  ["day", "Daily"],
  ["never", "Never"],
];

const KEY = ["front-desk-card-reminders", 1] as const;

/** How often an open card notifies the signed-in person again; the first notification always comes. A component, not a
 * hook, so it renders inside Settings' ConfirmHost and its toast works on a phone too. */
function CardRemindersSelect() {
  const { toast } = useConfirm();
  const scope = useDashboardScope();
  const qc = useQueryClient();
  const key = [...scope.key, ...KEY];
  const every = useDashboardRead(KEY, (signal) =>
    apiService.getCardReminders(signal),
  ).data?.every;
  // the choice shows at once; a failed save puts the old one back and says so
  const save = useMutation({
    mutationKey: KEY,
    mutationFn: (next: CardReminders) => apiService.setCardReminders(next),
    onMutate: async (next) => {
      await qc.cancelQueries({ queryKey: key });
      const before = qc.getQueryData<{ every: CardReminders }>(key);
      qc.setQueryData(key, { every: next });
      return before;
    },
    onError: (_e, _next, before) => {
      if (before) qc.setQueryData(key, before);
      toast("Could not save the reminder setting. Try again.");
    },
    onSettled: () => void qc.invalidateQueries({ queryKey: key }),
  });
  const saving = useIsMutating({ mutationKey: KEY });
  return (
    <PopUpSelect<CardReminders | "">
      label="Remind me about open cards"
      value={every ?? ""}
      options={every ? CHOICES : [["", "…"], ...CHOICES]}
      // one save at a time, even across leaving the section and coming back, so a slower earlier save never lands
      // after the last choice
      disabled={!every || saving > 0}
      onPick={(v) => v && save.mutate(v)}
      className="w-40"
    />
  );
}

export const cardRemindersRow: SettingRow = {
  key: "card-reminders",
  title: "Remind me about open cards",
  hint: "How often a card waiting on you notifies you again",
  control: <CardRemindersSelect />,
};
