import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { apiService } from "@/lib/api";
import { useDashboardRead } from "@/lib/dashboard-query";
import { useDashboardScope } from "@/lib/dashboard-scope";
import { type DeskAccount, deskAccountsKey } from "@/lib/front-desk";
import { cn } from "@/lib/utils";
import {
  GROUP_BOX,
  GroupNote,
  GroupTitle,
  PopUpSelect,
} from "./settings/SettingsList";

/** A Claude account as the Desks picker offers it, in the order the router uses them. */
export type DeskChoice = { id: string; account: string; left: number | null };

const TOP = "Top of the list";

/** The account the router gives a new chat on the shared order (a guess for "now on"), as the router picks: the first at or under
 * its default threshold (98% used, so 2% or more left; the shown share is rounded), else the first with any left. */
const topOf = (choices: DeskChoice[]) =>
  (
    choices.find((c) => c.left === null || c.left >= 2) ??
    choices.find((c) => c.left === null || c.left > 0)
  )?.account ?? null;

const ownerName = (owner: string) =>
  owner ? `${owner[0].toUpperCase()}${owner.slice(1)}'s desk` : "";

/** What the router prefers for the desk now: its own pick once a Restart now applied it, else the shared order. */
const appliedOf = (d: DeskAccount) => (d.own ? d.applied : "");

/** Settings › AI subscriptions › Desks: which Claude account runs each desk. A pick is saved at once but changes nothing
 * until Restart now, which restarts the desk in the same chat on the picked account (desk_accounts.go). */
export function DeskAccounts({ choices }: { choices: DeskChoice[] }) {
  const q = useDashboardRead(deskAccountsKey, (signal) =>
    apiService.getDeskAccounts(signal),
  );
  const desks = q.data?.desks;
  if (!desks?.length && !q.isError) return null;
  return (
    <section aria-label="Desks" className="flex flex-col">
      <GroupTitle>Desks</GroupTitle>
      {q.isError ? (
        <p
          role="alert"
          className="px-4 pb-1.5 text-[length:var(--fd-text-sm)] text-red-400 max-md:text-[length:var(--phone-small)]"
        >
          {desks?.length
            ? "Desks may be out of date: the Factory can't be read right now."
            : "Desks unavailable: the Factory can't be read right now."}
        </p>
      ) : null}
      <div className={cn(GROUP_BOX, "empty:hidden")}>
        {desks?.map((d) => (
          <DeskLine key={d.desk} desk={d} choices={choices} />
        ))}
      </div>
      <GroupNote>
        Which Claude account each desk runs on. A new pick applies when the desk
        restarts, in the same chat.
      </GroupNote>
    </section>
  );
}

function DeskLine({
  desk,
  choices,
}: {
  desk: DeskAccount;
  choices: DeskChoice[];
}) {
  const qc = useQueryClient();
  const scope = useDashboardScope();
  const key = [...scope.key, ...deskAccountsKey];
  const [note, setNote] = useState<{ text: string; bad: boolean } | null>(null);
  const name = (id: string) => choices.find((c) => c.id === id)?.account ?? id;
  const top = topOf(choices);
  const applied = appliedOf(desk);
  const nowOn = applied
    ? name(applied)
    : top
      ? `${top} (top of the list)`
      : TOP;
  const pending = desk.chosen !== applied;

  // the pick shows at once; a failed save puts the old one back and says so
  const pick = useMutation({
    mutationFn: (account: string) =>
      apiService.setDeskAccount(desk.desk, account),
    onMutate: async (account) => {
      setNote(null);
      await qc.cancelQueries({ queryKey: key });
      const before = qc.getQueryData<{ desks: DeskAccount[] }>(key);
      if (before)
        qc.setQueryData(key, {
          desks: before.desks.map((x) =>
            x.desk === desk.desk ? { ...x, chosen: account } : x,
          ),
        });
      return before;
    },
    onError: (_e, _a, before) => {
      if (before) qc.setQueryData(key, before);
      setNote({ text: "Couldn't save the pick. Try again.", bad: true });
    },
    onSettled: () => void qc.invalidateQueries({ queryKey: key }),
  });
  const restart = useMutation({
    mutationFn: () => apiService.restartDesk(desk.desk),
    onMutate: () => setNote(null),
    onSuccess: ({ restarted }) =>
      setNote({
        text: restarted
          ? "Restarting · back within a minute, same chat"
          : "Saved · it switches when the desk next starts",
        bad: false,
      }),
    onError: () =>
      setNote({
        text: "It didn't restart. Reload and try again.",
        bad: true,
      }),
    onSettled: () => void qc.invalidateQueries({ queryKey: key }),
  });
  const busy = pick.isPending || restart.isPending;

  const sub = [ownerName(desk.owner), `now on ${nowOn}`]
    .filter(Boolean)
    .join(" · ");

  return (
    <div
      data-row
      className="flex min-h-14 items-center gap-3 px-4 py-2 max-md:flex-col max-md:items-stretch max-md:gap-2"
    >
      <div className="flex min-w-0 flex-1 flex-col">
        <span
          title={desk.name}
          className="truncate text-[length:var(--fd-t-15)] max-md:text-[length:var(--phone-ui)]"
        >
          {desk.name}
        </span>
        <span
          role="status"
          title={note?.text ?? sub}
          className={cn(
            "truncate text-[length:var(--fd-text-sm)] text-muted-foreground max-md:text-[length:var(--phone-small)]",
            note?.bad && "text-red-400",
          )}
        >
          {note?.text ?? (pending ? `${sub} · switches on next restart` : sub)}
        </span>
      </div>
      <div className="flex shrink-0 items-center gap-2 max-md:flex-wrap max-md:justify-end">
        {pending && !(note && !note.bad) ? (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={busy}
            className="text-primary"
            onClick={() => restart.mutate()}
          >
            {restart.isPending ? "Restarting…" : "Restart now"}
          </Button>
        ) : null}
        <PopUpSelect
          label={`Account for ${desk.name}`}
          value={desk.chosen}
          disabled={busy}
          onPick={(v) => pick.mutate(v)}
          className="w-64 max-md:w-full"
          options={[
            ["", top ? `${TOP} · today ${top}` : TOP] as const,
            ...choices.map(
              (c) =>
                [
                  c.id,
                  c.left === null
                    ? c.account
                    : `${c.account} · ${c.left}% left`,
                ] as const,
            ),
          ]}
        />
      </div>
    </div>
  );
}

/** For tests. */
export const topOfForTest = topOf;
