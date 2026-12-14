import { useEffect, useRef, useState } from "react";
import {
  CHAT_FILTERS,
  filterShows,
  lineFilter,
  noMoreLabel,
  useChatFilters,
} from "@/lib/chat-filters";
import { summaryStates } from "@/lib/thread-state";
import { type ChatItem, listedTasks, type Task } from "@/lib/front-desk";
import {
  CARDS_IN_APPROVALS,
  CLEANUP,
  FOLD_SENTENCE,
  type PanelOptions,
} from "@/lib/front-desk-layout";
import { updateDraft } from "@/lib/front-desk-draft";
import { useStaff } from "@/lib/staff";
import { OpenFiles } from "@/lib/posted-files";
import { cn } from "@/lib/utils";
import { useAgent } from "../Agent";
import { CatchupRow } from "../ChatRun";
import {
  OpenPanesPill,
  paneTab,
  PhoneSideChat,
  PhoneSwitcher,
  phonePanes,
} from "../DesktopShell";
import { useMediaViewer, viewerItems } from "../MediaViewer";
import {
  CardOnce,
  ChatConversation,
  MainComposer,
  PhoneNote,
  startedRows,
} from "../FrontDesk";
import { OpenNote } from "../MessageMarkdown";
import { finished, working } from "../TaskFilter";
import { useMainVoice } from "../useVoiceCall";
import type { PanelContext } from "./context";

