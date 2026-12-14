import { Forward } from "lucide-react";
import { type ReactNode, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { useFrontDeskDesks } from "@/components/factory/DeskSelector";
import { useDrawers } from "@/components/factory/PhoneOverlay";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  Drawer,
  DrawerContent,
  DrawerDescription,
  DrawerTitle,
} from "@/components/ui/drawer";
import { MenuItem } from "@/components/ui/menu";
import { ApiError, apiService } from "@/lib/api";
import { useDashboardScope } from "@/lib/dashboard-scope";
import { type Approval, approvalsKey } from "@/lib/front-desk";
import { cn } from "@/lib/utils";

/** Undo stays as long as the Undo of Close and File as an issue (Approvals.tsx). */
const UNDO_MS = 5000;

/** Test-only: the factory-test login hands a card of its own desk to this target (the service's handOverTestTarget). */
const TEST_TARGET = { id: "test-teammate", name: "Test teammate" };

/** A desk id from a login: the user’s is "the user", everyone else's is their email, whose local part is their desk id. */
const deskOf = (login: string) => login.split("@")[0].toLowerCase();

/** Hand over in a card's ••• menu, for an admin: the card leaves his desk and waits on the one teammate he picks. A kind only
 * an admin decides shows the row greyed out with the reason the service gives. Returns the menu row and the dialog it opens
 * (a bottom drawer on a phone or tablet). */
export function useHandOverCard(
  a: Approval,
  rowClass?: string,
): { item: ReactNode; dialog: ReactNode } {
  const desks = useFrontDeskDesks().data;
  const [open, setOpen] = useState(false);
  // each opening starts with nobody picked; the same dialog stays through its close, so it leaves with its motion
  const [opening, setOpening] = useState(0);
  const tester = !!desks && deskOf(desks.viewer.login).endsWith("-test");
  if (!desks || (!desks.viewer.admin && !tester))
    return { item: null, dialog: null };
  const blocked = a.hand_over_blocked;
  const item = (
    <MenuItem
      disabled={!!blocked}
      onSelect={() => {
        setOpening((n) => n + 1);
        setOpen(true);
      }}
      className={cn("fd-menu-row", rowClass, blocked && "h-auto py-1.5")}
    >
      <span className="flex min-w-0 flex-1 flex-col">
        <span>Hand over to a teammate</span>
        {blocked ? (
          <span className="text-sm text-muted-foreground">{blocked}</span>
        ) : null}
      </span>
    </MenuItem>
  );
  const teammates = handOverTargets(desks.desks, desks.viewer.login);
  const dialog = blocked ? null : (
    <HandOverDialog
      key={`${a.id} ${opening}`}
      approval={a}
      open={open}
      onOpenChange={setOpen}
      teammates={teammates}
    />
  );
  return { item, dialog };
}

/** Who a viewer may hand a card to: every person's own desk but their own (never a further desk or a test account's, as the
 * service's testDesk), or, for the factory-test login, the test-only target alone. */
export function handOverTargets(
  desks: { id: string; name: string; owner?: string }[],
  login: string,
): { id: string; name: string }[] {
  const own = deskOf(login);
  if (own.endsWith("-test")) return [TEST_TARGET];
  return desks
    .filter(
      (d) =>
        d.id !== own &&
        !d.id.endsWith("-test") &&
        (!d.owner || d.owner === d.id),
    )
    .map((d) => ({ id: d.id, name: d.name }));
}

/** Who handed this card over to the viewer (their login), or undefined when it isn't theirs. */
export function handedTo(a: Approval, login?: string): string | undefined {
  const own = login && deskOf(login);
  if (!a.handed_by || !own || !a.shared_with?.some((t) => deskOf(t) === own))
    return undefined;
  return a.handed_by;
}

/** The line on a card handed over to its viewer: who handed it to them. */
export function HandedOverNote({ approval: a }: { approval: Approval }) {
  const desks = useFrontDeskDesks().data;
  const by = handedTo(a, desks?.viewer.login);
  if (!by) return null;
  const id = deskOf(by);
  const name =
    desks?.desks.find((d) => d.id === id)?.name ??
    id.charAt(0).toUpperCase() + id.slice(1);
  return (
    <Badge variant="outline" className="gap-1.5 self-start font-normal">
      <Forward className="h-3.5 w-3.5" aria-hidden="true" />
      {name} handed this to you
    </Badge>
  );
}

