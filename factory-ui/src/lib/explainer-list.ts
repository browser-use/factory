// An explainer as the service lists it (frontdesk-service explainers.go), apart from the reads so lib/api.ts can parse it.
import type { TaskImage } from "@/lib/front-desk";

export type Explainer = TaskImage & {
  task: string;
  task_title: string;
  /** whether the person has read it: opened it since its newest file came, or marked it read */
  read: boolean;
};

const isExplainer = (x: unknown): x is Omit<Explainer, "read"> => {
  const e = x as Partial<Explainer> | null;
  return (
    !!e &&
    typeof e.id === "string" &&
    typeof e.task === "string" &&
    typeof e.label === "string" &&
    typeof e.at === "string" &&
    (e.media === "html" || e.media === "pdf" || e.media === "markdown")
  );
};

/** What the service sent, keeping only well-formed rows; a missing list reads as none, a missing read as unread. */
export const normalizeExplainers = (raw: unknown): Explainer[] => {
  const list = (raw as { explainers?: unknown } | null)?.explainers;
  return Array.isArray(list)
    ? list
        .filter(isExplainer)
        .map((e) => ({ ...e, read: (e as { read?: unknown }).read === true }))
    : [];
};
