import { useMutation, useQueryClient } from "@tanstack/react-query";
import {
  Check,
  ChevronDown,
  ChevronRight,
  CircleAlert,
  Clock,
  LoaderCircle,
  TriangleAlert,
} from "lucide-react";
import { useRef, useState } from "react";
import { toast } from "sonner";
import { CountBadge } from "@/components/factory/CountBadge";
import { RoundButton } from "@/components/factory/FrontDeskPhone";
import { IconButton } from "@/components/factory/IconButton";
import { PhoneListDrawer } from "@/components/factory/PhoneListDrawer";
import { Button } from "@/components/ui/button";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { shortAgo } from "@/lib/ago";
import { apiService } from "@/lib/api";
import { useDashboardRead, useReadOnOpen } from "@/lib/dashboard-query";
import { useDashboardScope } from "@/lib/dashboard-scope";
import {
  type FactoryAlert,
  type FactoryAlertGroup,
  type FrontDeskAlerts,
  alertsKey,
} from "@/lib/front-desk";
import { cn } from "@/lib/utils";

export function useAlertsRead() {
  return useDashboardRead(alertsKey, (signal) =>
    apiService.getFrontDeskAlerts(signal),
  );
}

const statusIcon: Record<FactoryAlertGroup["status"], typeof Check | null> = {
  waiting: CircleAlert,
  investigating: LoaderCircle,
  starting: Clock,
  finished: Check,
  "": null,
};

/** One cause: what failed, what is being done about it, how long it has been open, its alerts folded, and Close. */
function AlertRow({
  group,
  now,
  onOpen,
}: {
  group: FactoryAlertGroup;
  now: number;
  onOpen: (url: string) => void;
}) {
  const scope = useDashboardScope();
  const qc = useQueryClient();
  const key = [...scope.key, ...alertsKey];
  // The row leaves at once; a failed close puts it back and says so.
  const close = useMutation({
    mutationKey: [...key, "close"],
    mutationFn: () => apiService.frontDeskAlertAction(group.alerts[0].id),
    onMutate: async () => {
      await qc.cancelQueries({ queryKey: key });
      const ids = new Set(group.alerts.map((a) => a.id));
      const removed =
        qc
          .getQueryData<FrontDeskAlerts>(key)
          ?.alerts.filter((a) => ids.has(a.id)) ?? [];
      qc.setQueryData<FrontDeskAlerts>(
        key,
        (d) =>
          d && {
            ...d,
            groups: d.groups.filter((g) => g.id !== group.id),
            alerts: d.alerts.filter((a) => !ids.has(a.id)),
          },
      );
      return removed;
    },
    onError: (e, _, removed) => {
      qc.setQueryData<FrontDeskAlerts>(key, (d) =>
        !d || d.groups.some((g) => g.id === group.id)
          ? d
          : {
              ...d,
              groups: [...d.groups, group],
              alerts: [...d.alerts, ...(removed ?? [])],
            },
      );
      toast.error(`Could not close the alert: ${e.message}`);
    },
    // only the last close refreshes, so a read can't bring back a row whose close is still on its way
    onSettled: () =>
      qc.isMutating({ mutationKey: [...key, "close"] }) === 1
        ? qc.invalidateQueries({ queryKey: key })
        : undefined,
  });
  const [opened, setOpened] = useState(false);
  const Icon = statusIcon[group.status];
  const waiting = group.status === "waiting";
  const target = group.card
    ? `/factory?card=${encodeURIComponent(group.card)}`
    : group.task
      ? `/factory?task=${encodeURIComponent(group.task)}`
      : "";
  const n = group.alerts.length;
  const Fold = opened ? ChevronDown : ChevronRight;
  // one height for every cause: the title and the line take one line each (the line stays when empty); opening the
  // row shows both in full with its alerts
  const clamp = opened ? "break-words" : "truncate";
  return (
    <Collapsible open={opened} onOpenChange={setOpened} className="fd-alert">
      <span
        className={cn(
          "fd-alert-icon",
          waiting
            ? "text-amber-600 dark:text-amber-400"
            : "text-muted-foreground",
        )}
      >
        {Icon ? (
          <Icon
            strokeWidth={1.5}
            className="size-[var(--fd-card-icon)]"
            aria-hidden
          />
        ) : null}
      </span>
      <div className="min-w-0 flex-1">
        <p
          dir="auto"
          title={group.title}
          className={cn("fd-alert-title", clamp)}
        >
          {group.title}
        </p>
        {group.line && target ? (
          <button
            type="button"
            dir="auto"
            title={group.line}
            onClick={() => onOpen(target)}
            className={cn(
              "fd-alert-line block w-full text-left underline underline-offset-2",
              clamp,
              waiting
                ? "text-amber-600 dark:text-amber-400"
                : "text-foreground/80",
            )}
          >
            {group.line}
          </button>
        ) : (
          <p
            dir="auto"
            title={group.line || undefined}
            className={cn("fd-alert-line text-muted-foreground", clamp)}
          >
            {group.line || "\u00a0"}
          </p>
        )}
        <div className="fd-alert-meta">
          <CollapsibleTrigger className="inline-flex min-w-0 items-center gap-1 hover:text-foreground">
            <span className="truncate">
              {n} {n === 1 ? "alert" : "alerts"} ·{" "}
              {shortAgo(group.raised_at, now)}
            </span>
            <Fold strokeWidth={1.5} className="size-3.5 shrink-0" aria-hidden />
          </CollapsibleTrigger>
          <Button
            variant="ghost"
            size="sm"
            onClick={() => close.mutate()}
            className="fd-alert-close"
          >
            Close
          </Button>
        </div>
        <CollapsibleContent className="fd-alert-members">
          {group.alerts.map((a) => (
            <p key={a.id} dir="auto" className="break-words">
              <span className="text-foreground/90">{a.label}</span>
              {a.detail ? ` · ${a.detail}` : ""}
            </p>
          ))}
        </CollapsibleContent>
      </div>
    </Collapsible>
  );
}

