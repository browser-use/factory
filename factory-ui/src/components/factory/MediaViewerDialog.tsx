import {
  Check,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  Download,
  ExternalLink,
  Share,
} from "lucide-react";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { MediaPlayer } from "@/components/factory/MediaPlayer";
import { PhoneOverlay, useDrawers } from "@/components/factory/PhoneOverlay";
import { ZoomBox } from "@/components/factory/ZoomBox";
import type {
  ViewerItem,
  ViewerVersion,
} from "@/components/factory/MediaViewer";
import { artifactLink } from "@/lib/artifacts";
import type { ViewKind } from "@/lib/front-desk";
import { Drawer, DrawerContent, DrawerTitle } from "@/components/ui/drawer";
import { Menu, MenuContent, MenuItem, MenuTrigger } from "@/components/ui/menu";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { localTime } from "@/lib/time-zone";
import { useKeysBackFromFrame } from "@/hooks/use-keys-back-from-frame";

// The viewer itself, loaded when a file first opens, not with every page (web-desk-light); MediaViewer.tsx opens it.

const WHAT: Record<ViewKind, string> = {
  image: "Image",
  video: "Video",
  audio: "Voice clip",
  pdf: "PDF document",
  html: "Page",
  markdown: "Markdown",
  text: "Text",
};
/** What opens as a page in a new tab; a page or text downloads there instead (the dashboard never shows one bare). */
const opensInTab = (kind: ViewKind) => kind === "image" || kind === "pdf";

export type Shown = {
  items: ViewerItem[];
  index: number;
  footer?: ReactNode;
  open: boolean;
};

