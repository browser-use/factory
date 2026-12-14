import {
  ArrowBendDownRight,
  ArrowDown,
  ArrowUp,
  CloudSlash,
  DotsThree,
  PencilSimple,
  Queue,
  Trash,
} from "@phosphor-icons/react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import {
  Drawer,
  DrawerContent,
  DrawerHeader,
  DrawerTitle,
} from "@/components/ui/drawer";
import { Menu, MenuContent, MenuItem, MenuTrigger } from "@/components/ui/menu";
import { useMedia } from "@/lib/use-media";
import { apiService, type QueuedChange } from "@/lib/api";
import { refreshNewest } from "@/lib/chat-newest";
import { useDashboardScope } from "@/lib/dashboard-scope";
import { type ChatItem, conversationKey } from "@/lib/front-desk";
import { cn } from "@/lib/utils";

/**
 * Messages sent with ⌘↵ that wait for Front desk's turn to end, in the order they go: a tray on top of the composer,
 * one row each with Steer (send it now), delete, and a menu to edit or move it. A change shows at once and stays until
 * the service's list is read again; a failed one leaves the row as the service has it and says why.
 */
export function QueueTray({
  items,
  sending,
  deskId,
}: {
  items: ChatItem[];
  /** Queued messages still on their way to the service: shown at once, without actions until they arrive. */
  sending: TraySending[];
  deskId?: string;
}) {
  const scope = useDashboardScope();
  const qc = useQueryClient();
  const change = useMutation({
    mutationFn: ({ id, how }: TrayChange) =>
      apiService.changeQueuedMessage(id, how, deskId),
    // said in a toast too, since a message that went to Front desk meanwhile takes its row, and maybe the tray, with it
    onError: (e) =>
      toast.error(`Couldn't change the queued message: ${e.message}`),
    onSettled: () =>
      refreshNewest(qc, [...scope.key, ...conversationKey, deskId]),
  });
  const shown = change.isPending ? changed(items, change.variables) : items;
  const rows = [
    ...shown.map((item) => ({ item, arriving: false, held: false })),
    // a queued message on its way; once the service has it, its own row takes over (also when the stream brings that
    // row before the service's answer)
    ...sending
      .filter(
        (m) =>
          // one sent offline is no queued message: its row stays until its send ends
          m.held ||
          !items.some(
            (it) =>
              it.text === m.text &&
              Date.parse(it.at) >= Date.parse(m.at) - 5_000,
          ),
      )
      .map((m) => ({
        item: {
          id: `sending-${m.at}`,
          at: m.at,
          sender: "",
          role: "user" as const,
          text: m.text,
        },
        arriving: true,
        held: !!m.held,
      })),
  ];
  return (
    <div className="relative mx-5 -mb-4 rounded-t-2xl border border-b-0 border-border bg-[color-mix(in_oklab,var(--fd-composer,var(--muted))_82%,black)] px-2 pb-4 pt-1 max-md:mx-3">
      {rows.map(({ item: it, arriving, held }, i) => (
        <QueueRow
          key={it.id}
          item={it}
          held={held}
          first={i === 0}
          last={i === shown.length - 1 || arriving}
          busy={change.isPending || arriving}
          onChange={(how, failed) =>
            change.mutate(
              { id: it.id, how, order: shown.map((x) => x.id) },
              { onError: failed },
            )
          }
        />
      ))}
      {change.error ? (
        <p role="status" className="px-2 pb-1 text-xs text-destructive">
          {change.error.message}
        </p>
      ) : null}
    </div>
  );
}

/** A queued message on its way to the service; `held`: sent while offline, it goes once the browser is back online. */
export type TraySending = { text: string; at: string; held?: boolean };

/** A change to one queued message, and the tray's order when it was made. */
type TrayChange = { id: string; how: QueuedChange; order: string[] };

/** The tray as it will be once the service has made the change. A move is made only while the rows it was pressed on
 * keep their order (a message queued since doesn't count), since a list read after the service moved it already has it
 * moved. */
function changed(items: ChatItem[], c: TrayChange | undefined): ChatItem[] {
  if (!c) return items;
  const { id, how } = c;
  if (how === "delete" || how === "steer")
    return items.filter((it) => it.id !== id);
  if (typeof how === "object")
    return items.map((it) => (it.id === id ? { ...it, text: how.text } : it));
  const still = items
    .filter((it) => c.order.includes(it.id))
    .map((it) => it.id);
  if (still.join() !== c.order.filter((x) => still.includes(x)).join())
    return items;
  const i = items.findIndex((it) => it.id === id);
  const j = how === "up" ? i - 1 : i + 1;
  if (i < 0 || j < 0 || j >= items.length) return items;
  const next = [...items];
  [next[i], next[j]] = [next[j], next[i]];
  return next;
}

