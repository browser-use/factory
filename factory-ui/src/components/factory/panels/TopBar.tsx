import { Toggle } from "@ui-sdk/react/toggle";
import { BrushCleaning, ListChecks, ListCollapse, Menu } from "lucide-react";
import { useState } from "react";
import { DrawerTrigger } from "@/components/ui/drawer";
import { type PanelOptions, TOKEN_METER } from "@/lib/front-desk-layout";
import { deskName } from "@/lib/front-desk";
import { ActivitySubtitle, PhoneTokenMeter, TokenMeter } from "../TokenMeter";
import { ApprovalsButton, PhoneCardChat, useWaitingOnYou } from "../Approvals";
import { ExplainersButton, PhoneExplainers } from "../Explainers";
import { PhoneChatButton } from "../ChatPill";
import { CountBadge } from "../CountBadge";
import { resolveDesks } from "../DeskSelector";
import { ChatTitleBar } from "../DesktopShell";
import { PhoneAlerts } from "../FrontDeskAlerts";
import {
  PhoneDrawer,
  PhoneInboxCount,
  PhoneListTitle,
  PhoneTopBar,
  RoundButton,
} from "../FrontDeskPhone";
import { DeskSwitch } from "../Loops";
import { AGENTS, AgentFace, useAgent } from "../Agent";
import { useStaff } from "@/lib/staff";
import { PhoneBell } from "../Notifications";
import { IconButton, NavArrows } from "../Toolbar";
import type { PanelContext } from "./context";
import { Filters } from "./Filters";

/** The phone menu's filter list, where the person's layout has one: the task list's own panel and choices, so a choice made
 * in one shows in the other (task fd-the user-phone-filters). */
export const drawerFilters = (ctx: PanelContext) =>
  ctx.has("filters") ? (
    <Filters ctx={ctx} className="max-md:px-0" />
  ) : undefined;

