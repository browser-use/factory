import { WIDE } from "@/lib/phone-media";
import { Toggle } from "@ui-sdk/react/toggle";
// The one message box of every Factory chat: the main Front desk chat (and the ⌥S panel), the side chat and the chat
// beside a card. Text, files chosen, pasted or dropped, the mic on touch screens, and Send. Each chat keeps its own draft and
// sending; what does not fit a place (a card reference, New side chat) comes in through a slot.
import {
  ArrowUp,
  AudioLines,
  FileText,
  ListPlus,
  Mic,
  Plus,
  X,
} from "lucide-react";
import {
  type ChangeEvent,
  type ComponentProps,
  type DragEvent,
  type FormEvent,
  type MouseEvent,
  type ReactNode,
  type RefObject,
  type UIEvent,
  memo,
  Suspense,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { Button } from "@/components/ui/button";
import {
  Drawer,
  DrawerContent,
  DrawerHeader,
  DrawerTitle,
} from "@/components/ui/drawer";
import { Kbd, KbdGroup } from "@/components/ui/kbd";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import { Textarea } from "@/components/ui/textarea";
import { toast } from "sonner";
import { findLinks } from "./MessageMarkdown";
import { fileProblem, formatSize, isInlineImage } from "@/lib/front-desk";
import { useMedia } from "@/lib/use-media";
import { cn } from "@/lib/utils";
import { useDictation } from "./useDictation";
import { useLiveDictationOn, useLiveTap } from "./useLiveTap";
import type { useVoiceCall } from "./useVoiceCall";
import { VOICE_ENGINES } from "./voiceCall";
import { VOICE_PROBLEMS, VoiceStrip } from "./VoiceStrip";
import { openLink } from "@/lib/external-links";

import { lazyPart } from "@/lib/stale-deploy";

// the picture editor loads when a picture is first opened, not with every page (web-desk-light)
const AttachmentEditor = lazyPart(() =>
  import("./AttachmentEditor").then((m) => ({ default: m.AttachmentEditor })),
);

// File objects have no id of their own, so each chosen one gets a key that survives other files being removed.
const chosenKeys = new WeakMap<File, number>();
let lastChosenKey = 0;
export const chosenKey = (f: File) => {
  let key = chosenKeys.get(f);
  if (key === undefined) {
    key = ++lastChosenKey;
    chosenKeys.set(f, key);
  }
  return key;
};
/** An edited file takes the place of the one it was made from, so it keeps that file's key. */
const keepKey = (old: File, next: File) => chosenKeys.set(next, chosenKey(old));

/** A picture of a file still on this device: a chosen one, or one just sent whose stored copy is not read back. */
export function LocalImage({
  file,
  className,
}: {
  file: File;
  className?: string;
}) {
  const [url, setUrl] = useState<string | null>(null);
  useEffect(() => {
    const u = URL.createObjectURL(file);
    setUrl(u);
    return () => URL.revokeObjectURL(u);
  }, [file]);
  return url ? (
    <img src={url} alt={file.name} title={file.name} className={className} />
  ) : null;
}

/** A chosen picture: a large square that opens it to mark up or crop. */
function ChosenImage({
  file,
  onOpen,
  onRemove,
}: {
  file: File;
  onOpen: () => void;
  onRemove: () => void;
}) {
  return (
    <div className="group relative size-[var(--fd-thumb)] shrink-0 overflow-hidden rounded-[var(--fd-thumb-radius)] border border-border bg-background max-md:size-[var(--phone-thumb)] max-md:rounded-[var(--phone-thumb-radius)]">
      <button
        type="button"
        onClick={onOpen}
        aria-label={`Open ${file.name}`}
        className="block size-full cursor-zoom-in"
      >
        <LocalImage
          file={file}
          className="size-full object-cover object-left-top"
        />
      </button>
      <button
        type="button"
        onClick={onRemove}
        aria-label={`Remove ${file.name}`}
        className="fd-hit absolute right-1.5 top-1.5 flex size-[22px] items-center justify-center rounded-full bg-black/60 text-white opacity-0 transition-opacity group-hover:opacity-100 focus-visible:opacity-100 [@media(hover:none)]:opacity-100 [@media(any-pointer:coarse)]:opacity-100"
      >
        <X strokeWidth={1.5} className="size-3.5" />
      </button>
    </div>
  );
}

function ChosenFile({ file, onRemove }: { file: File; onRemove: () => void }) {
  return (
    <div className="relative flex items-center gap-2 rounded-xl border border-border bg-background py-1.5 pl-1.5 pr-8 text-sm">
      <FileText
        className="ml-1.5 h-4 w-4 shrink-0 text-muted-foreground"
        aria-hidden="true"
      />
      <span className="max-w-40 truncate">{file.name}</span>
      <span className="text-xs text-muted-foreground">
        {formatSize(file.size)}
      </span>
      <button
        type="button"
        onClick={onRemove}
        aria-label={`Remove ${file.name}`}
        className="fd-hit absolute right-1.5 top-1/2 flex h-5 w-5 -translate-y-1/2 items-center justify-center rounded-full text-muted-foreground hover:bg-accent hover:text-foreground"
      >
        <X strokeWidth={1.5} className="h-3.5 w-3.5" />
      </button>
    </div>
  );
}

/** Whether a drag carries files: Safari can list them only as file items, not under "Files". */
export function carriesFiles(dt: DataTransfer | null | undefined) {
  if (!dt) return false;
  return (
    Array.from(dt.types ?? []).includes("Files") ||
    Array.from(dt.items ?? []).some((item) => item.kind === "file")
  );
}

/** The files a drop carries, from its file list or, when that is empty, its file items. */
export function droppedFiles(dt: DataTransfer | null | undefined): File[] {
  if (!dt) return [];
  if (dt.files?.length) return Array.from(dt.files);
  return Array.from(dt.items ?? []).flatMap((item) => {
    const file = item.kind === "file" ? item.getAsFile() : null;
    return file ? [file] : [];
  });
}

// A file dragged over a part of the page no chat box covers (the task list, a panel, the page's edge) goes to the page's
// own chat, the FileDrop marked `page`, which shows its outline; with none, the page refuses it, so the browser never
// opens the file in place of the page and its draft. One listener for the page, however many boxes; it runs after the
// boxes' own handlers, which mark a drag they take as handled.
type PageDrop = { take: (files: File[]) => void; show: (on: boolean) => void };
const pageDrops: PageDrop[] = [];
let leaveTimer: ReturnType<typeof setTimeout> | undefined;
// FileDrops on the page: the listeners are there while any is
let guards = 0;
const untaken = (e: globalThis.DragEvent) =>
  !e.defaultPrevented && carriesFiles(e.dataTransfer);
const pageDrop = () => pageDrops.at(-1);
const onPageDrag = (e: globalThis.DragEvent) => {
  if (!untaken(e)) return;
  e.preventDefault();
  const target = pageDrop();
  if (e.dataTransfer) e.dataTransfer.dropEffect = target ? "copy" : "none";
  clearTimeout(leaveTimer);
  target?.show(true);
  // dragleave can't tell leaving the window from moving between elements: the outline goes once dragover stops
  leaveTimer = setTimeout(() => target?.show(false), 600);
};
const onPageDrop = (e: globalThis.DragEvent) => {
  clearTimeout(leaveTimer);
  for (const d of pageDrops) d.show(false);
  if (!untaken(e)) return;
  e.preventDefault();
  const target = pageDrop();
  if (target) target.take(droppedFiles(e.dataTransfer));
  else toast("Drop files on a chat box to attach them.");
};
function usePageDrop(drop: PageDrop | null) {
  const latest = useRef(drop);
  latest.current = drop;
  const own = drop !== null;
  useEffect(() => {
    const entry: PageDrop | null = own
      ? {
          take: (files) => latest.current?.take(files),
          show: (on) => latest.current?.show(on),
        }
      : null;
    if (entry) pageDrops.push(entry);
    if (guards++ === 0) {
      window.addEventListener("dragenter", onPageDrag);
      window.addEventListener("dragover", onPageDrag);
      window.addEventListener("drop", onPageDrop);
    }
    return () => {
      if (entry) pageDrops.splice(pageDrops.indexOf(entry), 1);
      if (--guards === 0) {
        window.removeEventListener("dragenter", onPageDrag);
        window.removeEventListener("dragover", onPageDrag);
        window.removeEventListener("drop", onPageDrop);
      }
    };
  }, [own]);
}

/** A chat's area that takes dropped files: dragging files over it shows where they go, and dropping adds them to the draft. */
export function FileDrop({
  onFiles,
  page = false,
  as: Tag = "div",
  className,
  children,
  ...rest
}: {
  /** None where nothing takes files, such as a task page: a drop there is ignored, not opened by the browser. */
  onFiles?: (files: File[]) => void;
  /** The page's own chat: it also takes files dropped where no chat box is. */
  page?: boolean;
  as?: "div" | "main";
  className?: string;
  children: ReactNode;
} & Record<`data-${string}`, string | boolean | undefined>) {
  // dragenter and dragleave also fire for children, so the highlight counts them
  const depth = useRef(0);
  const [dragging, setDragging] = useState(false);
  const [fromPage, setFromPage] = useState(false);
  const pageOn = page && !!onFiles;
  usePageDrop(pageOn ? { take: onFiles, show: setFromPage } : null);
  // a page outline left from before its chat stopped taking files never comes back with it
  if (fromPage && !pageOn) setFromPage(false);
  // an inner chat (a card's chat over the page) takes its own drags: it marks them handled, and this one stands back;
  // an area that takes no files (a task page) leaves them to the page, which says where files go
  const hasFiles = (e: DragEvent<HTMLElement>) =>
    !!onFiles && !e.defaultPrevented && carriesFiles(e.dataTransfer);
  return (
    <Tag
      {...rest}
      className={cn("relative", className)}
      onDragEnter={(e) => {
        if (!hasFiles(e)) return;
        e.preventDefault();
        depth.current += 1;
        setDragging(true);
      }}
      onDragOver={(e) => {
        if (!hasFiles(e)) return;
        e.preventDefault();
        e.dataTransfer.dropEffect = "copy";
      }}
      onDragLeave={(e) => {
        if (!hasFiles(e)) return;
        depth.current = Math.max(0, depth.current - 1);
        if (depth.current === 0) setDragging(false);
      }}
      onDrop={(e) => {
        const mine = hasFiles(e);
        depth.current = 0;
        setDragging(false);
        if (!mine) return;
        e.preventDefault();
        onFiles?.(droppedFiles(e.dataTransfer));
      }}
    >
      {(dragging || fromPage) && onFiles ? (
        <div className="pointer-events-none absolute inset-2 z-50 flex items-center justify-center rounded-xl border-2 border-dashed border-primary bg-background/90 text-sm text-foreground">
          Drop files to attach
        </div>
      ) : null}
      {children}
    </Tag>
  );
}

// what the text box copies to the layer behind it, so both lay the text out the same
const MIRRORED = [
  "font",
  "letterSpacing",
  "wordSpacing",
  "textTransform",
  "tabSize",
  "overflowWrap",
  "wordBreak",
  "boxSizing",
  "paddingTop",
  "paddingRight",
  "paddingBottom",
  "paddingLeft",
  "borderTopWidth",
  "borderRightWidth",
  "borderBottomWidth",
  "borderLeftWidth",
] as const;

// the box itself, redrawn only when its own props change: never for a key (LinkedTextarea)
const Field = memo(Textarea);

/**
 * A text box whose links show as links: the box's own text turns clear over a copy of it behind, where links are
 * coloured and underlined. Only while the text holds a link; ⌘-click (Ctrl-click off Apple) on one opens it.
 */
function LinkedTextarea({
  value,
  textarea,
  provisional,
  className,
  wrapperClassName,
  ...props
}: Omit<ComponentProps<"textarea">, "value"> & {
  value: string;
  textarea?: RefObject<HTMLTextAreaElement | null>;
  /** Dictated words still streaming in, shown muted until they are final. */
  provisional?: { start: number; end: number } | null;
  wrapperClassName?: string;
}) {
  const own = useRef<HTMLTextAreaElement | null>(null);
  const behind = useRef<HTMLDivElement>(null);
  const found = useMemo(() => findLinks(value), [value]);
  // while words stream in, the layer behind shows them muted; links show again once they are final
  const links = provisional ? [] : found;
  const linked = links.length > 0 || !!provisional;
  const follow = () => {
    const t = own.current;
    const b = behind.current;
    if (!t || !b) return;
    b.scrollTop = t.scrollTop;
    b.scrollLeft = t.scrollLeft;
  };
  // the box grows with its text, whatever put it there (typing, paste, dictation, a draft); its CSS height is the
  // floor and its max-height the cap, past which it scrolls down, never sideways
  const fit = () => {
    const t = own.current;
    if (!t) return;
    t.style.height = "";
    if (t.value)
      t.style.height = `${t.scrollHeight + t.offsetHeight - t.clientHeight}px`;
  };
  // a new width rewraps the text without a render
  useEffect(() => {
    const t = own.current;
    if (!t) return;
    let width = t.clientWidth;
    const watch = new ResizeObserver(() => {
      if (t.clientWidth === width) return;
      width = t.clientWidth;
      fit();
    });
    watch.observe(t);
    return () => watch.disconnect();
  }, []);
  // The browser keeps what is typed; the box takes the text only when it changes from outside (a send clears it,
  // dictation, a restored draft). A controlled box would have React copy the text into its default value on every key,
  // which swaps the box's text node and makes the browser recheck the page's :has() rules: about 8 ms a key on a phone
  // with the CPU slowed 4x, more as the page grows (phone-typing-creep).
  const latest = useRef({ props, links, linked });
  latest.current = { props, links, linked };
  const synced = useRef(false);
  useLayoutEffect(() => {
    const t = own.current;
    if (!t) return;
    if (t.value !== value) {
      // words typed before the page came alive go to the draft instead of being cleared
      if (!synced.current && !value)
        latest.current.props.onChange?.({
          target: t,
          currentTarget: t,
        } as ChangeEvent<HTMLTextAreaElement>);
      else t.value = value;
    }
    synced.current = true;
    fit();
    // its class sets the floor and the cap (an open or a one-line box)
  }, [value, className]);
  useLayoutEffect(() => {
    const t = own.current;
    const b = behind.current;
    if (!t || !b) return;
    const style = getComputedStyle(t);
    for (const k of MIRRORED) b.style[k] = style[k];
    // a text box keeps its line breaks and spaces whatever its white-space says; the copy has to be told
    b.style.whiteSpace = style.whiteSpace === "nowrap" ? "pre" : "pre-wrap";
    // the box's scroll bar narrows its text; the copy has none, so it stops short by the same width
    b.style.right = `${t.offsetWidth - t.clientWidth - parseFloat(style.borderLeftWidth) - parseFloat(style.borderRightWidth)}px`;
    follow();
  });
  // the box's own props stay the same from key to key (its handlers read the latest ones), so React leaves it alone
  const onScroll = useCallback((e: UIEvent<HTMLTextAreaElement>) => {
    follow();
    latest.current.props.onScroll?.(e);
  }, []);
  const onClick = useCallback((e: MouseEvent<HTMLTextAreaElement>) => {
    const { props, links, linked } = latest.current;
    props.onClick?.(e);
    if (!linked || !(e.metaKey || e.ctrlKey)) return;
    const at = e.currentTarget.selectionStart;
    const link = links.find((l) => l.start <= at && at <= l.end);
    if (link) openLink(link.href);
  }, []);
  const handlers = useRef(new Map<string, (e: unknown) => void>());
  const fieldProps: Record<string, unknown> = {};
  for (const [name, prop] of Object.entries(props)) {
    if (typeof prop !== "function") {
      fieldProps[name] = prop;
      continue;
    }
    let forward = handlers.current.get(name);
    if (!forward) {
      forward = (e) =>
        (latest.current.props as Record<string, (e: unknown) => void>)[name]?.(
          e,
        );
      handlers.current.set(name, forward);
    }
    fieldProps[name] = forward;
  }
  const ref = useCallback(
    (el: HTMLTextAreaElement | null) => {
      own.current = el;
      if (textarea) textarea.current = el;
    },
    [textarea],
  );
  const parts: ReactNode[] = [];
  let at = 0;
  if (provisional) {
    parts.push(value.slice(0, provisional.start));
    // colour and underline only: anything that changes the width would move the text off the box's own
    parts.push(
      <span
        key="provisional"
        data-provisional=""
        className="rounded-sm bg-primary/10 text-muted-foreground underline decoration-muted-foreground/50 decoration-dotted underline-offset-4"
      >
        {value.slice(provisional.start, provisional.end)}
      </span>,
    );
    at = provisional.end;
  }
  for (const l of links) {
    parts.push(value.slice(at, l.start));
    parts.push(
      <span
        key={l.start}
        className="text-primary underline decoration-primary/60 underline-offset-2"
      >
        {value.slice(l.start, l.end)}
      </span>,
    );
    at = l.end;
  }
  // a last empty line still takes its height, as it does in the box
  parts.push(`${value.slice(at)}\u200b`);
  return (
    <div className={cn("relative min-w-0", wrapperClassName)}>
      {linked ? (
        <div
          ref={behind}
          aria-hidden="true"
          className="pointer-events-none absolute inset-0 overflow-hidden border-transparent text-foreground"
        >
          {parts}
        </div>
      ) : null}
      <Field
        {...(fieldProps as ComponentProps<"textarea">)}
        ref={ref}
        onScroll={onScroll}
        onClick={onClick}
        className={cn(
          // text always wraps inside the box, long unbroken words included
          "relative whitespace-pre-wrap [overflow-wrap:anywhere]",
          linked &&
            "text-transparent caret-foreground selection:bg-primary/30 selection:text-transparent",
          className,
        )}
      />
    </div>
  );
}

export function Composer({
  text,
  onText,
  files,
  onAddFiles,
  onRemoveFile,
  onReplaceFile,
  onSubmit,
  canSend,
  disabled = false,
  label,
  placeholder,
  textarea,
  autoFocus,
  stopDictation,
  above,
  attached,
  tools,
  beforeSend,
  status,
  floating = false,
  onOpenChat,
  mainInput = false,
  onQueue,
  queue,
  voice,
  className,
}: {
  text: string;
  onText: (text: string) => void;
  files: File[];
  onAddFiles: (files: File[]) => void;
  onRemoveFile: (index: number) => void;
  /** A picture was marked up or cropped: `next` takes the place of `old`. */
  onReplaceFile: (old: File, next: File) => void;
  /** Called by Enter, Send and the end of dictation; it decides itself whether there is anything to send. */
  onSubmit: () => void;
  /** Whether Send is pressable. */
  canSend: boolean;
  /** The box can't take files or speech now: the chat is down or a message is still going. */
  disabled?: boolean;
  label: string;
  placeholder: string;
  textarea?: RefObject<HTMLTextAreaElement | null>;
  autoFocus?: boolean;
  /** Dictation stops whenever this changes, so speech started in one chat never lands in another's draft. */
  stopDictation?: unknown;
  /** Above the box on a phone: the task's chip and the side chat's pill. */
  above?: ReactNode;
  /** In the attachments row before the files: the main chat's card reference. */
  attached?: ReactNode;
  /** After Add files: the main chat's New side chat. */
  tools?: ReactNode;
  /** Beside Send, such as the user’s Cleanup; on a phone only while the box is expanded. */
  beforeSend?: ReactNode;
  /** The line under the box: an error, too long, reconnecting. */
  status?: ReactNode;
  /** On a phone's list screen the input floats over the list and only opens the chat. */
  floating?: boolean;
  onOpenChat?: () => void;
  /** The main chat's input, which the page's key shortcuts know. */
  mainInput?: boolean;
  /**
   * Queues the message until Front desk's turn ends: ⌘↵ (Ctrl+↵ off Apple), or a long press on Send on a touch screen,
   * which offers Send now or Queue. Unset, the box only sends.
   */
  onQueue?: () => void;
  /** On top of the box: the messages waiting in the queue. */
  queue?: ReactNode;
  /** A voice call with Front desk (the main chat only): while the box is empty its one round button starts a call, as in
   * Codex, and turns into Send once anything is typed or attached; during a call the box shows the call. */
  voice?: ReturnType<typeof useVoiceCall> & {
    /** Back to Front desk, centre stage, from the call in the box. */
    onStage?: () => void;
  };
  className?: string;
}) {
  const phone = !useMedia(WIDE);
  // the phone's input is one slim pill until it is tapped or holds something
  const [focused, setFocused] = useState(false);
  const picker = useRef<HTMLInputElement>(null);
  const box = useRef<HTMLDivElement>(null);
  // the picture open in the editor, by its key
  const [viewing, setViewing] = useState<number | null>(null);
  const images = files
    .filter((f) => isInlineImage(f.type))
    .map((file) => ({ key: chosenKey(file), file }));
  const shown = images.findIndex((i) => i.key === viewing);
  // edited pictures still being made: sending waits, so an edit is never sent without its marks
  const [rendering, setRendering] = useState(0);
  // the mic is for touch screens, where typing is the slow part; a computer keeps the keyboard
  const touch = useMedia("(any-pointer: coarse)");
  // false in the server's HTML and the first render, true after hydration: until then a touch screen keeps the mic's place
  const hydrated = useSyncExternalStore(
    () => () => {},
    () => true,
    () => false,
  );
  const spokenOnto = useRef("");
  const form = useRef<HTMLFormElement>(null);
  const ownField = useRef<HTMLTextAreaElement | null>(null);
  const field = textarea ?? ownField;
  // Tap: the mic writes at the cursor as you speak, on every device, where the person's layout turns it on
  const liveOn = useLiveDictationOn();
  const live = useLiveTap({ text, onText, textarea: field });
  const latest = useRef({ onText, onSubmit });
  latest.current = { onText, onSubmit };
  const dictation = useDictation(
    (said) =>
      latest.current.onText(
        spokenOnto.current ? `${spokenOnto.current} ${said}` : said,
      ),
    () => latest.current.onSubmit(),
  );
  useEffect(() => {
    dictation.stop();
    live.drop();
  }, [stopDictation]);
  // turned off or disabled mid-dictation: the live mic stops with its button
  useEffect(() => {
    if (!liveOn || disabled) live.drop();
  }, [liveOn, disabled]);
  const submit = (e?: FormEvent) => {
    e?.preventDefault();
    dictation.stop();
    // Send sends what the box holds; no more words arrive after it
    live.drop();
    if (rendering === 0) onSubmit();
  };
  const listening = liveOn ? live.listening : dictation.listening;
  const stopSpeech = () => {
    if (liveOn) {
      if (listening) live.toggle();
    } else dictation.stop();
  };
  const micProblem = liveOn ? live.problem : dictation.problem;
  const expanded = focused || text.length > 0 || files.length > 0 || !!attached;
  // a phone held sideways shows only a strip above its keyboard, so while typing the box keeps to one row
  const oneRow = focused;
  const readOnly = floating && phone;
  const queueKey = useQueueKey();
  // a long press on Send (touch screens) offers Send now or Queue
  const [sendMenu, setSendMenu] = useState(false);
  // the menu opens under the finger, so its rows take a tap only once the press that opened it has ended
  const [menuArmed, setMenuArmed] = useState(false);
  const press = useRef<{ timer?: number; long: boolean }>({ long: false });
  const queueNow = () => {
    dictation.stop();
    live.drop();
    if (rendering === 0) onQueue?.();
  };
  const calling = !!voice && voice.state.phase !== "idle";
  // the voice button takes Send's place only while the box is empty (any character, a space too, makes it Send, as in
  // Codex) and nothing is being dictated
  const voiceFirst =
    !!voice &&
    text === "" &&
    files.length === 0 &&
    !attached &&
    !listening &&
    !readOnly;
  const sendButton = voiceFirst ? (
    <Button
      type="button"
      size="icon"
      aria-label="Talk to Front desk"
      title={`Talk to Front desk (${VOICE_ENGINES[voice.engine].name})`}
      disabled={disabled || !voice.ready}
      onClick={() => {
        dictation.stop();
        live.drop();
        voice.start();
      }}
      className={cn(
        "fd-hit fd-send h-8 w-8 select-none rounded-full bg-foreground text-background hover:bg-foreground/90",
        !beforeSend && "only-of-type:ml-auto",
        "max-md:size-[var(--phone-btn)] max-md:disabled:opacity-100",
        expanded
          ? cn(
              "max-md:col-start-4 max-md:row-start-3",
              oneRow && "sideways:row-start-2",
            )
          : "max-md:col-start-4 max-md:row-start-1",
      )}
    >
      <AudioLines
        strokeWidth={1.75}
        className="h-4 w-4 max-md:size-[var(--phone-icon)]"
      />
    </Button>
  ) : (
    <Button
      type="submit"
      size="icon"
      aria-label="Send"
      disabled={!canSend || rendering > 0}
      onClick={(e) => {
        // the long press opened the menu; its release is not a send
        if (press.current.long) e.preventDefault();
        press.current.long = false;
      }}
      onPointerDown={(e) => {
        if (!onQueue || !touch || e.pointerType === "mouse") return;
        press.current.long = false;
        window.clearTimeout(press.current.timer);
        press.current.timer = window.setTimeout(() => {
          press.current.long = true;
          setMenuArmed(false);
          setSendMenu(true);
          const arm = () => window.setTimeout(() => setMenuArmed(true), 300);
          window.addEventListener("pointerup", arm, { once: true });
          window.addEventListener("pointercancel", arm, {
            once: true,
          });
        }, LONG_PRESS_MS);
      }}
      onPointerUp={() => window.clearTimeout(press.current.timer)}
      onPointerLeave={() => window.clearTimeout(press.current.timer)}
      onPointerCancel={() => window.clearTimeout(press.current.timer)}
      onContextMenu={(e) => onQueue && touch && e.preventDefault()}
      className={cn(
        "fd-hit fd-send h-8 w-8 select-none rounded-full [-webkit-touch-callout:none]",
        !beforeSend && "only-of-type:ml-auto",
        "max-md:size-[var(--phone-btn)] max-md:bg-foreground max-md:text-background max-md:hover:bg-foreground/90 max-md:disabled:opacity-100",
        expanded
          ? cn(
              "max-md:col-start-4 max-md:row-start-3",
              oneRow && "sideways:row-start-2",
            )
          : "max-md:col-start-4 max-md:row-start-1",
      )}
    >
      <ArrowUp
        strokeWidth={1.5}
        className="h-4 w-4 max-md:size-[var(--phone-icon)]"
      />
    </Button>
  );
  return (
    <form
      ref={form}
      onSubmit={submit}
      onFocus={() => setFocused(true)}
      onBlur={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null))
          setFocused(false);
      }}
      className={cn(
        "relative mx-auto w-full max-w-3xl px-4 pb-4 md:max-w-[var(--fd-column)] md:px-6 max-md:pb-2 max-md:[@media(display-mode:standalone)]:pb-[max(0.5rem,env(safe-area-inset-bottom))]",
        floating &&
          !expanded &&
          "max-md:absolute max-md:inset-x-0 max-md:bottom-0 max-md:z-10 max-md:bg-gradient-to-t max-md:from-background max-md:via-background/95 max-md:to-transparent max-md:pt-8",
        className,
      )}
    >
      {above}
      {readOnly && !expanded ? null : queue}
      {calling && voice ? (
        <VoiceStrip
          state={voice.state}
          engine={VOICE_ENGINES[voice.engine].name}
          onMute={voice.mute}
          onEnd={voice.end}
          onStage={voice.onStage}
        />
      ) : null}
      <div
        ref={box}
        hidden={calling}
        className={cn(
          "relative z-[1] rounded-2xl border border-border bg-card md:rounded-[var(--fd-radius-xl)] md:border-0 md:bg-[var(--fd-composer)]",
          "max-md:grid max-md:grid-cols-[auto_minmax(0,1fr)_auto_auto] max-md:items-center max-md:rounded-[var(--phone-radius)] max-md:border-0 max-md:bg-muted",
          expanded
            ? cn(
                "max-md:p-3",
                oneRow && "sideways:py-1 sideways:pl-2 sideways:pr-1.5",
              )
            : "max-md:h-[var(--phone-input)] max-md:pl-2 max-md:pr-1.5",
        )}
      >
        {attached || files.length ? (
          <div
            className={cn(
              "flex flex-col gap-2 px-3 pt-3 max-md:col-span-full max-md:px-1 max-md:pb-3 max-md:pt-1",
              oneRow && "sideways:row-start-1",
            )}
          >
            {attached ? <div className="flex">{attached}</div> : null}
            {files.length ? (
              <div className="flex flex-wrap gap-2">
                {files.map((f, i) =>
                  isInlineImage(f.type) ? (
                    <ChosenImage
                      key={chosenKey(f)}
                      file={f}
                      onOpen={() => setViewing(chosenKey(f))}
                      onRemove={() => onRemoveFile(i)}
                    />
                  ) : (
                    <ChosenFile
                      key={chosenKey(f)}
                      file={f}
                      onRemove={() => onRemoveFile(i)}
                    />
                  ),
                )}
              </div>
            ) : null}
          </div>
        ) : null}
        <LinkedTextarea
          textarea={field}
          value={text}
          provisional={live.provisional}
          autoFocus={autoFocus}
          enterKeyHint={phone ? "enter" : "send"}
          onChange={(e) => {
            // typing takes over from dictation: what was heard stays, and no later word overwrites the edit (the
            // phone mic's last words can still be on their way after a tap stopped it)
            if (live.active()) live.drop();
            dictation.stop();
            onText(e.target.value);
          }}
          onKeyDown={(e) => {
            if (
              e.key === "Enter" &&
              !e.shiftKey &&
              !e.nativeEvent.isComposing &&
              // a phone has no Shift+Enter: Return is a new line there, and Send sends
              !phone
            ) {
              e.preventDefault();
              if (onQueue && (e.metaKey || e.ctrlKey)) queueNow();
              else submit();
            }
          }}
          onPaste={(e) => {
            const pasted = Array.from(e.clipboardData.files);
            if (pasted.length === 0) return;
            // pasted text still goes into the box; only a file-only paste is taken over
            if (!e.clipboardData.types.includes("text/plain"))
              e.preventDefault();
            onAddFiles(pasted);
          }}
          rows={2}
          aria-label={label}
          data-chat-input={mainInput || undefined}
          // the bar over a phone's list only opens the chat, so no keyboard comes up with it
          readOnly={readOnly}
          onFocus={(e) => {
            // typing takes over from dictation, so speech never overwrites an edit (another chat box's Tap ends here)
            dictation.stop();
            live.claim();
            if (readOnly) {
              // not on to the form, which would count the bar as focused after this blur
              e.stopPropagation();
              e.currentTarget.blur();
              onOpenChat?.();
            }
          }}
          placeholder={placeholder}
          wrapperClassName={cn(
            "max-md:row-start-auto",
            expanded
              ? cn(
                  "max-md:col-span-full",
                  oneRow &&
                    "sideways:col-span-1 sideways:col-start-2 sideways:row-start-2",
                )
              : "max-md:col-start-2 max-md:row-start-1",
          )}
          className={cn(
            "max-h-60 min-h-[72px] resize-none border-0 bg-transparent px-4 py-3 shadow-none focus-visible:ring-0 md:text-[length:var(--fd-text-body)]",
            expanded
              ? cn(
                  "max-md:min-h-[72px] max-md:px-1",
                  oneRow &&
                    "sideways:max-h-[var(--phone-input)] sideways:min-h-[var(--phone-input)] sideways:py-[10px]",
                )
              : // the one-line bar holds no text (any text expands it), so only the placeholder keeps to one line
                "max-md:h-[var(--phone-input)] max-md:min-h-0 max-md:overflow-hidden max-md:whitespace-nowrap max-md:px-1 max-md:py-[10px]",
          )}
        />
        <div className="flex items-center gap-1 px-3 pb-3 max-md:contents">
          <input
            ref={picker}
            type="file"
            multiple
            hidden
            data-testid="chat-file-input"
            onChange={(e) => {
              const chosen = Array.from(e.target.files ?? []);
              e.target.value = ""; // the same file can be chosen again after removing it
              onAddFiles(chosen);
            }}
          />
          <div
            className={cn(
              // on a phone the gap keeps each 44 px tap area off its neighbour (globals.css)
              "flex items-center gap-1 max-md:gap-2",
              expanded
                ? cn(
                    "max-md:col-start-1 max-md:row-start-3",
                    oneRow && "sideways:row-start-2",
                  )
                : "max-md:col-start-1 max-md:row-start-1",
            )}
          >
            <Button
              type="button"
              variant="ghost"
              size="icon"
              aria-label="Add files"
              disabled={disabled}
              onClick={() => picker.current?.click()}
              className="fd-hit h-8 w-8 rounded-full max-md:size-[var(--phone-btn)] max-md:[&_svg]:size-5"
            >
              <Plus strokeWidth={1.5} className="h-4 w-4" />
            </Button>
            {tools}
          </div>
          {beforeSend ? (
            // a press here ends dictation first, so speech never sends the draft after it
            <div
              // on press, not release, so a silence timer can't send the draft while the button is held; a click covers keys
              onPointerDownCapture={stopSpeech}
              onClickCapture={stopSpeech}
              className={cn(
                "ml-auto flex items-center",
                expanded
                  ? cn(
                      "max-md:col-start-2 max-md:row-start-3 max-md:justify-self-end",
                      oneRow && "sideways:hidden",
                    )
                  : "max-md:hidden",
              )}
            >
              {beforeSend}
            </div>
          ) : null}
          {touch || liveOn ? (
            <Toggle
              render={<Button variant="ghost" size="icon" />}
              aria-label={listening ? "Stop dictating" : "Dictate"}
              pressed={listening}
              disabled={disabled}
              // the box keeps its focus and cursor, so the words land where the cursor is
              onMouseDown={(e) => liveOn && e.preventDefault()}
              onPressedChange={() => {
                if (liveOn) return live.toggle();
                // what is said is added after what is already typed; the text field is never focused, so no keyboard opens
                if (!dictation.listening) spokenOnto.current = text.trimEnd();
                dictation.toggle();
              }}
              className={cn(
                "fd-hit size-[var(--phone-btn)] rounded-full max-md:mr-2 [&_svg]:size-[var(--phone-icon)] md:size-8 md:text-muted-foreground md:[&_svg]:size-[var(--fd-icon)]",
                !beforeSend && "md:ml-auto",
                listening && "animate-pulse",
                liveOn && listening && "text-primary md:text-primary",
                expanded
                  ? cn(
                      "col-start-3 row-start-3",
                      oneRow && "sideways:row-start-2",
                    )
                  : "col-start-3 row-start-1",
              )}
            >
              <Mic strokeWidth={1.5} />
            </Toggle>
          ) : !hydrated ? (
            <span
              aria-hidden="true"
              className={cn(
                "hidden size-[var(--phone-btn)] [@media(any-pointer:coarse)]:block md:size-8",
                !beforeSend && "md:ml-auto",
                expanded
                  ? cn(
                      "col-start-3 row-start-3",
                      oneRow && "sideways:row-start-2",
                    )
                  : "col-start-3 row-start-1",
              )}
            />
          ) : null}
          {onQueue && !voiceFirst ? (
            <Tooltip>
              <TooltipTrigger render={sendButton} />
              <TooltipContent
                side="top"
                className="flex items-center gap-3 max-md:hidden"
              >
                <span className="flex items-center gap-1.5">
                  Send <Kbd>↵</Kbd>
                </span>
                <span className="flex items-center gap-1.5">
                  Queue
                  <KbdGroup>
                    <Kbd>{queueKey === "⌘↵" ? "⌘" : "Ctrl"}</Kbd>
                    <Kbd>↵</Kbd>
                  </KbdGroup>
                </span>
              </TooltipContent>
            </Tooltip>
          ) : (
            sendButton
          )}
        </div>
      </div>
      {shown >= 0 ? (
        <Suspense fallback={null}>
          <AttachmentEditor
            items={images}
            index={shown}
            onIndex={(i) => setViewing(images[i].key)}
            onEdited={(old, next) => {
              // an edited picture can come out larger than the one chosen, so the limits are checked again
              const problem = fileProblem(
                files.filter((f) => f !== old),
                [next],
              );
              if (problem) return problem;
              keepKey(old, next);
              onReplaceFile(old, next);
              return null;
            }}
            onRendering={(d) => setRendering((n) => n + d)}
            onClose={() => setViewing(null)}
            anchor={box}
          />
        </Suspense>
      ) : null}
      {voice?.state.problem && !calling ? (
        <p
          role="alert"
          className={cn(
            "mt-2 text-xs",
            voice.state.problem === "silence"
              ? "text-muted-foreground"
              : "text-destructive",
          )}
        >
          {VOICE_PROBLEMS[voice.state.problem]}
        </p>
      ) : null}
      {micProblem ? (
        // why the mic stopped or never started; it stays until the next tap, typing or sending
        <p role="alert" className="mt-2 text-xs text-destructive">
          {micProblem}
        </p>
      ) : liveOn && listening ? (
        <p
          role="status"
          className="mt-2 flex items-center gap-1.5 text-xs text-muted-foreground"
        >
          <span className="size-1.5 animate-pulse rounded-full bg-primary" />
          Listening. Tap the mic to stop.
        </p>
      ) : null}
      {status ? (
        <p
          role="status"
          className="mt-2 flex items-center gap-1.5 text-xs text-muted-foreground"
        >
          {status}
        </p>
      ) : null}
      {onQueue ? (
        <Drawer open={sendMenu} onOpenChange={setSendMenu}>
          <DrawerContent initialFocus="content">
            <DrawerHeader className="sr-only">
              <DrawerTitle>Send</DrawerTitle>
            </DrawerHeader>
            <div className="flex flex-col px-4 pb-[max(1.5rem,env(safe-area-inset-bottom))] pt-2">
              {(
                [
                  [
                    false,
                    ArrowUp,
                    "Send now",
                    "Front desk reads it after its current step",
                  ],
                  [
                    true,
                    ListPlus,
                    "Queue",
                    "Sent when Front desk finishes this turn",
                  ],
                ] as const
              ).map(([later, Icon, title, hint]) => (
                <button
                  key={title}
                  type="button"
                  onClick={() => {
                    if (!menuArmed) return;
                    setSendMenu(false);
                    if (later) queueNow();
                    else submit();
                  }}
                  className="flex items-center gap-3.5 rounded-2xl px-2 py-3.5 text-left [&+&]:border-t [&+&]:border-border"
                >
                  <span className="flex size-10 items-center justify-center rounded-full bg-muted">
                    <Icon strokeWidth={1.5} className="size-5" />
                  </span>
                  <span>
                    <span className="block text-[length:var(--fd-t-17)] font-semibold">
                      {title}
                    </span>
                    <span className="block text-sm text-muted-foreground">
                      {hint}
                    </span>
                  </span>
                </button>
              ))}
            </div>
          </DrawerContent>
        </Drawer>
      ) : null}
    </form>
  );
}

const LONG_PRESS_MS = 500;

/** ⌘↵ on Apple devices, Ctrl+↵ elsewhere; read after mount, as the server render cannot know the platform. */
function useQueueKey() {
  const [key, setKey] = useState("⌘↵");
  useEffect(() => {
    if (!/Mac|iPhone|iPad|iPod/.test(navigator.platform)) setKey("Ctrl+↵");
  }, []);
  return key;
}