export function AlertList({
  groups,
  count,
  onOpen,
}: {
  groups: FactoryAlertGroup[];
  count: number;
  onOpen: (url: string) => void;
}) {
  const now = Date.now();
  return (
    <>
      <div className="fd-alert-header">
        <h2 className="font-medium">Alerts</h2>
        {groups.length ? (
          <span className="text-muted-foreground">
            {groups.length} {groups.length === 1 ? "cause" : "causes"} · {count}{" "}
            {count === 1 ? "alert" : "alerts"}
          </span>
        ) : null}
      </div>
      {groups.length ? (
        groups.map((g) => (
          <AlertRow key={g.id} group={g} now={now} onOpen={onOpen} />
        ))
      ) : (
        <div className="flex flex-col items-center gap-3 px-3 py-8 text-muted-foreground">
          <Check strokeWidth={1.5} className="size-6" aria-hidden />
          <p className="fd-alert-line">No open alerts</p>
        </div>
      )}
    </>
  );
}

function label(n: number) {
  return n ? `Alerts, ${n} open` : "Alerts";
}

/** The desktop title bar's alerts, with the list in a popover under the icon; no icon while none is open. */
export function DesktopAlerts({ onOpen }: { onOpen: (url: string) => void }) {
  const read = useAlertsRead().data;
  const [open, setOpen] = useState(false);
  useReadOnOpen(alertsKey, open);
  const groups = read?.groups ?? [];
  // an open list stays until it is closed, so closing the last cause shows No open alerts
  if (!groups.length && !open) return null;
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={<IconButton label={label(groups.length)} badged />}
      >
        <TriangleAlert strokeWidth={1.5} />
        <CountBadge n={groups.length} />
      </PopoverTrigger>
      <PopoverContent
        align="end"
        className="fd-menu max-h-[80vh] w-[var(--fd-notices)] overflow-y-auto p-1"
      >
        <AlertList
          groups={groups}
          count={read?.alerts.length ?? 0}
          onOpen={(url) => {
            setOpen(false);
            onOpen(url);
          }}
        />
      </PopoverContent>
    </Popover>
  );
}

/** The phone top bar's alerts, beside the bell, with the same list in a drawer; no icon while none is open. */
export function PhoneAlerts({ onOpen }: { onOpen: (url: string) => void }) {
  const read = useAlertsRead().data;
  const [open, setOpen] = useState(false);
  useReadOnOpen(alertsKey, open);
  const trigger = useRef<HTMLButtonElement>(null);
  const groups = read?.groups ?? [];
  // an open list stays until it is closed, so closing the last cause shows No open alerts
  if (!groups.length && !open) return null;
  return (
    <>
      <RoundButton
        ref={trigger}
        label={label(groups.length)}
        className="relative"
        onClick={() => setOpen(true)}
      >
        <TriangleAlert strokeWidth={1.5} className="text-amber-500" />
        <CountBadge n={groups.length} />
      </RoundButton>
      <PhoneListDrawer
        open={open}
        onOpenChange={setOpen}
        title="Alerts"
        finalFocus={() => trigger.current}
      >
        <AlertList
          groups={groups}
          count={read?.alerts.length ?? 0}
          onOpen={(url) => {
            setOpen(false);
            onOpen(url);
          }}
        />
      </PhoneListDrawer>
    </>
  );
}
