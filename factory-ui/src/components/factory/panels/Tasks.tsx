import { Toggle } from "@ui-sdk/react/toggle";
import { LoaderCircle, Search, Unplug } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { BACKEND_UPDATING_MESSAGE } from "@/lib/api-error";
import { useFolder } from "@/lib/folders";
import {
  HIDE_READ_DONE,
  type PanelOptions,
  DEFAULT_LAYOUT,
  PROGRESS_VIEW,
  stringOption,
  withOption,
} from "@/lib/front-desk-layout";
import {
  useFrontDeskLayoutState,
  useSaveFrontDeskLayout,
} from "@/lib/use-front-desk-layout";
import { cn } from "@/lib/utils";
import { deskTitle, type Task } from "@/lib/front-desk";
import { taskRead, useReadTasks } from "@/lib/read-tasks";
import { useStaff } from "@/lib/staff";
import { PhoneInbox } from "../Approvals";
import { DeskPickerItems, pickDesk, useCurrentDesk } from "../DeskSelector";
import {
  DeskPicker,
  DoneFolder,
  DoneTasks,
  ListCounts,
  WhoActsGroups,
} from "../DesktopShell";
import { TaskList, Unavailable } from "../FrontDesk";
import { PhonePills } from "../FrontDeskPhone";
import { finished } from "../TaskFilter";
import { TaskTools } from "../TaskRow";
import { IconButton } from "../Toolbar";
import type { PanelContext } from "./context";

/** Whether this person's Progress shows cards rather than a list, and a way to keep a new choice in their layout; it keeps
 * nothing until their layout is read, so the page's fallback never overwrites what they stored. */
function useProgressCards(): [boolean, (cards: boolean) => void] {
  const { saved, pending, failed } = useFrontDeskLayoutState();
  const login = useCurrentDesk().data?.viewer.login;
  const fallback = DEFAULT_LAYOUT;
  const { save } = useSaveFrontDeskLayout(fallback);
  const cards =
    stringOption(saved ?? fallback, "tasks", PROGRESS_VIEW) === "cards";
  const keep = (next: boolean) => {
    if (!pending && !failed && login !== undefined && next !== cards)
      save((current) =>
        withOption(current, "tasks", PROGRESS_VIEW, next ? "cards" : "list"),
      );
  };
  return [cards, keep];
}

function ViewSwitch({
  cards,
  onChange,
}: {
  cards: boolean;
  onChange: (cards: boolean) => void;
}) {
  return (
    <fieldset
      aria-label="Progress view"
      className="flex shrink-0 rounded-full bg-accent/60 p-0.5 text-[length:var(--fd-text-xs)] max-md:text-[length:var(--phone-ui)]"
    >
      {([false, true] as const).map((on) => (
        <Toggle
          key={String(on)}
          pressed={cards === on}
          onPressedChange={() => onChange(on)}
          className={cn(
            "fd-press rounded-full px-2.5 py-0.5 max-md:min-h-[var(--phone-btn)] max-md:px-4",
            cards === on
              ? "bg-background font-medium text-foreground"
              : "text-muted-foreground hover:text-foreground",
          )}
        >
          {on ? "Cards" : "List"}
        </Toggle>
      ))}
    </fieldset>
  );
}