export function Chat({
  ctx,
  options,
}: {
  ctx: PanelContext;
  options: PanelOptions;
}) {
  const {
    filesOpener,
    approvals,
    phoneChat,
    renderSlot,
    openNote,
    chat,
    chatShown,
    retry,
    openInPage,
    desk,
    viewer,
    textarea,
    setPhoneChat,
    phoneList,
    newSideChat,
    wide,
    sideRunning,
    sideShown,
    setSideShown,
    sides,
    panes,
    closePane,
    phoneSide,
    setPhoneSide,
    nameSideChat,
    phoneNote,
    setPhoneNote,
  } = ctx;
  // the phone's switcher over the side chats, files and notes open beside the chat
  const [switcher, setSwitcher] = useState(false);
  const view = useMediaViewer();
  const shownPanes = phonePanes(panes);
  const sideChats = panes.filter((p) => p.kind === "side");
  const shownSide =
    sideChats.find((p) => p.kind === "side" && p.chat === phoneSide) ?? null;
  // the switcher closes with the last pane, so a new side chat never opens under it
  const anyShown = shownPanes.length > 0;
  useEffect(() => {
    if (!anyShown) setSwitcher(false);
  }, [anyShown]);
  const { deskId, chatDown, reconnecting, setSent } = chat;
  const composerShown = !(!wide && phoneList && ctx.phonePage === "inbox");
  const mainVoice = useMainVoice(
    deskId,
    () => setPhoneChat(true),
    composerShown,
  );
  const { voice } = mainVoice;
  // the catch-up row goes once its own call is live; a call that fails to start leaves it, to try again, and another
  // call leaves it alone
  // (hearing marks the call Hear it started until it is live or back to idle; the effect runs only as the call's phase
  // changes)
  const phase = voice.state.phase;
  const hearing = useRef(false);
  const dismiss = useRef(ctx.dismissCatchup);
  dismiss.current = ctx.dismissCatchup;
  useEffect(() => {
    if (!hearing.current || (phase !== "live" && phase !== "idle")) return;
    hearing.current = false;
    if (phase === "live") dismiss.current();
  }, [phase]);
  const [agent] = useAgent(useStaff()?.email);
  // the filter list, where the person's layout has it, picks the whole chat's lines by their task
  const filters = useChatFilters(useStaff()?.email.toLowerCase().trim() ?? "");
  const filterOf = lineFilter(
    ctx.allTasks,
    ctx.cardTasks,
    summaryStates(ctx.chat.conv.data?.pages ?? []),
  );
  // only while its controls are on the page (in the task list) and the tasks it reads have loaded
  const show =
    ctx.has("filters") && ctx.has("tasks") && ctx.tasksLoaded && !ctx.tasksDown
      ? (it: ChatItem) => filterShows(it, filters.on, filterOf)
      : undefined;
  return (
    <>
      <div
        className={cn(
          "fd-voice-hide min-h-0 flex-1 flex-col",
          phoneChat ? "flex" : "hidden md:flex",
        )}
      >
        {renderSlot("main-header")}
        <OpenNote.Provider value={openNote}>
          <OpenFiles.Provider value={filesOpener}>
            <CardOnce.Provider value={ctx.has("cards") && ctx.has("tasks")}>
              <ChatConversation
                chat={chat}
                reportId={ctx.reportId}
                catchup={
                  ctx.catchup ? (
                    <CatchupRow
                      agent={agent}
                      update={ctx.catchup}
                      ready={
                        composerShown &&
                        voice.ready &&
                        voice.state.phase === "idle"
                      }
                      onHear={() => {
                        hearing.current = true;
                        mainVoice.hearCatchup();
                      }}
                      onDismiss={ctx.dismissCatchup}
                    />
                  ) : undefined
                }
                empty={
                  ctx.wide && !ctx.otherDesk
                    ? {
                        counts: ctx.tasksLoaded
                          ? emptyCounts(ctx.tasks, ctx.cardTasks, ctx.own)
                          : undefined,
                        suggest: (text) => {
                          updateDraft(ctx.desk.id, (d) => ({ ...d, text }));
                          const box = ctx.textarea.current;
                          box?.focus();
                          box?.setSelectionRange(text.length, text.length);
                        },
                      }
                    : undefined
                }
                started={
                  ctx.wide
                    ? (ids) => {
                        // the desk's own tasks: taskRows would drop another desk's and leave an empty gap
                        const rows = startedRows(ids, ctx.tasks);
                        return rows.length ? (
                          <div className="-mx-2 mt-3">{ctx.taskRows(rows)}</div>
                        ) : null;
                      }
                    : undefined
                }
                foldSentence={options[FOLD_SENTENCE] === true}
                shown={chatShown}
                onRetry={retry}
                openInPage={openInPage}
                show={show}
                filtered={
                  show && CHAT_FILTERS.some((f) => !filters.on(f.key))
                    ? {
                        noMore: noMoreLabel(filters.on),
                        key: CHAT_FILTERS.filter((f) => filters.on(f.key))
                          .map((f) => f.key)
                          .join(),
                      }
                    : undefined
                }
                onShowAll={
                  options[CLEANUP] === true && ctx.cleanup?.on
                    ? () => ctx.cleanup?.set(false)
                    : undefined
                }
                openApproval={
                  options[CARDS_IN_APPROVALS] === true && ctx.has("cards")
                    ? ctx.openApproval
                    : undefined
                }
              />
            </CardOnce.Provider>
          </OpenFiles.Provider>
        </OpenNote.Provider>
      </div>
      {composerShown ? (
        <OpenFiles.Provider value={filesOpener}>
          <MainComposer
            mainVoice={mainVoice}
            cleanup={options[CLEANUP] === true ? ctx.cleanup : undefined}
            textarea={textarea}
            waiting={chat.queued}
            busy={chat.busy}
            deskId={deskId}
            desk={desk}
            viewer={viewer}
            down={chatDown}
            reconnecting={reconnecting}
            onSent={setSent}
            onOpenChat={() => setPhoneChat(true)}
            floating={phoneList}
            onSideChat={newSideChat}
            sideChat={
              !wide && shownPanes.length ? (
                <OpenPanesPill
                  panes={shownPanes}
                  onOpen={() => setSwitcher(true)}
                />
              ) : undefined
            }
          />
        </OpenFiles.Provider>
      ) : null}
      {!wide && phoneNote ? (
        <PhoneNote path={phoneNote} onClose={() => setPhoneNote(null)} />
      ) : null}
      {wide ? null : (
        <>
          <PhoneSwitcher
            open={switcher && shownPanes.length > 0}
            onOpenChange={setSwitcher}
            panes={shownPanes}
            onPick={(p) => {
              setSwitcher(false);
              if (p.kind === "side") {
                setPhoneSide(p.chat);
                setSideShown(true);
              } else if (p.kind === "file") view(viewerItems(p.files.files), 0);
              else if (p.kind === "note") setPhoneNote(p.path);
            }}
            onClose={(p) => closePane(p.id)}
          />
          <PhoneSideChat
            open={sideRunning && sideShown}
            onOpenChange={setSideShown}
            title={(shownSide && paneTab(shownSide).label) || "Side chat"}
            place={
              sideChats.length > 1 && shownSide
                ? `${sideChats.indexOf(shownSide) + 1} of ${sideChats.length}`
                : undefined
            }
            store={sides}
            chat={phoneSide}
            onSend={nameSideChat}
          />
        </>
      )}
    </>
  );
}

/** The empty chat's counts: the list header's, over the person's open tasks whatever the list's search. */
export function emptyCounts(
  tasks: Task[],
  cardTasks: ReadonlySet<string>,
  own?: (t: Task) => boolean,
) {
  const open = listedTasks(tasks, "", own).filter((t) => !finished(t));
  return {
    need: open.filter((t) => cardTasks.has(t.id)).length,
    busy: open.filter(working).length,
  };
}
