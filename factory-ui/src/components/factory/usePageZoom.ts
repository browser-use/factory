import {
  numberOption,
  PAGE_ZOOM,
  DEFAULT_LAYOUT,
  withOption,
} from "@/lib/front-desk-layout";
import {
  useFrontDeskLayoutState,
  useSaveFrontDeskLayout,
} from "@/lib/use-front-desk-layout";
import { useCurrentDesk } from "./DeskSelector";

/** The signed-in person's own zoom for card and file pages, over the fit a page opens at (HtmlPage's FRAME_ZOOM), and a
 * way to keep a new one (it keeps nothing until their layout is read: the third value): an option of the chat panel in their layout (always there, as a person can't remove it), so it follows them to every computer. 1 until
 * their layout is read, so the fallback never overrules what they stored. */
export function usePageZoom(): [number, (level: number) => void, boolean] {
  const { saved, pending, failed } = useFrontDeskLayoutState();
  const login = useCurrentDesk().data?.viewer.login;
  const fallback = DEFAULT_LAYOUT;
  const { save } = useSaveFrontDeskLayout(fallback);
  const ready = !pending && !failed && login !== undefined;
  const level = ready
    ? (numberOption(saved ?? fallback, "chat", PAGE_ZOOM) ?? 1)
    : 1;
  const keep = (next: number) => {
    if (ready && next !== level)
      save((current) => withOption(current, "chat", PAGE_ZOOM, next));
  };
  return [level, keep, ready];
}
