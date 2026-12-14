import type {
  ContextType,
  Dispatch,
  ReactNode,
  RefObject,
  SetStateAction,
} from "react";
import type { PanelId, Slot } from "@/lib/front-desk-layout";
import type { Approval, Desk, FrontDeskViewer, Task } from "@/lib/front-desk";
import type { VoiceCatchup } from "@/lib/api";
import type { OpenFiles } from "@/lib/posted-files";
import type { Pane } from "@/lib/panes";
import type { SideChats } from "@/lib/side-chats";
import type { MainChat } from "../FrontDesk";
import type { PhoneFilter } from "../FrontDeskPhone";

export type Placement = "sidebar" | "phone" | "panel";
export type OpenCards = {
  id: string;
  opened: number;
  chat?: boolean;
};

export type PanelContext = {
  desk: Desk;
  viewer: FrontDeskViewer;
  chat: MainChat;
  reportId?: string;
  catchup?: VoiceCatchup;
  dismissCatchup: () => void;
  allDesks: Desk[];
  mine: Desk[];
  /** The login of the person whose desk is on show. */
  owner: string;
  switching: boolean;
  /** The person's own desks are a switch in their loops panel, admin or not; `switching` adds the filtering by desk. */
  deskSwitch: boolean;
  approvals: Approval[];
  /** The tasks with an open card: they wait for the person. */
  cardTasks: ReadonlySet<string>;
  /** The desk on show's tasks, open and finished. */
  tasks: Task[];
  /** Every task the tracker lists, every desk's. */
  allTasks: Task[];
  otherDesk: boolean;
  wide: boolean;
  chatShown: boolean;
  toChat: () => void;
  toProgress: () => void;
  toInbox: () => void;
  running: number;
  needsYou: number;
  phoneChat: boolean;
  setPhoneChat: (open: boolean) => void;
  phoneList: boolean;
  phonePage: "inbox" | "tasks";
  phoneFilter: PhoneFilter;
  setPhoneFilter: (filter: PhoneFilter) => void;
  phoneTasks: Task[];
  chatCard: string | undefined;
  setChatCard: (id: string | undefined) => void;
  drawer: boolean;
  setDrawer: (open: boolean) => void;
  searchInput: RefObject<HTMLInputElement | null>;
  textarea: RefObject<HTMLTextAreaElement | null>;
  query: string;
  setQuery: (query: string) => void;
  tasksLoaded: boolean;
  tasksUpdating: boolean;
  tasksDown: boolean;
  filtering: boolean;
  filteredOpen: Task[];
  filteredDone: Task[];
  /** How many finished tasks the Done folder holds for this person, and for every desk shown (its pages re-read when
   * that changes), whether or not the list holds them. */
  doneCount: number;
  /** Whether doneCount is exact; when it may fall short, the Done pages read on to the end. */
  doneExact: boolean;
  doneTotal: number;
  taskRows: (tasks: Task[], cards?: boolean) => ReactNode;
  progressTask?: Task;
  progressShown: boolean;
  taskJump: number;
  askAboutTask: (task: Task) => void;
  waiting: ReadonlyMap<string, string>;
  /** Opens the card that waits on the viewer for a task (Cards view's Open card). */
  openTaskCard: (task: Task) => void;
  /** Whether a task is the desk owner's own, where their layout lists only those. */
  own?: (t: Task) => boolean;
  initialCard: string | undefined;
  retry: () => void;
  openNotification: (url: string) => void;
  openInPage: (href: string) => void;
  openNote: ((path: string) => void) | null;
  phoneNote: string | null;
  setPhoneNote: (path: string | null) => void;
  filesOpener: ContextType<typeof OpenFiles>;
  panelOpen: boolean;
  setPanelOpen: (open: boolean) => void;
  newSideChat: () => void;
  sides: SideChats;
  /** The panes open beside the chat, in tab order. */
  panes: Pane[];
  closePane: (id: string) => void;
  /** The side chat a phone shows: the one picked, else the newest. */
  phoneSide: string | null;
  setPhoneSide: (chat: string | null) => void;
  nameSideChat: (chat: string, text: string) => void;
  sideRunning: boolean;
  sideShown: boolean;
  setSideShown: (shown: boolean) => void;
  cards: OpenCards | null;
  setCards: Dispatch<SetStateAction<OpenCards | null>>;
  cardsInPanel: boolean;
  /** The wide viewer shows Approvals as its first tab, so the top bar has no Approvals button. */
  approvalsPinned: boolean;
  /** The cards panel's feedback box: under a card's file in the phone viewer. */
  cardBox: boolean;
  openApproval: (id: string) => void;
  /** the user’s Cleanup: on folds service notices and quiet check-ins on the page; send asks the desk to clean up. */
  cleanup?: {
    on: boolean;
    set: (on: boolean) => void;
    /** Cleanup, or whose message it sends on another person's desk. */
    label: string;
    prompt: string;
    send: () => void;
    presses: number;
    pending: boolean;
    ownPending: boolean;
  };
  requestChanges: (approval: Approval) => void;
  review: () => void;
  pickPhoneDesk: (id: string) => void;
  placement: Placement;
  has: (id: PanelId) => boolean;
  renderSlot: (slot: Slot, placement?: Placement) => ReactNode;
};
