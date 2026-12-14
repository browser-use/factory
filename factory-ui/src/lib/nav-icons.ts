// The one icon map for navigation: the Factory rail, the phone drawer, the top-bar Inbox button and the
// message box's New side chat button.
// Phosphor (MIT): regular normally, its filled twin on the current page.
import {
  BookOpenText,
  Cards,
  ChatsCircle,
  ChartBar,
  Desktop,
  GearSix,
  GitPullRequest,
  House,
  type Icon,
  type IconWeight,
  Package,
  Record,
  SlackLogo,
  Stack,
  Tray,
} from "@phosphor-icons/react";

export const NAV_ICON = {
  home: House,
  inbox: Tray,
  backlog: Stack,
  artifacts: Cards,
  docs: BookOpenText,
  prs: GitPullRequest,
  issues: Record,
  stats: ChartBar,
  shipped: Package,
  slack: SlackLogo,
  machines: Desktop,
  settings: GearSix,
  sideChat: ChatsCircle,
} as const satisfies Record<string, Icon>;

/** Filled on the current page, regular elsewhere. */
export const navWeight = (current: boolean): IconWeight =>
  current ? "fill" : "regular";
