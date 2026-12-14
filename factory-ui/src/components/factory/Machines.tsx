import { useEffect, useState } from "react";
import { Shell } from "@/components/kx/Shell";
import { proseAgo } from "@/lib/ago";
import { apiService } from "@/lib/api";
import { useOptionalRead } from "@/lib/dashboard-query";
import { useStaff } from "@/lib/staff";
import { cn } from "@/lib/utils";

const body = "text-sm max-md:text-[length:var(--phone-ui)]";
const small = "text-xs max-md:text-[length:var(--phone-small)]";

/** One of the factory's exe.dev machines, as GET machines serves it (frontdesk-service machines.go). */
export type FactoryMachine = {
  name: string;
  role: string;
  status: string;
  permanent: boolean;
  running?: number;
  task?: { id: string; title: string; state: string; status_line?: string };
};
export type MachinesView = { at: string; machines: FactoryMachine[] };

function useMachines(enabled: boolean) {
  return useOptionalRead(
    ["front-desk-machines", 1],
    (signal) =>
      apiService.getFrontDeskMachines(signal) as Promise<MachinesView>,
    enabled,
    { refetchInterval: 60_000, staleTime: 30_000 },
  );
}

/** What a machine is for or doing: its task's latest line, else its role. */
const doing = (m: FactoryMachine) =>
  m.task ? m.task.status_line || m.task.title : m.role;

/** The count on the right: tasks running there, or its task's state; a paused machine says so. */
function right(m: FactoryMachine) {
  if (m.status !== "running") return m.status || "unknown";
  if (m.running !== undefined) return `${m.running} running`;
  if (m.task)
    return m.task.state === "running"
      ? m.task.id
      : `${m.task.id} · ${m.task.state}`;
  return "";
}

function MachineRow({ m }: { m: FactoryMachine }) {
  const busy =
    m.status === "running" &&
    ((m.running ?? 0) > 0 || m.task?.state === "running");
  const line = doing(m);
  return (
    <li className="flex flex-wrap items-center gap-x-2.5 border-t border-border/60 py-2 md:flex-nowrap">
      <span
        className={cn(
          "size-2 shrink-0 rounded-full",
          busy ? "bg-green-500" : "bg-muted-foreground/50",
        )}
      />
      <span
        title={m.name}
        className="min-w-0 flex-1 truncate font-medium md:w-48 md:flex-none"
      >
        {m.name}
      </span>
      <span
        title={line}
        className="order-last min-w-0 basis-full truncate pl-[1.125rem] text-muted-foreground md:order-none md:basis-auto md:flex-1 md:pl-0"
      >
        {line || "\u00a0"}
      </span>
      <span
        title={right(m)}
        className={cn(
          "ml-auto max-w-[45%] shrink-0 truncate whitespace-nowrap text-muted-foreground",
          small,
        )}
      >
        {right(m)}
      </span>
    </li>
  );
}

/** The factory's own machines: the permanent ones with their role, then each running task machine with its task. */
function FactoryCard({
  view,
  failed,
  stale = false,
}: {
  view: MachinesView | undefined;
  failed: boolean;
  /** A later read failed: the list shown is the last good one. */
  stale?: boolean;
}) {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 5_000);
    return () => window.clearInterval(timer);
  }, []);
  const permanent = view?.machines.filter((m) => m.permanent) ?? [];
  const tasks = view?.machines.filter((m) => !m.permanent) ?? [];
  return (
    <section
      aria-label="Factory machines"
      className="rounded-[var(--radius)] border border-border bg-card px-4 py-3.5"
    >
      <div className="flex items-center justify-between gap-2.5">
        <h2 className={cn("font-semibold", body)}>Factory machines</h2>
        {view && (
          <span
            className={cn("shrink-0 tabular-nums text-muted-foreground", small)}
          >
            exe.dev · {proseAgo(view.at, now)}
            {stale && " · can't refresh"}
          </span>
        )}
      </div>
      {!view ? (
        <p className={cn("mt-1.5 text-muted-foreground", body)}>
          {failed ? "The machine list can't be read now" : "Loading"}
        </p>
      ) : (
        <>
          <ul className={cn("mt-2", body)}>
            {permanent.map((m) => (
              <MachineRow key={m.name} m={m} />
            ))}
          </ul>
          {tasks.length ? (
            <>
              <h3 className={cn("mt-3 text-muted-foreground", small)}>
                Task machines
              </h3>
              <ul className={cn("mt-1", body)}>
                {tasks.map((m) => (
                  <MachineRow key={m.name} m={m} />
                ))}
              </ul>
            </>
          ) : null}
        </>
      )}
    </section>
  );
}

export default function Machines() {
  const admin = useStaff()?.gateAdmin === true;
  const machines = useMachines(admin);
  const view = machines.data ?? undefined;
  return (
    <Shell title="Machines" sub="What each connected machine is doing now">
      {admin ? (
        <div className="mx-auto w-full max-w-5xl px-6 py-5 max-md:px-4 max-md:py-3.5">
          <FactoryCard
            view={view}
            failed={machines.isError || machines.data === null}
            stale={!!view && machines.isError}
          />
        </div>
      ) : (
        <div className="page">
          <div className="empty">
            The Machines page is visible only to admins.
          </div>
        </div>
      )}
    </Shell>
  );
}
