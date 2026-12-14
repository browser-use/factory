import type { Task } from "@/lib/front-desk";

/** Done and cancelled tasks are finished, whether or not they were deployed. */
export const finished = (t: Task) =>
  t.state === "done" || t.state === "cancelled";

export const doneTasks = (tasks: Task[]) => tasks.filter(finished);

/** A task an agent is working on now; every other open task waits. */
export const working = (t: Task) =>
  t.state === "running" && t.thread !== "waiting";