function HandOverDialog({
  approval: a,
  open,
  onOpenChange,
  teammates,
}: {
  approval: Approval;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  teammates: { id: string; name: string }[];
}) {
  const qc = useQueryClient();
  const scope = useDashboardScope();
  const drawer = useDrawers();
  const [picked, setPicked] = useState<{ id: string; name: string }>();
  const refresh = () =>
    void qc.invalidateQueries({ queryKey: [...scope.key, ...approvalsKey] });
  // the card leaves this page once it is handed over, so Undo can't rely on anything mounted on it
  const takeBack = () =>
    apiService
      .takeBackFrontDeskApproval(a.id)
      .then(refresh, () => toast("Couldn't take the card back. Try again."));
  const handOver = useMutation({
    mutationFn: (to: { id: string; name: string }) =>
      apiService.handOverFrontDeskApproval(a.id, to.id),
    onSuccess: (_, to) => {
      toast(`Handed to ${to.name}`, {
        duration: UNDO_MS,
        action: { label: "Undo", onClick: () => void takeBack() },
      });
      refresh();
      onOpenChange(false);
    },
    // a refusal (a kind that stays with an admin, a teammate who can't see the task) says why; anything else can be retried
    onError: (e) =>
      toast(
        e instanceof ApiError && e.status >= 400 && e.status < 500 && e.message
          ? e.message
          : "Couldn't hand this card over. Try again.",
      ),
  });
  const title = "Hand over this card";
  const description =
    "It leaves your desk and waits on them. Their answer counts for this card only.";
  const body = (
    <>
      <fieldset
        className={cn(
          // p-1 -m-1: room for the selected row ring inside the scroll box
          "-m-1 flex min-h-0 flex-col gap-1.5 overflow-y-auto p-1",
          drawer ? "max-h-[45dvh]" : "max-h-[50vh]",
        )}
        aria-label="Teammates"
      >
        {teammates.length === 0 ? (
          <p className="text-sm text-muted-foreground">
            No teammate has a desk yet.
          </p>
        ) : (
          teammates.map((t) => {
            const on = picked?.id === t.id;
            return (
              <Button
                key={t.id}
                type="button"
                variant={on ? "secondary" : "ghost"}
                aria-pressed={on}
                title={t.name}
                disabled={handOver.isPending}
                onClick={() => setPicked(t)}
                className="h-11 shrink-0 justify-between gap-3 rounded-xl px-3 text-base"
              >
                <span className="min-w-0 truncate">{t.name}</span>
                <span className="shrink-0 text-sm text-muted-foreground">
                  {on ? "Selected" : ""}
                </span>
              </Button>
            );
          })
        )}
      </fieldset>
      <div
        className={cn(
          "flex gap-2",
          drawer ? "flex-col-reverse" : "justify-end",
        )}
      >
        <Button
          type="button"
          variant="ghost"
          className={cn("rounded-full", drawer && "h-12")}
          onClick={() => onOpenChange(false)}
        >
          Cancel
        </Button>
        <Button
          type="button"
          title={picked ? `Hand over to ${picked.name}` : undefined}
          className={cn("min-w-0 max-w-full rounded-full", drawer && "h-12")}
          disabled={!picked || handOver.isPending}
          onClick={() => picked && handOver.mutate(picked)}
        >
          <span className="min-w-0 truncate">
            {picked ? `Hand over to ${picked.name}` : "Hand over"}
          </span>
        </Button>
      </div>
    </>
  );
  return drawer ? (
    <Drawer open={open} onOpenChange={onOpenChange}>
      <DrawerContent className="gap-4 px-[var(--phone-gutter)] pb-[max(1.5rem,env(safe-area-inset-bottom))]">
        <DrawerTitle className="pt-2 text-xl">{title}</DrawerTitle>
        <DrawerDescription className="text-base">
          {description}
        </DrawerDescription>
        {body}
      </DrawerContent>
    </Drawer>
  ) : (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-sm gap-4">
        <DialogTitle>{title}</DialogTitle>
        <DialogDescription>{description}</DialogDescription>
        {body}
      </DialogContent>
    </Dialog>
  );
}
