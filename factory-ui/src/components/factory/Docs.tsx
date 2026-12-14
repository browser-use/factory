import {
  ArrowUp,
  CaretDown,
  Check,
  Copy,
  ListBullets,
  MagnifyingGlass,
  TextAlignLeft,
} from "@phosphor-icons/react";
import type { MarkdownComponents } from "@tanstack/markdown/react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { createDrawerController } from "@ui-sdk/react/drawer";
import {
  type ComponentProps,
  createContext,
  isValidElement,
  memo,
  type ReactNode,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import { EmptyLine, ErrorLine, ReadState } from "@/components/factory/Card";
import { Shell } from "@/components/kx/Shell";
import { watchScroll } from "@/lib/watch-scroll";
import {
  MediaViewerProvider,
  useMediaViewer,
  type ViewerItem,
} from "@/components/factory/MediaViewer";
import { MessageMarkdown } from "@/components/factory/MessageMarkdown";
import { type Heading, OutlineLinks } from "@/components/factory/Outline";
import { ignoreKey } from "@/lib/keys";
import {
  Drawer,
  DrawerContent,
  DrawerDescription,
  DrawerTitle,
  DrawerTrigger,
} from "@/components/ui/drawer";
import { apiService } from "@/lib/api";
import { useDashboardRead } from "@/lib/dashboard-query";
import { DOCS_STALE_MS, useWarmDocs } from "@/lib/docs-warm";
import { count } from "@/lib/format";
import {
  DEFAULT_DOC,
  DOC_GROUPS,
  type Doc,
  type DocList,
  docBody,
  docFileKey,
  docFileUrl,
  docForName,
  docLink,
  docsKey,
  extraFile,
  searchDocs,
  skillFolder,
} from "@/lib/docs";

import { cn } from "@/lib/utils";
import { localTime } from "@/lib/time-zone";

/** The page's docs and where the open one is, for the Markdown's links. */
const Here = createContext<{
  from: string;
  docs: Doc[];
  open: (path: string, hash?: string) => void;
}>({ from: "", docs: [], open: () => {} });

/** A link in a doc: to another doc or a heading opens in place, another site in a new tab. A path that names no listed
 * doc stays text, so a link never leaves the docs for some other page here. */
function DocLink(props: ComponentProps<"a">) {
  const here = useContext(Here);
  const href = props.href ?? "";
  const hit = href ? docLink(here.from, href, here.docs) : null;
  if (!hit && /^(https?:|mailto:)/i.test(href))
    return <a {...props} target="_blank" rel="noopener noreferrer nofollow" />;
  if (!hit) return <span>{props.children}</span>;
  return (
    <a
      {...props}
      href={`/factory/docs?path=${encodeURIComponent(hit.path)}${hit.hash ? `#${hit.hash}` : ""}`}
      onClick={(e) => {
        if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
        e.preventDefault();
        here.open(hit.path, hit.hash);
      }}
    />
  );
}

/** Inline code that names a doc (a skill, AGENTS.md, a file beside this one) links to it. */
function DocCode(props: ComponentProps<"code">) {
  const here = useContext(Here);
  const text = typeof props.children === "string" ? props.children : "";
  const doc =
    text && !props.className ? docForName(here.from, text, here.docs) : null;
  if (!doc || doc.path === here.from) return <code {...props} />;
  return (
    <a
      href={`/factory/docs?path=${encodeURIComponent(doc.path)}`}
      className="doc-xref"
      onClick={(e) => {
        if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
        e.preventDefault();
        here.open(doc.path);
      }}
    >
      <code {...props} />
    </a>
  );
}

/** A heading's words, without its # anchor. */
const headingText = (n: ReactNode): string =>
  typeof n === "string" || typeof n === "number"
    ? String(n)
    : Array.isArray(n)
      ? n.map(headingText).join("")
      : isValidElement<{ children?: ReactNode; className?: string }>(n) &&
          n.props.className !== "doc-anchor"
        ? headingText(n.props.children)
        : "";

/** A Markdown h1 that only repeats the doc's title or description stays as an empty anchor, so the title shows once
 * and links to it still land. */
function DocH1(props: ComponentProps<"h1">) {
  const here = useContext(Here);
  const doc = here.docs.find((d) => d.path === here.from);
  const text = headingText(props.children).trim().toLowerCase();
  if (
    doc &&
    [doc.name, doc.title].some((t) => t?.trim().toLowerCase() === text)
  )
    return <span id={props.id} />;
  return <h1 {...props} />;
}

const markdown = {
  a: DocLink,
  code: DocCode,
  h1: DocH1,
} satisfies MarkdownComponents;

function SearchBox({
  value,
  onChange,
  inputRef,
}: {
  value: string;
  onChange: (v: string) => void;
  inputRef?: React.Ref<HTMLInputElement>;
}) {
  return (
    <label className="doc-search">
      <MagnifyingGlass aria-hidden="true" />
      <input
        ref={inputRef}
        type="search"
        enterKeyHint="search"
        aria-label="Search docs"
        placeholder="Search docs"
        value={value}
        onChange={(e) => onChange(e.target.value)}
      />
      {value ? null : <kbd>/</kbd>}
    </label>
  );
}

/** The grouped list, or the search's hits with a line of the text that matched. */
function DocNav({
  docs,
  q,
  current,
  folded,
  onPick,
}: {
  docs: Doc[];
  q: string;
  current: string;
  folded: boolean;
  onPick: (d: Doc, peers: Doc[]) => void;
}) {
  const hits = useMemo(() => searchDocs(docs, q), [docs, q]);
  const warm = useWarmDocs();
  if (!hits.length)
    return <EmptyLine className="p-2">Nothing matches that search.</EmptyLine>;
  return (
    <>
      {DOC_GROUPS.map(([group, label]) => {
        // a skill's other files (a tick, the design guidelines) show under it while it is open and not folded away, or
        // as search hits
        const open = folded ? "" : skillFolder(current);
        const rows = hits.filter(
          (h) =>
            h.doc.group === group &&
            (q.trim() || !extraFile(h.doc) || skillFolder(h.doc.path) === open),
        );
        if (!rows.length) return null;
        const peers = docs.filter((d) => d.group === group);
        return (
          <section key={group} aria-label={label}>
            <h2 className="doc-group">{label}</h2>
            <ul>
              {rows.map(({ doc, snippet }) => {
                const on = doc.path === current;
                return (
                  <li key={doc.path}>
                    <a
                      href={`/factory/docs?path=${encodeURIComponent(doc.path)}`}
                      aria-current={on ? "page" : undefined}
                      className={cn("doc-item", extraFile(doc) && "doc-sub")}
                      title={doc.title || doc.path}
                      onPointerEnter={() =>
                        doc.group !== "templates" && warm(doc.path)
                      }
                      onPointerDown={() =>
                        doc.group !== "templates" && warm(doc.path)
                      }
                      onFocus={() =>
                        doc.group !== "templates" && warm(doc.path)
                      }
                      onClick={(e) => {
                        if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey)
                          return;
                        e.preventDefault();
                        onPick(doc, peers);
                      }}
                    >
                      <span className="min-w-0">
                        <span className="block truncate">
                          {extraFile(doc) && !q.trim()
                            ? doc.name.slice(doc.name.indexOf("/") + 1)
                            : doc.name}
                        </span>
                        {snippet ? (
                          <span className="doc-snippet">{snippet}</span>
                        ) : null}
                      </span>
                    </a>
                  </li>
                );
              })}
            </ul>
          </section>
        );
      })}
    </>
  );
}

const GROUP_LABEL = Object.fromEntries(DOC_GROUPS) as Record<string, string>;

/** The doc's title, description and one quiet line of facts. */
function ReaderHead({ doc }: { doc: Doc }) {
  return (
    <>
      <h1 className="doc-title">{doc.name}</h1>
      {doc.title && doc.title !== doc.name ? (
        <p className="doc-desc">{doc.title}</p>
      ) : null}
      <p className="doc-meta">
        {[
          GROUP_LABEL[doc.group],
          `${count(doc.lines)} ${doc.lines === 1 ? "line" : "lines"}`,
          localTime(doc.modified) ? `updated ${localTime(doc.modified)}` : "",
        ]
          .filter(Boolean)
          .join(" · ")}
      </p>
    </>
  );
}

/** The doc's text; drawn again only when the doc changes, never as the outline follows the scroll. */
const ReaderBody = memo(function ReaderBody({ text }: { text: string }) {
  return (
    <MessageMarkdown
      text={docBody(text)}
      anchors
      plainCode
      className="doc-md"
      components={markdown}
    />
  );
});

/** The doc's h2 and h3 as drawn, with the ids its links use; the # anchor is left out of the text. */
function readHeadings(el: HTMLElement | null): Heading[] {
  if (!el) return [];
  return [...el.querySelectorAll<HTMLElement>("h2[id], h3[id]")].map((h) => ({
    id: h.id,
    level: h.tagName === "H3" ? 3 : 2,
    text: [...h.childNodes]
      .filter(
        (n) => !(n instanceof Element && n.classList.contains("doc-anchor")),
      )
      .map((n) => n.textContent)
      .join("")
      .trim(),
  }));
}

/** The box the doc scrolls in: its nearest scrolling ancestor, or null for the window. */
function scrollBox(el: HTMLElement | null): HTMLElement | null {
  for (let p = el?.parentElement; p; p = p.parentElement) {
    const y = getComputedStyle(p).overflowY;
    if ((y === "auto" || y === "scroll") && p.scrollHeight > p.clientHeight)
      return p;
  }
  return null;
}

/** The heading whose section is being read: the last one whose top has reached the line where a picked heading lands
 * (its scroll margin, just below the top bar), or the last heading once the doc is scrolled to its end. A picked heading
 * stays current while the page glides to it. */
function useCurrentHeading(headings: Heading[]) {
  const [current, setCurrent] = useState("");
  const held = useRef("");
  const release = useRef(0);
  const measureRef = useRef(() => {});
  useEffect(() => {
    held.current = "";
    if (!headings.length) return setCurrent("");
    const measure = () => {
      if (held.current) return;
      const first = document.getElementById(headings[0].id);
      const box = scrollBox(first);
      const top = box ? box.getBoundingClientRect().top : 0;
      const line =
        top +
        (first ? parseFloat(getComputedStyle(first).scrollMarginTop) || 0 : 0) +
        8;
      const end = box
        ? box.scrollTop + box.clientHeight >= box.scrollHeight - 2
        : window.scrollY + window.innerHeight >=
          document.documentElement.scrollHeight - 2;
      let at = headings[0].id;
      for (const h of headings) {
        const el = document.getElementById(h.id);
        if (el && el.getBoundingClientRect().top <= line) at = h.id;
      }
      setCurrent(end ? headings[headings.length - 1].id : at);
    };
    const letGo = (ms: number) => {
      clearTimeout(release.current);
      release.current = window.setTimeout(() => {
        held.current = "";
        scroll.schedule();
      }, ms);
    };
    measureRef.current = () => letGo(600);
    const scroll = watchScroll(measure, () => {
      // a glide to a picked heading is over once scrolling stops
      if (held.current) letGo(150);
    });
    return () => {
      scroll.stop();
      clearTimeout(release.current);
      held.current = "";
      measureRef.current = () => {};
    };
  }, [headings]);
  // a pick that needs no scroll still lets go
  const hold = (id: string) => {
    held.current = id;
    setCurrent(id);
    measureRef.current();
  };
  return [current, hold] as const;
}

/** Scroll to top and copy as Markdown. */
function DocActions({ text, onTop }: { text: string; onTop: () => void }) {
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return;
    const t = setTimeout(() => setCopied(false), 1500);
    return () => clearTimeout(t);
  }, [copied]);
  return (
    <div className="doc-actions">
      <button type="button" onClick={onTop}>
        <ArrowUp aria-hidden="true" />
        Scroll to top
      </button>
      <button
        type="button"
        onClick={() => {
          void navigator.clipboard
            ?.writeText(text)
            .then(() => setCopied(true))
            .catch(() => {});
        }}
      >
        {copied ? <Check aria-hidden="true" /> : <Copy aria-hidden="true" />}
        {copied ? "Copied" : "Copy as Markdown"}
      </button>
    </div>
  );
}