export function Tasks({
  ctx,
  options,
}: {
  ctx: PanelContext;
  options: PanelOptions;
}) {
  const {
    placement,
    renderSlot,
    desk,
    viewer,
    allDesks,
    query,
    setQuery,
    phonePage,
    initialCard,
    approvals,
    toChat,
    toProgress,
    setPhoneFilter,
    requestChanges,
    searchInput,
    phoneFilter,
    tasksUpdating,
    tasksDown,
    filtering,
    taskRows,
    own,
    phoneTasks,
    tasksLoaded,
    filteredOpen,
    filteredDone,
    doneCount,
    doneExact,
    doneTotal,
    retry,
  } = ctx;
  // done tasks the person has read are out of sight unless they choose to see them, where their layout says so;
  // a search finds them all, and a linked task stays visible even if it would normally be hidden
  const who = useStaff()?.email.toLowerCase().trim() ?? "";
  const read = useReadTasks(who);
  const [showRead, keepShowRead] = useFolder(who, "Read done tasks");
  const hidesRead = options[HIDE_READ_DONE] === true && !showRead && !filtering;
  const unread = (t: Task) => !taskRead(read, t);
  const linked = ctx.progressTask;
  const linkedRow = useRef<HTMLDivElement>(null);
  const progressShown = ctx.progressShown;
  const taskJump = ctx.taskJump;
  const linkedId = linked?.id;
  useEffect(() => {
    if (!linkedId || !progressShown) return;
    const row = linkedRow.current;
    if (!row) return;
    let highlight: Animation | undefined;
    const frame = requestAnimationFrame(() => {
      row.scrollIntoView({ block: "nearest" });
      highlight = row.animate(
        [
          {
            backgroundColor: "var(--sidebar-accent)",
            outlineColor: "var(--ring)",
          },
          { backgroundColor: "transparent", outlineColor: "transparent" },
        ],
        { duration: 2000, easing: "ease-out" },
      );
    });
    return () => {
      cancelAnimationFrame(frame);
      highlight?.cancel();
    };
  }, [linkedId, progressShown, taskJump]);
  const withoutLinked = (rows: Task[]) =>
    rows.filter((task) => task.id !== linkedId);
  const [cards, setCards] = useProgressCards();
  const rows = (tasks: Task[]) => taskRows(withoutLinked(tasks), cards);
  const doneRows = (tasks: Task[]) =>
    rows(hidesRead ? tasks.filter(unread) : tasks);
  const linkedResult = linked ? (
    <div
      ref={linkedRow}
      className="mx-2 scroll-m-2 rounded-md outline outline-transparent"
    >
      <TaskList
        tasks={[linked]}
        onSelect={ctx.askAboutTask}
        waiting={ctx.waiting}
        cards={cards}
        onOpenCard={ctx.openTaskCard}
      />
    </div>
  ) : null;
  const readSwitch =
    options[HIDE_READ_DONE] === true && !filtering ? (
      <Toggle
        pressed={!!showRead}
        onPressedChange={keepShowRead}
        className="fd-press mx-4 my-1 rounded-md px-2 py-0.5 text-[length:var(--fd-text-xs)] text-muted-foreground hover:bg-accent/40 hover:text-foreground max-md:mx-[var(--phone-gutter)] max-md:min-h-[var(--phone-btn)] max-md:text-[length:var(--phone-ui)]"
      >
        {showRead ? "Hide read done tasks" : "Show read done tasks"}
      </Toggle>
    ) : null;
  // the desktop search sits behind its icon in the list header, open while it holds words
  const [searchOpen, setSearchOpen] = useState(false);
  const searching = searchOpen || query !== "";
  const deskSearch = useRef<HTMLInputElement>(null);
  useEffect(() => {
    if (searchOpen) deskSearch.current?.focus();
  }, [searchOpen]);
  // a search kept from before (the list reopened) stays open once emptied, so its focused box doesn't vanish; only the
  // icon closes it
  useEffect(() => {
    if (query !== "") setSearchOpen(true);
  }, [query]);
  const noMatches = (
    <p className="px-4 py-3 text-sm text-muted-foreground">No matching tasks</p>
  );
  // a search covers every desk's tasks, so while it runs every folder with an open task keeps its fold
  const present = filtering
    ? ctx.tasks.filter((t) => !finished(t))
    : filteredOpen;
  const needsYou = (t: Task) => ctx.cardTasks.has(t.id);
  const openRows = (
    <WhoActsGroups
      tasks={withoutLinked(filteredOpen)}
      needsYou={needsYou}
      present={present}
      taskList={rows}
    />
  );
  // what Progress shows when the tasks can't be read
  const list = tasksUpdating ? (
    <Unavailable
      icon={LoaderCircle}
      title={BACKEND_UPDATING_MESSAGE}
      text="A new version is going live. This page reloads on its own."
      className="items-start px-4 py-6 text-left"
    />
  ) : tasksDown ? (
    <Unavailable
      icon={Unplug}
      title="Factory unavailable"
      text="Tasks"
      onRetry={retry}
      className="items-start px-4 py-6 text-left"
    />
  ) : null;
  // the task folders stay mounted while filtering, so rows that stop matching still animate out
  // (open cards live in the chat and the Approvals panel)
  const folders = (
    <>
      {tasksLoaded ? (
        <>
          {filtering && !filteredOpen.length && !doneCount ? noMatches : null}
          {openRows}
          <DoneFolder
            count={hidesRead ? filteredDone.filter(unread).length : doneCount}
            total={doneTotal}
            exact={doneExact}
            taskList={doneRows}
            own={own}
            tasks={filtering || hidesRead ? filteredDone : undefined}
          />
          {readSwitch}
        </>
      ) : null}
    </>
  );

  if (placement === "phone") {
    return phonePage === "inbox" ? (
      <PhoneInbox
        key={initialCard ?? ""}
        fileFeedback={ctx.cardBox}
        approvals={approvals}
        initialCard={initialCard}
        viewer={viewer.login}
        onClose={toChat}
        onProgress={() => {
          toProgress();
          setPhoneFilter("open");
        }}
        onRequestChanges={requestChanges}
      />
    ) : (
      <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain pb-[calc(var(--phone-input)+max(1.25rem,env(safe-area-inset-bottom))+2rem)] md:hidden">
        {renderSlot("left-header", "phone")}
        <TaskTools
          query={query}
          onQuery={setQuery}
          inputRef={searchInput}
          className="px-[var(--phone-gutter)] pt-3"
        />
        <div className="flex justify-end px-[var(--phone-gutter)] pt-2">
          <ViewSwitch cards={cards} onChange={setCards} />
        </div>
        <PhonePills
          value={phoneFilter}
          onChange={setPhoneFilter}
          desks={allDesks}
          desk={desk}
          admin={viewer.admin}
          viewer={viewer.login}
        />
        {linkedResult}
        {tasksUpdating || tasksDown ? (
          list
        ) : phoneFilter === "done" && filtering ? (
          rows(phoneTasks)
        ) : phoneFilter === "done" ? (
          <>
            {hidesRead ? (
              doneRows(filteredDone)
            ) : (
              <DoneTasks
                count={doneCount}
                exact={doneExact}
                total={doneTotal}
                taskList={doneRows}
                own={own}
              />
            )}
            {readSwitch}
          </>
        ) : (
          <WhoActsGroups
            tasks={withoutLinked(phoneTasks)}
            needsYou={needsYou}
            present={present}
            taskList={rows}
          />
        )}
        {filtering && !phoneTasks.length ? noMatches : null}
      </div>
    );
  }

  const picker = viewer.admin ? (
    <DeskPicker name={deskTitle(desk, viewer.login)}>
      <DeskPickerItems
        desks={allDesks}
        selected={desk}
        viewer={viewer.login}
        onSelect={pickDesk}
      />
    </DeskPicker>
  ) : null;
  return (
    <>
      <div className="flex flex-col gap-2">
        {renderSlot("left-header", placement)}
        <ListCounts
          tasks={filteredOpen}
          needsYou={(t) => ctx.cardTasks.has(t.id)}
          lead={picker}
        >
          <ViewSwitch cards={cards} onChange={setCards} />
          <IconButton
            label="Search tasks"
            aria-expanded={searching}
            onClick={() => {
              setSearchOpen(!searching);
              if (searching) setQuery("");
            }}
          >
            <Search strokeWidth={1.5} />
          </IconButton>
        </ListCounts>
        {searching ? (
          <TaskTools query={query} onQuery={setQuery} inputRef={deskSearch} />
        ) : null}
      </div>
      <div className="flex flex-col gap-2">
        {linkedResult}
        {list ?? folders}
      </div>
    </>
  );
}
