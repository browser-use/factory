import {
  type RefObject,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { apiService } from "@/lib/api";
import { liveDictationIn, DEFAULT_LAYOUT } from "@/lib/front-desk-layout";
import { useFrontDeskLayoutState } from "@/lib/use-front-desk-layout";
import { useCurrentDesk } from "./DeskSelector";
import {
  browserDeps,
  LIVE_PROBLEMS,
  type LiveState,
  liveDictation,
  placeSpoken,
} from "./liveDictation";

type Anchor = { before: string; selected: string; after: string };

// one dictation on the page: a chat box that starts one, or takes focus, ends any other's
let owner: { drop: () => void } | null = null;

/**
 * Tap dictation for one chat box: start() writes at the textarea's cursor, words show as provisional until the final
 * transcript replaces them, and drop() (typing, Send, another chat) ends it with the box as it is.
 */
export function useLiveTap({
  text,
  onText,
  textarea,
}: {
  text: string;
  onText: (text: string) => void;
  textarea: RefObject<HTMLTextAreaElement | null>;
}) {
  const [state, setState] = useState<LiveState>({
    listening: false,
    problem: null,
  });
  // the words still streaming, which show muted until they are final
  const [provisional, setProvisional] = useState<{
    start: number;
    end: number;
  } | null>(null);
  const latest = useRef({ text, onText });
  latest.current = { text, onText };
  const anchor = useRef<Anchor | null>(null);
  // a stable handle, so another chat box can end this one's dictation
  const [self] = useState(() => ({ drop: () => {} }));
  const caret = useRef<{ start: number; end: number } | null>(null);
  const [d] = useState(() =>
    liveDictation(
      browserDeps(() => apiService.voiceSession()),
      {
        state: setState,
        text: (spoken, final) => {
          const a = anchor.current;
          if (!a) return;
          const placed = placeSpoken(a, spoken);
          latest.current.onText(placed.text);
          // after the words; with nothing heard, the selection as it was
          caret.current = spoken
            ? { start: placed.end, end: placed.end }
            : { start: placed.start, end: placed.end };
          setProvisional(final || !spoken ? null : placed);
          if (final) anchor.current = null;
        },
      },
    ),
  );
  // the cursor follows the words while the box has focus
  useLayoutEffect(() => {
    const t = textarea.current;
    if (caret.current === null || !t) return;
    if (document.activeElement === t && t.value.length >= caret.current.end)
      t.setSelectionRange(caret.current.start, caret.current.end);
    caret.current = null;
  });
  const drop = () => {
    d.drop();
    if (owner === self) owner = null;
    anchor.current = null;
    setProvisional(null);
  };
  /** Ends any other chat box's dictation: this one is now where the person is. */
  const claim = () => {
    if (owner && owner !== self) owner.drop();
  };
  const start = () => {
    claim();
    // a stopped one still waiting for its last words keeps what it has
    if (anchor.current) drop();
    const t = textarea.current;
    const v = latest.current.text;
    const from = t ? Math.min(t.selectionStart, v.length) : v.length;
    const to = t ? Math.min(t.selectionEnd, v.length) : v.length;
    anchor.current = {
      before: v.slice(0, from),
      selected: v.slice(from, to),
      after: v.slice(to),
    };
    owner = self;
    void d.start();
  };
  self.drop = drop;
  useEffect(
    () => () => {
      d.drop();
      if (owner === self) owner = null;
    },
    [d, self],
  );
  return {
    listening: state.listening,
    problem: state.problem ? LIVE_PROBLEMS[state.problem] : null,
    provisional,
    start,
    stop: d.stop,
    drop,
    toggle: () => (d.listening() ? d.stop() : start()),
    isListening: d.listening,
    /** Listening, or stopped and still waiting for its final words: either way it will still write to the box. */
    active: () => anchor.current !== null,
    claim,
  };
}

/** Whether the signed-in person's Front desk layout turns live dictation on: their saved layout, else their person layout. */
export function useLiveDictationOn() {
  const { saved, pending, failed } = useFrontDeskLayoutState();
  // the same viewer the page uses, its own login included when the desks can't be read
  const login = useCurrentDesk().data?.viewer.login;
  // off until the saved layout is known, so a saved choice is never overruled by the fallback for a moment
  return (
    !pending &&
    !failed &&
    login !== undefined &&
    liveDictationIn(saved ?? DEFAULT_LAYOUT)
  );
}
