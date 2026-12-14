import { PhoneExplainers } from "@/components/factory/Explainers";
import { PHONE } from "@/lib/phone-media";
import { useLocation, useNavigate } from "@tanstack/react-router";
import { Menu, Search } from "lucide-react";
import { useState } from "react";
import {
  resolveDesks,
  useFrontDeskDesks,
  usePickedDesk,
} from "@/components/factory/DeskSelector";
import { useWaitingOnYou } from "@/components/factory/Approvals";
import { PhoneChatButton } from "@/components/factory/ChatPill";
import { PhoneAlerts } from "@/components/factory/FrontDeskAlerts";
import {
  PhoneDrawer,
  PhoneInboxCount,
  PhoneTopBar,
  RoundButton,
} from "@/components/factory/FrontDeskPhone";
import {
  PhoneBell,
  useNotificationToasts,
} from "@/components/factory/Notifications";
import { Toaster } from "@/components/ui/sonner";
import { DrawerTrigger } from "@/components/ui/drawer";
import { senderName } from "@/lib/front-desk";
import { inFactory } from "@/lib/kx-nav";
import { useStaff } from "@/lib/staff";
import { useMedia } from "@/lib/use-media";
import { openPalette } from "@/components/cmdk/open-palette";

/** Page title, its grey line (the Stats tab) and the drawer entry that is current, by path. */
function where(
  path: string,
  search: string,
): { title: string; subtitle?: string; current: string } {
  if (path.startsWith("/factory/issues"))
    return new URLSearchParams(search).get("status") === "backlog"
      ? { title: "Backlog", current: "backlog" }
      : { title: "Issues", current: "issues" };
  if (path.startsWith("/factory/artifacts"))
    return { title: "Artifacts", current: "artifacts" };
  if (path.startsWith("/factory/docs"))
    return { title: "Docs", current: "docs" };
  if (path.startsWith("/factory/stats")) {
    const internal = new URLSearchParams(search).get("view") === "internal";
    return {
      title: "Stats",
      subtitle: internal ? "Internal" : "Product",
      current: "/factory/stats",
    };
  }
  if (path.startsWith("/factory/shipped"))
    return { title: "Shipped", current: "/factory/shipped" };
  if (path.startsWith("/factory/slack"))
    return { title: "Slack", current: "/factory/slack" };
  if (path.startsWith("/factory/machines"))
    return { title: "Machines", current: "/factory/machines" };
  return { title: "Factory", current: "" };
}

/** The phone's top bar and drawer on every Factory page except the Front desk, which draws its own. */
export default function PhoneChrome() {
  const path = useLocation({ select: (l) => l.pathname });
  const here = inFactory(path) && path !== "/factory" && path !== "/factory/";
  return here ? <Chrome path={path} /> : null;
}

function Chrome({ path }: { path: string }) {
  const search = useLocation({ select: (l) => l.searchStr });
  const navigate = useNavigate();
  const staff = useStaff();
  const picked = usePickedDesk();
  const [open, setOpen] = useState(false);
  const [menuDrawer] = useState(createDrawerController);
  const login = staff?.email.toLowerCase().trim();
  const desks = useFrontDeskDesks().data;
  const viewer = desks?.viewer ?? { login: login ?? "", admin: false };
  const own = login ? senderName(login) : "";
  const all = desks?.desks ?? [
    { id: own, name: own, unread: 0, state: "idle" as const },
  ];
  const { desk } = resolveDesks(viewer, all, picked);
  const waiting = useWaitingOnYou().length;
  // the bell and alerts read only on a phone, where the bar shows; a read counts as looking and holds back the push, so
  // a new notification shows as a toast here, as on the Front desk
  const phone = useMedia(PHONE);
  if (!desk) return null;
  const { title, subtitle, current } = where(path, search);
  const go = (href: string) => void navigate({ href });
  return (
    <>
      <PhoneTopBar
        left={
          <DrawerTrigger
            aria-expanded={open}
            controller={menuDrawer}
            render={<RoundButton label="Menu" />}
          >
            <Menu strokeWidth={1.5} />
          </DrawerTrigger>
        }
        title={title}
        subtitle={subtitle}
      >
        <RoundButton label="Search" onClick={() => openPalette()}>
          <Search strokeWidth={1.5} />
        </RoundButton>
        {phone ? <PhoneAlerts onOpen={go} /> : null}
        <PhoneBell onOpen={go} visible={phone} />
        <PhoneInboxCount
          count={waiting}
          onOpen={() => go("/factory?page=inbox")}
        />
        <PhoneExplainers />
        <PhoneChatButton />
      </PhoneTopBar>
      {phone ? <PhoneToasts onOpen={go} /> : null}
      <PhoneDrawer
        controller={menuDrawer}
        open={open}
        onOpenChange={setOpen}
        current={current}
        inbox={waiting}
        onInbox={() => go("/factory?page=inbox")}
        onSearch={() => openPalette()}
        onNew={() => go("/factory")}
      />
    </>
  );
}

function PhoneToasts({ onOpen }: { onOpen: (url: string) => void }) {
  useNotificationToasts(onOpen);
  return (
    <Toaster
      position="top-center"
      offset={{ top: "calc(72px + env(safe-area-inset-top))" }}
      mobileOffset={{ top: "calc(72px + env(safe-area-inset-top))" }}
    />
  );
}
import { createDrawerController } from "@ui-sdk/react/drawer";