export function Viewer({
  shown,
  onIndex,
  onPick,
  onClose,
  returnFocus,
}: {
  shown: Shown | null;
  onIndex: (index: number) => void;
  /** Shows another version of the item in view. */
  onPick: (item: ViewerItem) => void;
  onClose: () => void;
  returnFocus: () => HTMLElement | null;
}) {
  const phone = useDrawers();
  // a click in a page's frame keeps Esc and the arrows working
  const content = useRef<HTMLDivElement>(null);
  useKeysBackFromFrame(content);
  const pressedBeside = useRef(false);
  const count = shown?.items.length ?? 0;
  const index = shown?.index ?? 0;
  useEffect(() => {
    if (!shown?.open || count < 2) return;
    const onKey = (e: KeyboardEvent) => {
      // the feedback box beside the file keeps its arrows for the caret
      const t = e.target;
      if (
        t instanceof HTMLElement &&
        (t.isContentEditable || t.closest("input, textarea, select"))
      )
        return;
      if (e.key === "ArrowLeft") onIndex((index + count - 1) % count);
      if (e.key === "ArrowRight") onIndex((index + 1) % count);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [shown, count, index, onIndex]);
  const item = shown?.items[index];
  // a phone gets round icon buttons; desktop keeps the words beside the icons
  const link = phone
    ? "flex size-[var(--phone-btn)] shrink-0 items-center justify-center rounded-full bg-muted [&_svg]:size-[var(--phone-icon)]"
    : "flex size-8 items-center justify-center rounded-full text-muted-foreground hover:bg-muted hover:text-foreground [&_svg]:size-[18px]";
  const versions = item?.versions ?? [];
  const pick = (v: ViewerVersion) => onPick({ ...v.item, versions });
  const links = item ? (
    <>
      {item.id ? (
        <ShareButton
          id={item.id}
          name={item.name}
          phone={phone}
          className={link}
        />
      ) : null}
      {!opensInTab(item.kind) ? null : (
        <a
          href={item.url}
          target="_blank"
          rel="noreferrer"
          aria-label="Open in new tab"
          title="Open in new tab"
          className={link}
        >
          <ExternalLink strokeWidth={1.5} aria-hidden="true" />
        </a>
      )}
      <a
        href={item.url}
        download={item.kind === "html" ? `${item.name}.html` : item.name}
        aria-label="Download"
        title="Download"
        className={link}
      >
        <Download strokeWidth={1.5} aria-hidden="true" />
      </a>
    </>
  ) : null;
  const body = item ? (
    // biome-ignore lint/a11y/noStaticElementInteractions: a click beside the picture closes it, as Esc and the close button do
    // biome-ignore lint/a11y/useKeyWithClickEvents: Esc closes it from the keyboard
    <div
      className="viewer-body relative min-h-0 flex-1"
      // on a computer, a click beside a picture closes it; the picture, its zoom buttons and the
      // arrows keep theirs, and a page or PDF fills the space, so it has nothing beside it; a phone closes as before
      // the press and the release both beside it, so a drag or selection that ends there doesn't close it
      onPointerDown={(e) => {
        pressedBeside.current = beside(e.target);
      }}
      onClick={
        phone || item.kind !== "image"
          ? undefined
          : (e) => {
              if (pressedBeside.current && beside(e.target)) onClose();
            }
      }
    >
      {item.kind === "video" || item.kind === "audio" ? (
        <MediaPlayer
          key={item.url}
          url={item.url}
          kind={item.kind}
          name={item.name}
          about={item.about}
          facts={item.facts}
        />
      ) : (
        <ZoomBox
          key={item.url}
          kind={item.kind}
          url={item.url}
          title={item.name}
          zoomable
          fit={!phone}
        />
      )}
      {count > 1 && phone ? (
        <>
          <NavButton
            side="left"
            label="Previous"
            onClick={() => onIndex((index + count - 1) % count)}
          />
          <NavButton
            side="right"
            label="Next"
            onClick={() => onIndex((index + 1) % count)}
          />
        </>
      ) : null}
    </div>
  ) : null;
  if (phone)
    return (
      <PhoneOverlay
        open={!!shown?.open}
        onClose={onClose}
        viewer
        returnFocus={returnFocus}
        title={item?.name ?? ""}
        subtitle={
          item && versions.length > 1 ? (
            <PhoneVersions item={item} versions={versions} onPick={pick} />
          ) : count > 1 ? (
            `${index + 1} of ${count}`
          ) : item ? (
            WHAT[item.kind]
          ) : (
            ""
          )
        }
        actions={links}
        footer={shown?.footer}
      >
        {body}
      </PhoneOverlay>
    );
  return (
    <Dialog open={!!shown?.open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent
        ref={content}
        className="left-0 top-0 flex h-dvh w-screen max-w-none translate-x-0 translate-y-0 flex-col gap-0 rounded-none p-0 sm:max-w-none sm:rounded-none"
        finalFocus={returnFocus}
      >
        {item ? (
          <>
            <div className="flex items-center gap-3 border-b border-border py-3 pl-4 pr-12">
              <DialogTitle className="min-w-0 truncate text-sm font-medium">
                {item.name}
              </DialogTitle>
              {versions.length > 1 ? (
                <VersionMenu item={item} versions={versions} onPick={pick} />
              ) : null}
              <span className="min-w-0 flex-1" />
              {count > 1 ? (
                <span className="flex items-center gap-1">
                  <button
                    type="button"
                    aria-label="Previous"
                    title="Previous"
                    onClick={() => onIndex((index + count - 1) % count)}
                    className={link}
                  >
                    <ChevronLeft strokeWidth={1.5} aria-hidden="true" />
                  </button>
                  <span className="min-w-14 text-center text-sm tabular-nums text-muted-foreground">
                    {index + 1} / {count}
                  </span>
                  <button
                    type="button"
                    aria-label="Next"
                    title="Next"
                    onClick={() => onIndex((index + 1) % count)}
                    className={link}
                  >
                    <ChevronRight strokeWidth={1.5} aria-hidden="true" />
                  </button>
                </span>
              ) : null}
              {links}
            </div>
            {body}
            {shown?.footer ? (
              <div className="mx-auto w-full max-w-3xl shrink-0 border-t border-border px-3 pt-3">
                {shown.footer}
              </div>
            ) : null}
          </>
        ) : null}
      </DialogContent>
    </Dialog>
  );
}

/** Whether a press is beside the picture in the viewer: not on it, its zoom buttons or the arrows. */
const beside = (t: EventTarget | null) =>
  t instanceof Element && !t.closest("img, button, .zoom-pill");

function NavButton({
  side,
  label,
  onClick,
}: {
  side: "left" | "right";
  label: string;
  onClick: () => void;
}) {
  const Icon = side === "left" ? ChevronLeft : ChevronRight;
  return (
    <button
      type="button"
      onClick={onClick}
      aria-label={label}
      className={`absolute top-1/2 z-10 flex h-9 w-9 -translate-y-1/2 items-center justify-center rounded-full bg-background/85 shadow hover:bg-background ${side === "left" ? "left-2" : "viewer-next right-2"}`}
    >
      <Icon className="h-5 w-5" aria-hidden="true" />
    </button>
  );
}

/** "v3 · 8 Nov 21:50 IST · what changed", for the version a row or the picker shows. */
const versionOf = (item: ViewerItem, versions: ViewerVersion[]) =>
  versions.find((v) => v.item.url === item.url) ?? versions[0];

/** A row's words: what changed (the first version says so), and the file's name when the version has several. */
function rowText(v: ViewerVersion, versions: ViewerVersion[]) {
  const files = versions.filter((x) => x.n === v.n);
  const first = files[0] === v;
  return [
    first && (v.changes || (v.n === 1 ? "First version" : "")),
    files.length > 1 && v.item.name,
  ]
    .filter(Boolean)
    .join(" · ");
}

function VersionRow({
  v,
  versions,
}: {
  v: ViewerVersion;
  versions: ViewerVersion[];
}) {
  const first = versions.find((x) => x.n === v.n) === v;
  return (
    <>
      <span className="font-semibold">{first ? `v${v.n}` : ""}</span>
      <span className="min-w-0">{rowText(v, versions)}</span>
      <span className="whitespace-nowrap text-xs text-muted-foreground">
        {first ? localTime(v.at) : ""}
        {first && v.n === versions[0].n ? " · Latest" : ""}
      </span>
    </>
  );
}

const ROW =
  "grid w-full grid-cols-[2.25rem_1fr_auto] items-baseline gap-2 text-left";

/** The version picker on a computer: a small "v7" button by the title that lists every version. */
function VersionMenu({
  item,
  versions,
  onPick,
}: {
  item: ViewerItem;
  versions: ViewerVersion[];
  onPick: (v: ViewerVersion) => void;
}) {
  const now = versionOf(item, versions);
  return (
    <Menu modal={false}>
      <MenuTrigger
        aria-label={`Version ${now.n} of ${versions[0].n}`}
        className="flex h-7 shrink-0 items-center gap-1 rounded-md border border-border px-2 text-xs font-medium hover:bg-muted"
      >
        v{now.n}
        <ChevronDown
          className="h-3.5 w-3.5"
          strokeWidth={1.5}
          aria-hidden="true"
        />
      </MenuTrigger>
      <MenuContent
        align="start"
        className="max-h-[70vh] w-[30rem] max-w-[90vw] overflow-y-auto"
      >
        {versions.map((v) => (
          <MenuItem
            key={v.item.url}
            onSelect={() => onPick(v)}
            aria-current={v.item.url === item.url ? "true" : undefined}
            className={`${ROW} aria-[current]:bg-muted`}
          >
            <VersionRow v={v} versions={versions} />
          </MenuItem>
        ))}
      </MenuContent>
    </Menu>
  );
}

/** The version picker on a phone: "v7 of 7" under the title opens a sheet of every version. */
function PhoneVersions({
  item,
  versions,
  onPick,
}: {
  item: ViewerItem;
  versions: ViewerVersion[];
  onPick: (v: ViewerVersion) => void;
}) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const now = versionOf(item, versions);
  return (
    <>
      <button
        ref={trigger}
        type="button"
        onClick={() => setOpen(true)}
        className="inline-flex max-w-full items-center gap-1 truncate"
      >
        <span className="font-medium text-foreground">
          v{now.n} of {versions[0].n}
        </span>
        <ChevronDown
          className="h-3.5 w-3.5 shrink-0"
          strokeWidth={1.5}
          aria-hidden="true"
        />
        <span className="truncate">· {localTime(now.at)}</span>
      </button>
      <Drawer open={open} onOpenChange={setOpen}>
        <DrawerContent
          className="pb-[max(1rem,env(safe-area-inset-bottom))]"
          finalFocus={() => trigger.current}
        >
          <DrawerTitle className="px-[var(--phone-gutter)] pt-3 pb-2 text-[length:var(--phone-title)]">
            Versions
          </DrawerTitle>
          <div className="overflow-y-auto px-2">
            {versions.map((v) => (
              <button
                key={v.item.url}
                type="button"
                aria-current={v.item.url === item.url ? "true" : undefined}
                onClick={() => {
                  onPick(v);
                  setOpen(false);
                }}
                className={`${ROW} rounded-lg px-3 py-3 text-[length:var(--phone-small)] aria-[current]:bg-muted`}
              >
                <VersionRow v={v} versions={versions} />
              </button>
            ))}
          </div>
        </DrawerContent>
      </Drawer>
    </>
  );
}

/** Shares a link to this file at this version: a phone's share sheet when it has one, else the link is copied. */
function ShareButton({
  id,
  name,
  phone,
  className,
}: {
  id: string;
  name: string;
  phone: boolean;
  className: string;
}) {
  const [said, setSaid] = useState("");
  useEffect(() => {
    if (!said) return;
    const t = setTimeout(() => setSaid(""), 2000);
    return () => clearTimeout(t);
  }, [said]);
  const share = async () => {
    const url = artifactLink(window.location.origin, id);
    if (phone && navigator.share) {
      // the person closing the sheet is not a failure
      await navigator.share({ title: name, url }).catch(() => {});
      return;
    }
    try {
      await navigator.clipboard.writeText(url);
      setSaid("Link copied");
    } catch {
      setSaid("Copy failed");
    }
  };
  const Icon = said === "Link copied" ? Check : Share;
  return (
    <>
      <button
        type="button"
        onClick={() => void share()}
        aria-label={said || "Share"}
        title={said || "Share"}
        className={className}
      >
        <Icon strokeWidth={1.5} aria-hidden="true" />
      </button>
      {said ? (
        <span className="pointer-events-none fixed bottom-[max(2rem,env(safe-area-inset-bottom))] left-1/2 z-[60] -translate-x-1/2 rounded-full bg-foreground px-4 py-2 text-sm font-medium text-background shadow-lg">
          {said}
        </span>
      ) : null}
      <span className="sr-only" aria-live="polite">
        {said}
      </span>
    </>
  );
}
