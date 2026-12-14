import type { Conversation } from "@/lib/front-desk";

/** Each task's state as its desk tagged it, from the service's map. */
export function summaryStates(pages: Pick<Conversation, "threads">[]) {
  const states = new Map<string, string>();
  for (const page of pages)
    for (const [task, state] of Object.entries(page.threads ?? {}))
      if (!states.has(task)) states.set(task, state);
  return states;
}

/** Whom a desk's waiting:<name> tag names; never the person (waiting:you), as only an open card says that. */
export function waitingName(state?: string) {
  const name = state?.startsWith("waiting:") ? state.slice(8).trim() : "";
  return name && !/^(you|me)$/i.test(name) ? name : undefined;
}