function Page({ list }: { list: DocList }) {
  const navigate = useNavigate();
  const search = useSearch({ from: "/factory/docs" });
  const viewer = useMediaViewer();
  const docs = list.items;
  const [q, setQ] = useState("");
  const [drawer, setDrawer] = useState(false);
  const [drawerController] = useState(createDrawerController);
  // the doc whose skill files were folded away by a click on the skill; any other doc shows its skill's files again
  const [closed, setClosed] = useState("");
  const searchRef = useRef<HTMLInputElement>(null);
  const top = useRef<HTMLDivElement>(null);
  const wanted = search.path ?? DEFAULT_DOC;
  const doc =
    docs.find((d) => d.path === wanted && d.group !== "templates") ??
    docs.find((d) => d.group !== "templates");
  const open = (path: string, hash = "", peers?: Doc[]) => {
    setDrawer(false);
    const d = docs.find((x) => x.path === path);
    if (d?.group === "templates")
      return openPage(d, peers ?? docs.filter((x) => x.group === "templates"));
    if (path === doc?.path && hash) {
      const smooth = !matchMedia("(prefers-reduced-motion: reduce)").matches;
      document.getElementById(hash)?.scrollIntoView({
        block: "start",
        behavior: smooth ? "smooth" : "auto",
      });
      history.replaceState(null, "", `#${hash}`);
      return;
    }
    navigate({
      from: "/factory/docs",
      to: "/factory/docs",
      search: { path: path === DEFAULT_DOC ? undefined : path },
      hash: hash || undefined,
    });
  };
  const openPage = (d: Doc, peers: Doc[]) => {
    const items: ViewerItem[] = peers.map((p) => ({
      url: docFileUrl(p.path, list.version),
      name: p.name,
      kind: "html",
    }));
    viewer(items, Math.max(0, peers.indexOf(d)));
  };
  // a template's own address (a bookmark, a new tab) opens it in the viewer over the docs
  const page = docs.find((d) => d.path === wanted && d.group === "templates");
  const pageOpened = useRef("");
  useEffect(() => {
    if (!page || pageOpened.current === page.path) return;
    pageOpened.current = page.path;
    openPage(
      page,
      docs.filter((x) => x.group === "templates"),
    );
  });
  // the open doc's text, read on its own at the list's version
  const file = useDashboardRead(
    docFileKey(doc?.path ?? "", list.version),
    (signal) =>
      apiService.getFrontDeskDocFile(doc?.path ?? "", list.version, signal),
    !!doc,
    { staleTime: DOCS_STALE_MS },
  );
  const text = file.data ?? "";
  const folded = !!doc && closed === doc.path;
  // leaving the folded doc unfolds it, so coming back (a link, Back) shows its skill's files again
  useEffect(() => {
    setClosed((c) => (c === doc?.path ? c : ""));
  }, [doc?.path]);
  const pick = (d: Doc, peers: Doc[]) => {
    if (d.group === "templates") return open(d.path, "", peers);
    // a click on the open skill folds its other files away, and the next one shows them again
    const folder = skillFolder(d.path);
    const files =
      !q.trim() &&
      !extraFile(d) &&
      folder === skillFolder(doc?.path ?? "") &&
      docs.some((x) => extraFile(x) && skillFolder(x.path) === folder);
    if (!files) return open(d.path);
    setClosed(folded ? "" : d.path);
    if (d.path !== doc?.path) open(d.path);
  };
  // a new doc starts at its top, or at the heading its link names, once its text is drawn
  const shown = useRef("");
  const drawn = text !== "";
  useEffect(() => {
    if (!drawn || shown.current === (doc?.path ?? "")) return;
    const first = !shown.current;
    shown.current = doc?.path ?? "";
    const hash = decodeURIComponent(window.location.hash.slice(1));
    const at = hash ? document.getElementById(hash) : null;
    // the first doc opens where the page is, unless its link names a heading
    if (at) at.scrollIntoView({ block: "start" });
    else if (!first) top.current?.scrollIntoView({ block: "start" });
  }, [doc?.path, drawn]);
  // / searches, as on most docs sites
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (
        e.key !== "/" ||
        ignoreKey(e) ||
        document.querySelector('[data-slot="drawer-content"][data-open]')
      )
        return;
      e.preventDefault();
      searchRef.current?.focus();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);
  // the links reach the latest open through a ref, so typing a search never draws the doc again
  const body = useRef<HTMLDivElement>(null);
  const [headings, setHeadings] = useState<Heading[]>([]);
  const [fold, setFold] = useState(false);
  // the outline is read from the drawn doc, so it names exactly the ids the doc's links use; a new doc starts folded
  useEffect(() => {
    setHeadings(readHeadings(body.current));
    setFold(false);
  }, [doc?.path, text]);
  const [current, holdHeading] = useCurrentHeading(headings);
  const toTop = () => {
    top.current?.scrollIntoView({ block: "start" });
    history.replaceState(
      null,
      "",
      window.location.pathname + window.location.search,
    );
  };
  const toHeading = (id: string) => {
    setFold(false);
    holdHeading(id);
    // on a phone the opened outline sits above the doc: scroll once it has closed, or the heading lands off by its height
    requestAnimationFrame(() => opener.current(doc?.path ?? "", id));
  };
  const opener = useRef(open);
  opener.current = open;
  const from = doc?.path ?? "";
  const here = useMemo(
    () => ({
      from,
      docs,
      open: (path: string, hash?: string) => opener.current(path, hash),
    }),
    [from, docs],
  );
  return (
    <Here.Provider value={here}>
      <div ref={top} className="doc-page">
        <nav className="doc-side" aria-label="Docs">
          <SearchBox value={q} onChange={setQ} inputRef={searchRef} />
          <DocNav
            docs={docs}
            q={q}
            current={doc?.path ?? ""}
            folded={folded}
            onPick={pick}
          />
        </nav>
        <div className="doc-main">
          <div className="doc-phonebar">
            <DrawerTrigger controller={drawerController} className="doc-pill">
              <ListBullets aria-hidden="true" />
              All docs
            </DrawerTrigger>
            <DrawerTrigger
              controller={drawerController}
              className="doc-pill doc-pill-grow"
            >
              <MagnifyingGlass aria-hidden="true" />
              Search
            </DrawerTrigger>
          </div>
          {doc ? (
            <article className="doc-read">
              <ReaderHead doc={doc} />
              {doc ? (
                <Collapsible
                  open={fold}
                  onOpenChange={setFold}
                  className="doc-fold"
                >
                  <CollapsibleTrigger className="doc-fold-bar">
                    <TextAlignLeft aria-hidden="true" />
                    On this page
                    <span className="doc-fold-at">
                      {headings.find((h) => h.id === current)?.text}
                    </span>
                    <CaretDown aria-hidden="true" className="doc-fold-caret" />
                  </CollapsibleTrigger>
                  <CollapsibleContent className="doc-fold-body">
                    <OutlineLinks
                      headings={headings}
                      current={current}
                      onPick={toHeading}
                    />
                    {headings.length ? <div className="doc-toc-sep" /> : null}
                    <DocActions text={text} onTop={toTop} />
                  </CollapsibleContent>
                </Collapsible>
              ) : null}
              <div ref={body}>
                {file.isError && !file.data ? (
                  <ErrorLine
                    what="This doc"
                    className="p-2"
                    onRetry={file.refetch}
                  />
                ) : (
                  <ReaderBody text={text} />
                )}
              </div>
            </article>
          ) : null}
        </div>
        {doc ? (
          <aside className="doc-toc" aria-label="On this page">
            {headings.length ? (
              <>
                <h2 className="doc-toc-head">On this page</h2>
                <OutlineLinks
                  headings={headings}
                  current={current}
                  onPick={toHeading}
                />
                <div className="doc-toc-sep" />
              </>
            ) : null}
            <DocActions text={text} onTop={toTop} />
          </aside>
        ) : null}
      </div>
      <Drawer
        controller={drawerController}
        open={drawer}
        onOpenChange={setDrawer}
      >
        <DrawerContent className="doc-drawer">
          <DrawerTitle className="sr-only">All docs</DrawerTitle>
          <DrawerDescription className="sr-only">
            The factory's rules, skills, reference and templates
          </DrawerDescription>
          <div className="doc-drawer-body">
            <SearchBox value={q} onChange={setQ} />
            <DocNav
              docs={docs}
              q={q}
              current={doc?.path ?? ""}
              folded={folded}
              onPick={pick}
            />
          </div>
        </DrawerContent>
      </Drawer>
    </Here.Provider>
  );
}

/** The factory's rules, skills, reference and card templates, read from software-factory main as the factory runs it. */
export default function Docs() {
  const res = useDashboardRead(docsKey, (signal) =>
    apiService.getFrontDeskDocs(signal),
  );
  let body: ReactNode;
  if (!res.data)
    body = <ReadState q={res} what="Docs" reading="Loading docs…" />;
  else if (!res.data.items.length)
    body = <EmptyLine className="empty">No docs yet.</EmptyLine>;
  else body = <Page list={res.data} />;
  return (
    <MediaViewerProvider>
      <Shell title="Docs" sub="The factory's rules, skills and reference">
        <div className={cn("doc-root")}>{body}</div>
      </Shell>
    </MediaViewerProvider>
  );
}