function QueueRow({
  item,
  held,
  first,
  last,
  busy,
  onChange,
}: {
  item: ChatItem;
  /** Sent while offline: no actions, and it says it goes once the browser is back online. */
  held?: boolean;
  first: boolean;
  last: boolean;
  busy: boolean;
  /** `failed` runs if the service refuses the change. */
  onChange: (how: QueuedChange, failed?: () => void) => void;
}) {
  const touch = useMedia("(any-pointer: coarse)");
  const [editing, setEditing] = useState<string | null>(null);
  const [menu, setMenu] = useState(false);
  const touchTrigger = useRef<HTMLButtonElement>(null);
  const save = () => {
    if (!editing?.trim()) return;
    // the new text shows at once; a refused edit opens again with it
    const text = editing;
    onChange({ text }, () => setEditing(text));
    setEditing(null);
  };
  const actions: [string, typeof ArrowUp, QueuedChange | "edit"][] = [
    ["Edit", PencilSimple, "edit"],
    ...(first
      ? []
      : [["Move up", ArrowUp, "up"] as [string, typeof ArrowUp, QueuedChange]]),
    ...(last
      ? []
      : [
          ["Move down", ArrowDown, "down"] as [
            string,
            typeof ArrowUp,
            QueuedChange,
          ],
        ]),
  ];
  const act = (how: QueuedChange | "edit") => {
    setMenu(false);
    if (busy) return;
    if (how === "edit") setEditing(item.text);
    else onChange(how);
  };
  const icon =
    "size-8 shrink-0 rounded-lg text-muted-foreground max-md:size-9 [&_svg]:size-4";
  if (held)
    return (
      <div
        data-offline-queue
        className="flex h-11 items-center gap-2 border-border/60 px-2 [&+&]:border-t"
      >
        <CloudSlash
          aria-hidden="true"
          className="size-4 shrink-0 text-muted-foreground"
        />
        <span className="min-w-0 flex-1 truncate text-[length:var(--fd-text-body)] max-md:text-[length:var(--phone-body)]">
          {item.text}
        </span>
        <span className="shrink-0 text-xs text-muted-foreground">
          Sends when online
        </span>
      </div>
    );
  return (
    <div
      data-queued={item.id}
      className="flex h-11 items-center gap-2 border-border/60 pl-2 [&+&]:border-t"
    >
      <Queue
        aria-hidden="true"
        className="size-4 shrink-0 text-muted-foreground"
      />
      {editing !== null ? (
        // not a form: the tray sits inside the composer's form, and forms do not nest
        <div className="flex min-w-0 flex-1 items-center gap-1">
          <input
            // biome-ignore lint/a11y/noAutofocus: opened by pressing Edit, which expects the cursor in the text
            autoFocus
            aria-label="Edit queued message"
            value={editing}
            onChange={(e) => setEditing(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Escape") setEditing(null);
              if (e.key === "Enter" && !e.nativeEvent.isComposing) {
                e.preventDefault();
                save();
              }
            }}
            className="h-8 min-w-0 flex-1 rounded-md border border-ring bg-transparent px-2 text-[length:var(--fd-text-body)] outline-none max-md:text-base"
          />
          <Button
            type="button"
            variant="ghost"
            size="sm"
            onClick={() => setEditing(null)}
          >
            Cancel
          </Button>
          <Button
            type="button"
            size="sm"
            className="rounded-full"
            disabled={!editing.trim() || busy}
            onClick={save}
          >
            Save
          </Button>
        </div>
      ) : (
        <>
          <span className="min-w-0 flex-1 truncate text-[length:var(--fd-text-body)] max-md:text-[length:var(--phone-body)]">
            {item.text}
          </span>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={busy}
            onClick={() => onChange("steer")}
            aria-label="Steer: send now"
            className="h-8 shrink-0 gap-1.5 px-2.5 text-[length:var(--fd-text-body)] font-normal text-muted-foreground max-md:size-9 max-md:px-0"
          >
            <ArrowBendDownRight className="size-4" />
            <span className="max-md:hidden">Steer</span>
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            disabled={busy}
            aria-label="Delete queued message"
            onClick={() => onChange("delete")}
            className={icon}
          >
            <Trash />
          </Button>
          {touch ? (
            <>
              <Button
                ref={touchTrigger}
                type="button"
                variant="ghost"
                size="icon"
                aria-label="More"
                disabled={busy}
                onClick={() => setMenu(true)}
                className={icon}
              >
                <DotsThree weight="bold" />
              </Button>
              <Drawer open={menu} onOpenChange={setMenu}>
                <DrawerContent finalFocus={() => touchTrigger.current}>
                  <DrawerHeader className="pb-1 text-left">
                    <DrawerTitle className="truncate text-sm font-normal text-muted-foreground">
                      {item.text}
                    </DrawerTitle>
                  </DrawerHeader>
                  <div className="flex flex-col px-4 pb-[max(1.5rem,env(safe-area-inset-bottom))]">
                    {actions.map(([label, Icon, how]) => (
                      <button
                        key={label}
                        type="button"
                        onClick={() => act(how)}
                        className="flex items-center gap-3.5 px-2 py-3 text-left text-[length:var(--fd-t-17)] [&+&]:border-t [&+&]:border-border"
                      >
                        <span className="flex size-9 items-center justify-center rounded-full bg-muted">
                          <Icon className="size-[18px]" />
                        </span>
                        {label}
                      </button>
                    ))}
                  </div>
                </DrawerContent>
              </Drawer>
            </>
          ) : (
            <Menu open={menu} onOpenChange={setMenu}>
              <MenuTrigger
                disabled={busy}
                render={
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon"
                    aria-label="More"
                    className={cn(icon, menu && "bg-accent text-foreground")}
                  />
                }
              >
                <DotsThree weight="bold" />
              </MenuTrigger>
              <MenuContent align="end" side="top" className="w-44">
                {actions.map(([label, Icon, how]) => (
                  <MenuItem key={label} onSelect={() => act(how)}>
                    <Icon className="size-4" />
                    {label}
                  </MenuItem>
                ))}
              </MenuContent>
            </Menu>
          )}
        </>
      )}
    </div>
  );
}