export function TopBar({
  ctx,
  options,
}: {
  ctx: PanelContext;
  options: PanelOptions;
}) {
  const email = useStaff()?.email;
  const [agent] = useAgent(email);
  const {
    wide,
    toChat,
    otherDesk,
    newSideChat,
    panelOpen,
    setPanelOpen,
    openNotification,
    approvals,
    review,
    phoneChat,
    deskSwitch,
    viewer,
    mine,
    desk,
    running,
    needsYou,
    allDesks,
    phonePage,
    chatCard,
    setChatCard,
    drawer,
    setDrawer,
    phoneList,
    toInbox,
    toProgress,
    searchInput,
    has,
  } = ctx;
  const cleanup = ctx.cleanup;
  // Fold notices folds service notices and quiet check-ins on the page (task the user-layout-restore); Cleanup itself sends
  // the desk its ask, from beside Send (MainComposer) and, on a phone, from the top bar
  const foldLabel = cleanup?.on ? "Show all" : "Fold notices";
  const foldButton = cleanup ? (
    <Toggle
      render={<IconButton label={foldLabel} />}
      title={foldLabel}
      pressed={cleanup.on}
      className="shrink-0 data-pressed:bg-accent data-pressed:text-foreground"
      onPressedChange={cleanup.set}
    >
      <ListCollapse strokeWidth={1.5} />
    </Toggle>
  ) : null;
  // the token meter, where the person's layout turns it on: the score and the last hour's bars, the stats a click away
  const meter = options[TOKEN_METER] === true;
  const waitingOnYou = useWaitingOnYou().length;
  const waiting = `${waitingOnYou} waiting`;
  const need = `${needsYou} ${needsYou === 1 ? "needs you" : "need you"}`;
  const subtitle = (...counts: string[]) =>
    meter ? (
      <ActivitySubtitle counts={[...counts, waiting]}>
        <PhoneTokenMeter />
      </ActivitySubtitle>
    ) : (
      counts.join(" · ")
    );
  const bell = (
    <>
      <PhoneAlerts onOpen={openNotification} />
      <PhoneBell onOpen={openNotification} />
      <PhoneExplainers />
    </>
  );
  const inboxCount = (
    <>
      {bell}
      {has("cards") ? (
        <PhoneInboxCount count={waitingOnYou} onOpen={toInbox} />
      ) : null}
    </>
  );
  // every phone page opens the menu from the same place
  const [menuDrawer] = useState(createDrawerController);
  const menu = (
    <DrawerTrigger
      aria-expanded={drawer}
      controller={menuDrawer}
      render={<RoundButton label="Menu" />}
    >
      <Menu strokeWidth={1.5} />
    </DrawerTrigger>
  );
  return (
    <>
      <ChatTitleBar
        lead={
          wide ? (
            <div className="mr-3 flex items-center">
              <NavArrows />
            </div>
          ) : null
        }
        title={AGENTS[agent].name}
        titleIcon={<AgentFace kind={agent} size={20} still decorative />}
        actions={foldButton}
        onSideChat={newSideChat}
        panelOpen={panelOpen}
        onOpenPanel={() => setPanelOpen(true)}
        onOpenNotification={openNotification}
        approvals={
          <>
            {has("cards") && !ctx.approvalsPinned ? (
              <ApprovalsButton count={waitingOnYou} onOpen={review} />
            ) : null}
            <ExplainersButton />
          </>
        }
        meter={
          meter ? (
            <>
              <TokenMeter />
              {has("cards") ? (
                <button
                  type="button"
                  onClick={review}
                  className="h-8 whitespace-nowrap px-1 text-xs tabular-nums text-muted-foreground hover:text-foreground"
                >
                  {waiting}
                </button>
              ) : null}
            </>
          ) : null
        }
      />
      {phoneChat ? (
        <PhoneTopBar
          meter={meter}
          left={menu}
          title={
            otherDesk ? (
              // the owner's layout may leave no other way back to the viewer's own desk
              <PhoneListTitle
                viewer={viewer}
                desks={allDesks}
                desk={desk}
                page={deskName(desk, viewer.login)}
              />
            ) : !deskSwitch ? (
              <span className="inline-flex min-w-0 items-center gap-2">
                <AgentFace
                  kind={agent}
                  size={32}
                  decorative
                  className="phone-agent"
                />
                {viewer.admin ? "Front desk" : "Your Front desk"}
              </span>
            ) : (
              <span className="flex min-w-0 flex-1 items-center gap-2">
                <AgentFace
                  kind={agent}
                  size={32}
                  decorative
                  className="phone-agent shrink-0"
                />
                <span className="min-w-0 flex-1 overflow-hidden">
                  <DeskSwitch desks={mine} desk={desk} />
                </span>
              </span>
            )
          }
          subtitle={subtitle(`${running} running`)}
        >
          {cleanup ? (
            <>
              <Toggle
                render={<RoundButton label={foldLabel} />}
                pressed={cleanup.on}
                onPressedChange={cleanup.set}
              >
                <ListCollapse strokeWidth={1.5} />
              </Toggle>
              <RoundButton
                label={cleanup.label}
                disabled={cleanup.pending}
                onClick={cleanup.send}
              >
                <BrushCleaning strokeWidth={1.5} />
              </RoundButton>
            </>
          ) : null}
          {inboxCount}
          {/* only with a task list; the bar has no room for it below 360 px, or beside Cleanup's two buttons, where the
              drawer still opens Progress */}
          {cleanup || !has("tasks") ? null : (
            <RoundButton
              label={needsYou ? `Progress, ${need}` : "Progress"}
              className="relative max-[359px]:hidden"
              onClick={toProgress}
            >
              <ListChecks aria-hidden />
              <CountBadge n={needsYou} />
            </RoundButton>
          )}
        </PhoneTopBar>
      ) : phonePage === "inbox" ? null : (
        <PhoneTopBar
          meter={meter}
          left={menu}
          title={
            <PhoneListTitle
              viewer={viewer}
              desks={allDesks}
              desk={desk}
              page="Progress"
            />
          }
          subtitle={subtitle(
            `${
              desk.id === resolveDesks(viewer, allDesks, desk.id).ordered[0]?.id
                ? ""
                : `${deskName(desk, viewer.login)} · `
            }${need}`,
          )}
        >
          {inboxCount}
          <PhoneChatButton onChat={toChat} conversation={ctx.chat} />
        </PhoneTopBar>
      )}
      {wide ? null : (
        <PhoneCardChat
          approval={approvals.find(
            (a) =>
              a.id === chatCard || a.versions?.some((v) => v.id === chatCard),
          )}
          onClose={() => setChatCard(undefined)}
        />
      )}
      {wide ? null : (
        <PhoneDrawer
          controller={menuDrawer}
          open={drawer}
          onOpenChange={setDrawer}
          current={phoneList ? phonePage : "home"}
          inbox={waitingOnYou}
          onInbox={has("cards") ? toInbox : undefined}
          onProgress={has("tasks") ? toProgress : undefined}
          onSearch={() => {
            toProgress();
            requestAnimationFrame(() => searchInput.current?.focus());
          }}
          onNew={toChat}
          filters={drawerFilters(ctx)}
        />
      )}
    </>
  );
}
import { createDrawerController } from "@ui-sdk/react/drawer";
