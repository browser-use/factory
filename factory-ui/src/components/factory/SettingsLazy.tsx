import { lazyPart } from "@/lib/stale-deploy";

/** Settings loads when it first opens, not with every page (ios-safari-perf: the main chunk on a phone). */
export const SettingsDialog = lazyPart(() =>
  import("./Settings").then((m) => ({ default: m.SettingsDialog })),
);
