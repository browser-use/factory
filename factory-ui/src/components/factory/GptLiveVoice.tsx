import {
  useIsMutating,
  useMutation,
  useQueryClient,
} from "@tanstack/react-query";
import { useConfirm } from "@/components/factory/ConfirmDialog";
import type { SettingRow } from "@/components/factory/Settings";
import { apiService, GPT_LIVE_VOICES, type GptLiveVoice } from "@/lib/api";
import { useDashboardRead } from "@/lib/dashboard-query";
import { useDashboardScope } from "@/lib/dashboard-scope";
import { PopUpSelect } from "./settings/SettingsList";

const CHOICES: [GptLiveVoice, string][] = GPT_LIVE_VOICES.map((v) => [
  v,
  v[0].toUpperCase() + v.slice(1),
]);

const KEY = ["front-desk-voice-settings", 1] as const;

/** OpenAI's voice for the person's GPT-Live calls (task the user-voice-cedar), the one value their desk also sets when they
 * ask it to ("switch my voice to Shimmer"); kept by the service beside the layout, so it needs no saved layout. */
function GptLiveVoiceSelect() {
  const { toast } = useConfirm();
  const scope = useDashboardScope();
  const qc = useQueryClient();
  const key = [...scope.key, ...KEY];
  const voice = useDashboardRead(KEY, (signal) =>
    apiService.getVoiceSettings(signal),
  ).data?.voice;
  // the choice shows at once; a failed save puts the old one back and says so
  const save = useMutation({
    mutationKey: KEY,
    mutationFn: (next: GptLiveVoice) => apiService.setGptLiveVoice(next),
    onMutate: async (next) => {
      await qc.cancelQueries({ queryKey: key });
      const before = qc.getQueryData<{ voice: GptLiveVoice }>(key);
      if (before) qc.setQueryData(key, { ...before, voice: next });
      return before;
    },
    onError: (_e, _next, before) => {
      if (before) qc.setQueryData(key, before);
      toast("Could not save the voice. Try again.");
    },
    onSettled: () => void qc.invalidateQueries({ queryKey: key }),
  });
  const saving = useIsMutating({ mutationKey: KEY });
  return (
    <PopUpSelect<GptLiveVoice | "">
      label="Voice"
      value={voice ?? ""}
      options={voice ? CHOICES : [["", "…"], ...CHOICES]}
      // one save at a time, so a slower earlier save never lands after the last choice
      disabled={!voice || saving > 0}
      onPick={(v) => v && save.mutate(v)}
      className="w-40"
    />
  );
}

export const gptLiveVoiceRow: SettingRow = {
  key: "gpt-live-voice",
  title: "Voice",
  hint: "How GPT-Live sounds, from your next call",
  control: <GptLiveVoiceSelect />,
};
