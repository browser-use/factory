import { queryOptions, useQuery } from "@tanstack/react-query";
import { FileText } from "lucide-react";
import {
  type CSSProperties,
  type ReactNode,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import type { Zoom, ZoomInput } from "@/components/factory/ZoomBox";
import { CardCommentContext } from "@/components/factory/CardComments";
import { parsePick } from "@/lib/card-comment";
import { Skeleton } from "@/components/ui/skeleton";
import {
  hasDarkLook,
  lookStyle,
  type PageLook,
  usePageLook,
} from "@/lib/card-theme";
import { cn } from "@/lib/utils";
import { inSafariWebApp } from "@/lib/external-links";

/** The dashboard's CDN replaces every response's policy with its own, so the raw file only ever downloads and the policy
 * travels with the frame. The sandbox blocks the card's scripts and any access to this origin; the policy blocks the
 * network. The base target turns a link into a new tab (frameSandbox), which only a person's click opens: nothing in the
 * card can open one by itself, as its scripts never run. */
const POLICY =
  "default-src 'none'; style-src 'unsafe-inline'; img-src data:; media-src data:; font-src data:";

/** Runs first in every frame that runs our scripts. A frame allowed to run scripts keeps that right on whatever page it
 * moves to, but not this frame's policy, so the card must never move it: every link click (HTML, SVG or image-map, by
 * mouse, key or middle button) is cancelled here, and a web link is opened by us in a new tab instead, with no opener and
 * no referrer whatever target, rel or referrerpolicy the card gave it (in a Safari web app, which opens a new tab inside
 * the app, the window around the page hands the link to the default browser instead: external-links), a link to a place
 * in the card (#id) scrolls there,
 * and a click on a clip inside a link opens nothing, so the clip's own player has it. What this listener cannot see (a meta refresh, a link inside a
 * shadow root, a nested frame) gets no scripts at all (frameScripts). closestOf, attrOf and openTab are taken before the
 * card is parsed, as the card could hide an element's own (a form's closest is its field of that name). */
const FRAME_LINKS = `const closestOf = Function.prototype.call.bind(Element.prototype.closest);
const attrOf = Function.prototype.call.bind(Element.prototype.getAttribute);
const openTab = open;
const byId = document.getElementById.bind(document);
const scrollToPlace = Function.prototype.call.bind(Element.prototype.scrollIntoView);
const toParent = parent.postMessage.bind(parent);
let appOrigin = null;
addEventListener("message", (e) => {
  if (e.source === parent && typeof e.data?.handOffLinks === "string") appOrigin = e.data.handOffLinks;
});
const onLink = (e) => {
  const link = e.target instanceof Element && closestOf(e.target, "a, area");
  if (!link || (e.type === "auxclick" && e.button !== 1)) return;
  e.preventDefault();
  if (closestOf(e.target, "video")) return;
  const href = attrOf(link, "href") ?? attrOf(link, "xlink:href");
  if (href !== null && href.startsWith("#")) {
    let to = null;
    try {
      to = byId(decodeURIComponent(href.slice(1)));
    } catch {}
    if (to) scrollToPlace(to);
    return;
  }
  let url = null;
  try {
    url = href === null ? null : new URL(href, document.baseURI);
  } catch {}
  if (!url || !/^https?:$/.test(url.protocol)) return;
  if (appOrigin !== null && url.origin !== appOrigin) toParent({ frameLink: url.href }, "*");
  else openTab(url.href, "_blank", "noopener,noreferrer");
};
addEventListener("click", onLink, true);
addEventListener("auxclick", onLink, true);`;

/** Runs last in every frame that runs our scripts: it tells the window around the page whenever text is selected in it
 * or no longer is (useKeysBackFromFrame), so selected text takes the keyboard and ⌘C copies it; Esc first clears the
 * selection, which gives the keyboard back. With no selection, the phone Inbox can handle Esc itself. */
const FRAME_SELECT = `(() => {
  // taken before the card is parsed, like FRAME_LINKS' helpers
  const selection = getSelection.bind(window);
  const selected = () => !selection().isCollapsed;
  const tell = () => parent.postMessage({ frameSelected: selected() }, "*");
  document.addEventListener("selectionchange", tell);
  addEventListener("keydown", (e) => {
    if (e.key !== "Escape" || e.defaultPrevented || e.isComposing) return;
    if (!selected()) return parent.postMessage({ frameEscape: true }, "*");
    e.preventDefault();
    selection().removeAllRanges();
  });
})();`;

/** Runs first in a card's frame inside the card window or phone card (CardComments): in Comment mode, which the window
 * turns on and off by message, the element under the pointer is outlined, and a click or tap on it does nothing in the
 * page (no link, clip or button reacts: this listener runs before FRAME_LINKS' and stops the event)
 * but tells the window what was picked (parsePick) under a new id. The window sends back its pins (id, number, sent) and
 * they are drawn on their elements, so they scroll with the page; Esc tells the window to stop. Our marks are plain
 * elements styled inline, appended to the root, and the helpers are taken before the card is parsed, as the card could
 * hide an element's own. The frame's sandbox and policy are unchanged. */
const FRAME_COMMENT = `(() => {
  // an element's own getter, from Element where it lives there, else Node, never from the element itself
  const get = (name) =>
    Function.prototype.call.bind((Object.getOwnPropertyDescriptor(Element.prototype, name) ?? Object.getOwnPropertyDescriptor(Node.prototype, name)).get);
  const parentOf = get("parentElement");
  const childrenOf = get("children");
  const nameOf = get("localName");
  const textOf = get("textContent");
  const attr = Function.prototype.call.bind(Element.prototype.getAttribute);
  const rectOf = Function.prototype.call.bind(Element.prototype.getBoundingClientRect);
  const order = Function.prototype.call.bind(Node.prototype.compareDocumentPosition);
  const append = Function.prototype.call.bind(Node.prototype.appendChild);
  const connected = get("isConnected");
  const all = Document.prototype.querySelectorAll.bind(document);
  const make = Document.prototype.createElement.bind(document);
  const root = document.documentElement;
  let on = false, pins = [], cursor = null;
  const picked = new Map();
  const ours = new WeakSet();
  const mark = (css) => {
    const d = make("div");
    d.style.cssText = "all:initial;position:absolute;pointer-events:none;z-index:2147483647;display:none;" + css;
    ours.add(d);
    return d;
  };
  const hover = mark("outline:2px dashed #b8532b;outline-offset:2px;border-radius:3px");
  const put = (d) => { if (parentOf(d) !== root) append(root, d); };
  // the page's zoom (FRAME_ZOOM sets it on the root): a box is measured zoomed, and a mark inside the root is zoomed again
  const zoomOf = () => Number(root.style.zoom) || 1;
  const cover = (d, el) => {
    const r = rectOf(el), z = zoomOf();
    d.style.left = (r.left + scrollX) / z + "px";
    d.style.top = (r.top + scrollY) / z + "px";
    d.style.width = r.width / z + "px";
    d.style.height = r.height / z + "px";
    d.style.display = "block";
  };
  // the element a pointer is on: never one of our marks, the root or the body
  const pick = (t) => {
    if (!(t instanceof Element) || ours.has(t)) return null;
    return t === root || t === document.body ? null : t;
  };
  const words = (el) => {
    const n = nameOf(el);
    const t = n === "img" ? attr(el, "alt") || "" : textOf(el) || "";
    return t.replace(/\\s+/g, " ").trim().slice(0, 160);
  };
  const heading = (el) => {
    let h2 = "";
    for (const h of all("h2")) if (h === el || order(h, el) & Node.DOCUMENT_POSITION_FOLLOWING) h2 = words(h);
    return h2;
  };
  const ident = /^[A-Za-z_][\\w-]*$/;
  const path = (el) => {
    const parts = [];
    for (let e = el; e && e !== root && e !== document.body && parts.length < 4; e = parentOf(e)) {
      let p = nameOf(e);
      const id = attr(e, "id");
      if (id && ident.test(id)) { parts.unshift(p + "#" + id); break; }
      const c = (attr(e, "class") || "").split(/\\s+/).find((k) => ident.test(k));
      if (c) p += "." + c;
      const up = parentOf(e);
      if (up) {
        const kids = [...childrenOf(up)];
        if (kids.filter((k) => nameOf(k) === nameOf(e)).length > 1) p += ":nth-child(" + (kids.indexOf(e) + 1) + ")";
      }
      parts.unshift(p);
    }
    return parts.join(" > ");
  };
  const draw = () => {
    for (const p of pins) {
      const el = picked.get(p.id);
      // out of Comment mode the page shows as it was drawn
      if (!on || !el || !connected(el)) { p.box.remove(); p.badge.remove(); continue; }
      put(p.box); put(p.badge);
      cover(p.box, el);
      p.box.style.display = p.sent ? "none" : "block";
      p.badge.style.display = "block";
      const r = rectOf(el);
      const z = zoomOf();
      p.badge.style.left = Math.max(0, Math.min((r.right + scrollX) / z - 6, root.scrollWidth / z - 26)) + "px";
      p.badge.style.top = Math.max(0, (r.top + scrollY) / z - 20) + "px";
    }
  };
  const stopped = (e) => {
    if (!on) return false;
    e.preventDefault();
    e.stopImmediatePropagation();
    return true;
  };
  const choose = (el) => {
    if (!el) return;
    const id = Math.random().toString(36).slice(2, 10) || "x";
    picked.set(id, el);
    parent.postMessage({ commentPick: { id, tag: nameOf(el), text: words(el), h2: heading(el), path: path(el) } }, "*");
  };
  addEventListener("click", (e) => {
    if (stopped(e)) choose(pick(e.target));
  }, true);
  for (const t of ["auxclick", "dblclick", "submit"]) addEventListener(t, stopped, true);
  addEventListener("mouseover", (e) => {
    const el = on && pick(e.target);
    if (!el) { hover.style.display = "none"; return; }
    put(hover);
    cover(hover, el);
  }, true);
  root.addEventListener("mouseleave", () => { hover.style.display = "none"; });
  addEventListener("keydown", (e) => {
    if (!on) return;
    // Enter or Space on a focused part picks it, before the part's own keys (a clip would play)
    if ((e.key === "Enter" || e.key === " ") && pick(e.target)) {
      e.preventDefault();
      e.stopImmediatePropagation();
      return choose(pick(e.target));
    }
    if (e.key !== "Escape") return;
    e.preventDefault();
    e.stopImmediatePropagation();
    parent.postMessage({ commentEsc: true }, "*");
  }, true);
  addEventListener("resize", draw);
  // a pin on a sticky or fixed part moves with it
  addEventListener("scroll", draw, { capture: true, passive: true });
  addEventListener("load", draw);
  addEventListener("toggle", draw, true);
  addEventListener("message", (e) => {
    if (e.source !== parent) return;
    if (typeof e.data?.commentMode === "boolean") {
      // the window learns that this page can take comments (a page that gets no scripts never answers)
      parent.postMessage({ commentReady: true }, "*");
      const next = e.data.commentMode;
      // the page's own cursor comes back when Comment mode ends; a page never put in it keeps its cursor untouched
      if (next && !on) { cursor = root.style.cursor; root.style.cursor = "crosshair"; }
      if (!next && on) { root.style.cursor = cursor ?? ""; hover.remove(); }
      on = next;
      draw();
    }
    const next = e.data?.commentPins;
    if (!Array.isArray(next)) return;
    for (const p of pins) { p.box.remove(); p.badge.remove(); }
    pins = next.filter((p) => typeof p?.id === "string" && Number.isInteger(p.n)).map((p) => {
      const sent = p.sent === true;
      const box = mark("outline:2px solid #b8532b;outline-offset:2px;border-radius:3px;background:rgb(184 83 43/.06)");
      const badge = mark("width:24px;height:24px;border-radius:50% 50% 50% 4px;background:" + (sent ? "#2a241f" : "#b8532b") +
        ";color:#fff;font:600 12px/24px system-ui,sans-serif;text-align:center;box-shadow:0 2px 6px rgb(0 0 0/.25)");
      badge.textContent = String(p.n);
      return { id: p.id, sent, box, badge };
    });
    draw();
  });
})();`;

/** A card's frame opens a person's click on a link in a new tab, as an ordinary page outside the sandbox; the frame gets
 * no forms, no top navigation and no access to this origin. allow-scripts joins only for our own scripts (frameScripts). */
export function frameSandbox(scripts: string) {
  const popups = "allow-popups allow-popups-to-escape-sandbox";
  return scripts ? `allow-scripts ${popups}` : popups;
}

/** The most a card page opens zoomed to fill its frame (FRAME_ZOOM), and the room around its column at that fit: the
 * column takes 1 / FIT_ROOM of the frame's width, to fit the frame. */
export const MAX_FIT = 2;
export const FIT_ROOM = 1.25;

/** Runs inside a zoomable page's frame, the only script there (the policy admits it by nonce, so the page's own scripts and
 * inline handlers stay blocked): it hands a pinch, Safari gesture or ⌘+/⌘−/⌘0 to the dialog instead of letting the browser
 * zoom everything, and applies the level the dialog sends back to the page, times the fit it opened at, keeping the point
 * under the pinch in place. */
const FRAME_ZOOM = `(() => {
  const fitting = __FIT__;
  const send = (zoomInput) => parent.postMessage({ zoomInput }, "*");
  let gesture = false;
  addEventListener("wheel", (e) => {
    if (!e.ctrlKey) return;
    e.preventDefault();
    if (!gesture) send({ wheel: e.deltaY, x: e.clientX, y: e.clientY });
  }, { passive: false });
  for (const t of ["gesturestart", "gesturechange", "gestureend"])
    addEventListener(t, (e) => {
      e.preventDefault();
      gesture = t !== "gestureend";
      if (t === "gesturestart") send({ start: true, x: e.clientX, y: e.clientY });
      if (t === "gesturechange") send({ scale: e.scale, x: e.clientX, y: e.clientY });
    });
  addEventListener("keydown", (e) => {
    if (!(e.metaKey || e.ctrlKey) || e.altKey || !["=", "+", "-", "0"].includes(e.key)) return;
    e.preventDefault();
    send({ key: e.key, x: innerWidth / 2, y: innerHeight / 2 });
  });
  // an image the card enlarges (details.zoom, the templates' tap-to-enlarge) closes on Esc before the dialog does: the
  // dialog holds the keyboard, so the frame says when one is open and closes them when asked; with the keyboard here,
  // Esc closes them itself. Taken before the card is parsed, as a named element could hide the document's own.
  const opened = Document.prototype.querySelectorAll.bind(document, "details.zoom[open]");
  const shut = () => opened().forEach((d) => Element.prototype.removeAttribute.call(d, "open"));
  const tell = () => parent.postMessage({ enlarged: opened().length > 0 }, "*");
  addEventListener("toggle", tell, true);
  // each new page says where it stands, also when it arrives with an image already open
  addEventListener("DOMContentLoaded", tell);
  addEventListener("keydown", (e) => {
    if (e.key !== "Escape" || !opened().length) return;
    e.preventDefault();
    e.stopPropagation();
    shut();
  });
  addEventListener("message", (e) => {
    if (e.source === parent && e.data?.unzoom === true) shut();
  });
  // a card page is drawn for one column (main's max-width: 680 px in templates/artifacts/artifact.css); a wider frame
  // opens it zoomed so the column fills most of the width, and the dialog's levels count from that
  // fit: its 100% is the fit. A page without such a column keeps 1. Taken before the card is parsed (see opened).
  const root = document.documentElement;
  const find = Document.prototype.querySelector.bind(document);
  const bodyOf = Object.getOwnPropertyDescriptor(Document.prototype, "body").get.bind(document);
  let fit = 1, level = 1;
  // the body's own overflow-x (value and priority) while it is opened up, to put back at the fit
  let clipped;
  const fitOf = () => {
    // an HTML main only: an svg element of that name is no column
    const main = fitting && find("main");
    if (main && main.namespaceURI !== "http://www.w3.org/1999/xhtml") return 1;
    const width = main ? getComputedStyle(main).maxWidth : "";
    const column = /^[0-9.]+px$/.test(width) ? parseFloat(width) : 0;
    return column > 0 ? Math.min(${MAX_FIT}, Math.max(1, innerWidth / (column * ${FIT_ROOM}))) : 1;
  };
  const apply = (x, y) => {
    // the templates clip what passes the sides (body overflow-x: clip); zoomed in past the fit a wide table or picture
    // can, so then the page scrolls sideways and the point under a pinch stays put; back at the fit its own setting returns
    const body = bodyOf();
    if (body && level > 1 && clipped === undefined) {
      clipped = [body.style.getPropertyValue("overflow-x"), body.style.getPropertyPriority("overflow-x")];
      body.style.setProperty("overflow-x", "visible", "important");
    } else if (body && level <= 1 && clipped !== undefined) {
      body.style.setProperty("overflow-x", clipped[0], clipped[1]);
      clipped = undefined;
    }
    const was = Number(root.style.zoom) || 1;
    const k = (fit * level) / was;
    if (k === 1) return;
    const sx = scrollX + x, sy = scrollY + y;
    root.style.zoom = String(fit * level);
    scrollTo(sx * k - x, sy * k - y);
  };
  addEventListener("DOMContentLoaded", () => {
    fit = fitOf();
    apply(0, 0);
  });
  addEventListener("resize", () => {
    fit = fitOf();
    apply(0, 0);
  });
  addEventListener("message", (e) => {
    if (e.source !== parent || typeof e.data?.zoom !== "number") return;
    level = e.data.zoom;
    apply(e.data.x, e.data.y);
  });
})();`;

/** Runs inside a page's frame beside FRAME_ZOOM, when the page has an outline (OutlinedPage): it reports the page's h2
 * headings that are shown (read again as it measures) and the one being read (the last whose top has reached the frame's top, or the last once scrolled to the end),
 * and scrolls to a heading the outline picks (-1 is the top). A picked heading stays current while the page glides to it. */
const FRAME_OUTLINE = `(() => {
  let heads = [], names = [], at = -1, held = false, timer = 0, frame = 0;
  const send = () => parent.postMessage({ outline: { headings: names, at } }, "*");
  // read each time, as a page drawn before it is shown (one the viewer already had) has no headings laid out yet
  const read = () => {
    heads = [...document.querySelectorAll("h2")].filter((h) => h.getClientRects().length);
    const next = heads.map((h) => h.textContent.replace(/\\s+/g, " ").trim());
    if (next.join("\\n") !== names.join("\\n")) { names = next; at = -1; }
  };
  const measure = () => {
    frame = 0;
    if (held) return;
    read();
    if (!heads.length) return;
    const root = document.scrollingElement || document.documentElement;
    let i = 0;
    heads.forEach((h, k) => { if (h.getBoundingClientRect().top <= 24) i = k; });
    if (root.scrollTop + root.clientHeight >= root.scrollHeight - 2) i = heads.length - 1;
    if (i !== at) { at = i; send(); }
  };
  const letGo = (ms) => {
    clearTimeout(timer);
    timer = setTimeout(() => { held = false; measure(); }, ms);
  };
  addEventListener("DOMContentLoaded", measure);
  addEventListener("scroll", () => {
    if (held) letGo(150);
    else frame ||= requestAnimationFrame(measure);
  }, { passive: true });
  addEventListener("resize", () => { frame ||= requestAnimationFrame(measure); });
  addEventListener("message", (e) => {
    if (e.source !== parent) return;
    // the parent may start listening after the first report (a page it already had draws at once): it asks again
    if (e.data?.outlineAsk) {
      at = -1;
      return measure();
    }
    const to = e.data?.outlineTo;
    if (typeof to !== "number") return;
    const behavior = matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth";
    held = true;
    letGo(600);
    if (to < 0) {
      at = 0;
      send();
      return scrollTo({ top: 0, behavior });
    }
    if (!heads[to]) return;
    at = to;
    send();
    heads[to].scrollIntoView({ block: "start", behavior });
  });
})();`;

/** Runs inside a page's frame when the page has a clip: every clip plays in the browser's own player, with its scrubber,
 * time, volume, full screen and speed. Older pages may carry a sheet that hid that player and
 * drew a play button of its own (templates/artifacts/artifact.css); the style here undoes both, its selectors one step
 * more specific than the sheet's. The root's getter is taken before the card is parsed, as a named element could hide
 * the document's own. */
const FRAME_MEDIA = `(() => {
  const root = Object.getOwnPropertyDescriptor(Document.prototype, "documentElement").get.call(document);
  const style = document.createElement("style");
  style.textContent = "html video::-webkit-media-controls,html video::-webkit-media-controls-start-playback-button{display:revert!important}" +
    "html :is(.panel,figure)>video{cursor:auto}html :is(.panel,figure):has(>video)::after{display:none!important}";
  root.append(style);
  const init = () => document.querySelectorAll("video").forEach((v) => {
    v.controls = true;
    v.playsInline = true;
  });
  if (document.readyState === "loading") addEventListener("DOMContentLoaded", init); else init();
})();`;

/** Body children that draw nothing by themselves. */
const SILENT = new Set(["SCRIPT", "STYLE", "TEMPLATE", "TITLE", "#comment"]);

/** The least of a parsed node blankBody reads, so a test can hand it plain objects. */
export type PageNode = { nodeName: string; textContent: string | null };

/** Whether a page's body, as the browser parsed it, draws nothing: no element other than a script, style, template or
 * title, and no text. A style, script or title left open swallows the rest of the page, so its body comes out empty:
 * an unclosed style element can hide the page. */
export function blankBody(body: { childNodes: ArrayLike<PageNode> } | null) {
  return Array.from(body?.childNodes ?? []).every((n) =>
    n.nodeName === "#text" ? !n.textContent?.trim() : SILENT.has(n.nodeName),
  );
}

/** Sets the page's look when the Factory's changes (usePageLook): its theme and the card sheet's variables, so the page
 * keeps its scroll, clips and state instead of being written again. Only the frame's parent is heard. */
const FRAME_THEME = `(() => {
  const root = document.documentElement;
  let set = Array.from(root.style);
  addEventListener("message", (e) => {
    const l = e.source === parent && e.data?.pageLook;
    if (!l || (l.theme !== "light" && l.theme !== "dark") || !l.vars || typeof l.vars !== "object") return;
    root.setAttribute("data-theme", l.theme);
    if (l.report === "quiet" || l.report === "artifact") root.setAttribute("data-report", l.report);
    for (const k of set) root.style.removeProperty(k);
    set = [];
    for (const [k, v] of Object.entries(l.vars)) if (typeof v === "string") { root.style.setProperty(k, v); set.push(k); }
  });
})();`;

/** A page's sections as its frame reports them: its h2 headings and the index of the one being read. */
export type PageOutline = { headings: string[]; at: number };

/** Sends the dialog's zoom level into a page's frame, with the point to keep in place in the frame's own terms. */
function postZoom(frame: HTMLIFrameElement | null, zoom?: Zoom) {
  if (!frame?.contentWindow || !zoom) return;
  const r = frame.getBoundingClientRect();
  frame.contentWindow.postMessage(
    { zoom: zoom.level, x: zoom.x - r.left, y: zoom.y - r.top },
    "*",
  );
}

/** The width pages are designed for; a live preview lays the page out at this width and scales it down to its box. */
const PHONE_WIDTH = 393;

async function readFile(url: string) {
  const r = await fetch(url);
  if (!r.ok) throw new Error(`HTTP ${r.status}`);
  return r;
}

/** Stored pages rewritten in place keep their address, which the service marks immutable for
 * a day; a new number here makes every browser read them again. */
const PAGE_VERSION = 2;

/** Where a file is read: a stored page (task-images) at its versioned address, anything else (a doc, which carries its own
 * version) as it is. */
export const pageAddress = (url: string) =>
  url.includes("/task-images/") && !url.includes("?")
    ? `${url}?v=${PAGE_VERSION}`
    : url;

/** A stored page is read once. Not aborted when its screen goes, so a preload still lands. */
export const htmlFileQuery = (url: string) =>
  queryOptions({
    queryKey: ["task-file", url],
    queryFn: () => readFile(pageAddress(url)).then((r) => r.text()),
    staleTime: Number.POSITIVE_INFINITY,
  });

/** A picture as a data URL: files are served no-store, so a browser preload would be fetched again when shown. */
export const pictureFileQuery = (url: string) =>
  queryOptions({
    queryKey: ["task-file", url],
    queryFn: async () => {
      const blob = await (await readFile(url)).blob();
      return new Promise<string>((resolve, reject) => {
        const reader = new FileReader();
        reader.onload = () => resolve(reader.result as string);
        reader.onerror = () => reject(reader.error);
        reader.readAsDataURL(blob);
      });
    },
    staleTime: Number.POSITIVE_INFINITY,
  });

/** A page's frame document: the card's HTML after the policy, and our scripts admitted by nonce, if any; the page's own
 * scripts, handlers and javascript: links never run. Every link opens in a new tab (the base target, for which the browser
 * also drops the opener) and sends no referrer. Exported for the sandbox test. */
export function frameDoc(
  html: string,
  look: PageLook,
  scripts: string,
  nonce: string,
) {
  const themed = Object.keys(look.vars).length > 0;
  // a themed page's pictures carry their own background, so their frame (the card sheet's .panel) is neutral in either
  // look: a light shot never meets a dark page edge to edge
  const root = themed
    ? `<html data-theme="${look.theme}" data-report="${look.report}" style="${lookStyle(look)}"><style>.panel:not(.phone){background:var(--soft)}</style>`
    : `<html data-theme="${look.theme}" data-report="${look.report}">`;
  return scripts
    ? `<!doctype html>${root}<meta http-equiv="Content-Security-Policy" content="${POLICY}; script-src 'nonce-${nonce}'"><meta name="referrer" content="no-referrer"><base target="_blank"><script nonce="${nonce}">${scripts}</script>${html}`
    : `<!doctype html>${root}<meta http-equiv="Content-Security-Policy" content="${POLICY}"><meta name="referrer" content="no-referrer"><base target="_blank">${html}`;
}

/** The scripts a page's frame runs: ours only. FRAME_LINKS and FRAME_SELECT always, unless the card could move its frame
 * out of its sight (then none at all); FRAME_MEDIA joins when the page has a clip, and FRAME_COMMENT, first, on a card
 * a person can comment on (CardComments). */
function frameScripts(
  html: string,
  /** "fit": zoomable, and a wide frame opens the page fitted to its width (a desktop panel, not a phone) */
  zoomable: boolean | "fit",
  outlined: boolean,
  themed = false,
  commented = false,
) {
  // what could move the frame (or a frame inside it) where its policy no longer holds, out of FRAME_LINKS' sight: a meta
  // refresh, a link in a shadow root (even composedPath hides a closed one), a nested frame. Tag and attribute names
  // can't be entity-encoded, so the raw text is enough.
  if (/http-equiv|shadowroot|<\w*frame/i.test(html)) return "";
  const scripts =
    (zoomable
      ? FRAME_ZOOM.replace("__FIT__", String(zoomable === "fit"))
      : "") +
    (outlined ? FRAME_OUTLINE : "") +
    (/<video/i.test(html) ? FRAME_MEDIA : "");
  return (
    (commented ? FRAME_COMMENT : "") +
    FRAME_LINKS +
    (themed ? FRAME_THEME : "") +
    scripts +
    FRAME_SELECT
  );
}

/** Tells a page whether Comment mode is on and which pins to draw (FRAME_COMMENT). */
function postComments(
  frame: HTMLIFrameElement | null,
  key: string,
  comments: { on: boolean; pins: { frame: string }[] } | null,
) {
  if (comments)
    frame?.contentWindow?.postMessage(
      {
        commentMode: comments.on,
        commentPins: comments.pins.filter((p) => p.frame === key),
      },
      "*",
    );
}

/** Tells a page its look (FRAME_THEME). */
function postTheme(frame: HTMLIFrameElement | null, look: PageLook) {
  frame?.contentWindow?.postMessage({ pageLook: look }, "*");
}

/** A page that can't switch (switchable) keeps the light look it was drawn in. */
const AS_DRAWN = { theme: "light", vars: {} } as const;

/** Whether a page can switch looks: it has a dark look of its own and may run our scripts, which take the new look
 * (FRAME_THEME). Any other page stays light, as it was drawn. */
export const switchable = (html: string) =>
  hasDarkLook(html) && frameScripts(html, false, false) !== "";

/** The look a page shows: the Factory's (usePageLook) when the page can switch, else the light it was drawn in, in the
 * person's Report style either way. */
function usePageTheme(html: string | undefined): PageLook {
  const look = usePageLook();
  const drawn = useMemo(
    () => ({ ...AS_DRAWN, report: look.report }),
    [look.report],
  );
  return html !== undefined && switchable(html) ? look : drawn;
}

/** A card's HTML page in a sandboxed frame, in the Factory's look (usePageLook), with no theme control of its own
 * Its root names the theme, and the frame's color-scheme says it too, since a frame's
 * prefers-color-scheme follows the device otherwise; the page's own <html> tag only adds to that root.
 * It scrolls by itself, except as a preview. With `onZoomInput` it zooms by itself (ZoomBox): pinches and zoom keys over
 * it go to `onZoomInput`, and `zoom` is applied inside it. */
export function HtmlPage({
  url,
  title,
  className,
  style,
  preview = false,
  zoom,
  onZoomInput,
  fit = false,
  onOutline,
  jump,
  fallback,
}: {
  url: string;
  title: string;
  /** Shown under the "couldn't load" line when the page fails or would draw nothing: the card's title and note. */
  fallback?: ReactNode;
  className?: string;
  style?: CSSProperties;
  preview?: boolean;
  zoom?: Zoom;
  onZoomInput?: (input: ZoomInput) => void;
  /** With onZoomInput: a wide frame opens the page fitted to its width (FRAME_ZOOM). */
  fit?: boolean;
  onOutline?: (outline: PageOutline) => void;
  /** A heading to scroll to (-1 is the top): each new value scrolls once. */
  jump?: { to: number };
}) {
  const { data: html, isPending } = useQuery(htmlFileQuery(url));
  const theme = usePageTheme(html);
  // the look the frame's document was written in, for the page it was written for: a later pick reaches the page as a
  // message (FRAME_THEME); a new page is written in the look of the moment
  const written = useRef<{ html: string; theme: PageLook }>(undefined);
  // parsed as the frame will parse it, so a page that would draw nothing shows the card's words instead
  const blank = useMemo(
    () =>
      html !== undefined &&
      blankBody(new DOMParser().parseFromString(html, "text/html").body),
    [html],
  );
  const frame = useRef<HTMLIFrameElement>(null);
  const [nonce] = useState(() => crypto.randomUUID());
  const zoomable = !!onZoomInput;
  const forward = useRef(onZoomInput);
  forward.current = onZoomInput;
  // an image enlarged inside the page (FRAME_ZOOM): Esc closes it first, before the window around the page sees the key
  const enlarged = useRef(false);
  useEffect(() => {
    if (!zoomable) return;
    const onMessage = (e: MessageEvent) => {
      const f = frame.current;
      if (
        f &&
        e.source === f.contentWindow &&
        typeof e.data?.enlarged === "boolean"
      )
        enlarged.current = e.data.enlarged;
      const input = e.data?.zoomInput as ZoomInput | undefined;
      if (!f || e.source !== f.contentWindow || !input) return;
      const r = f.getBoundingClientRect();
      forward.current?.({ ...input, x: input.x + r.left, y: input.y + r.top });
    };
    window.addEventListener("message", onMessage);
    return () => window.removeEventListener("message", onMessage);
  }, [zoomable]);
  useEffect(() => {
    if (!zoomable) return;
    // on the window, so it runs before a dialog's own Esc listener on the document
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || !enlarged.current || !frame.current) return;
      e.preventDefault();
      e.stopImmediatePropagation();
      enlarged.current = false;
      frame.current.contentWindow?.postMessage({ unzoom: true }, "*");
    };
    window.addEventListener("keydown", onKey, { capture: true });
    return () =>
      window.removeEventListener("keydown", onKey, { capture: true });
  }, [zoomable]);
  useEffect(() => postZoom(frame.current, zoom), [zoom]);
  const outlined = !!onOutline;
  const report = useRef(onOutline);
  report.current = onOutline;
  useEffect(() => {
    if (!outlined) return;
    const onMessage = (e: MessageEvent) => {
      const o = e.data?.outline;
      if (!frame.current || e.source !== frame.current.contentWindow || !o)
        return;
      if (
        !Array.isArray(o.headings) ||
        !o.headings.every((h: unknown) => typeof h === "string") ||
        !Number.isInteger(o.at) ||
        o.at < 0 ||
        o.at >= o.headings.length
      )
        return;
      report.current?.({ headings: o.headings, at: o.at });
    };
    window.addEventListener("message", onMessage);
    // a page drawn before this listener has already reported, so it is asked again; one drawn later reports on its own
    frame.current?.contentWindow?.postMessage({ outlineAsk: true }, "*");
    return () => window.removeEventListener("message", onMessage);
  }, [outlined]);
  // before the Factory paints its new look, so the page never shows the old one beside it for a frame
  useLayoutEffect(() => postTheme(frame.current, theme), [theme]);
  // Comment mode (CardComments): picks and Esc from this frame go to the card; its mode and pins come back
  const comments = useContext(CardCommentContext);
  const commented = !!comments && !preview;
  const commentsNow = useRef(comments);
  commentsNow.current = comments;
  useEffect(() => {
    if (!commented) return;
    const onMessage = (e: MessageEvent) => {
      if (!frame.current || e.source !== frame.current.contentWindow) return;
      if (e.data?.commentEsc === true) commentsNow.current?.stop();
      if (e.data?.commentReady === true) commentsNow.current?.ready(nonce);
      const pick =
        e.data?.commentPick === undefined
          ? undefined
          : parsePick(e.data.commentPick);
      if (pick) commentsNow.current?.pick(nonce, pick);
    };
    window.addEventListener("message", onMessage);
    return () => window.removeEventListener("message", onMessage);
  }, [commented]);
  useEffect(
    () => postComments(frame.current, nonce, comments),
    [comments?.on, comments?.pins],
  );
  // no frame drawn (still loading, or a page that would draw nothing) or the page closed: its pins and readiness go
  const framed = !isPending && html !== undefined && !blank;
  useEffect(() => {
    // the card's comments as this run saw them: when the page leaves Comment context (another version) the ref is
    // already empty by the time this cleans up, and the card still has to drop this frame
    const c = commentsNow.current;
    if (commented && c && !framed) c.gone(nonce);
  }, [commented, framed, nonce]);
  useEffect(() => {
    // only when the page closes or leaves Comment context, never as its frame arrives
    const c = commentsNow.current;
    if (!commented || !c) return;
    return () => c.gone(nonce);
  }, [commented, nonce]);
  useEffect(() => {
    if (jump)
      frame.current?.contentWindow?.postMessage({ outlineTo: jump.to }, "*");
  }, [jump]);
  if (isPending)
    return <Skeleton className={cn("rounded-none", className)} style={style} />;
  if (html === undefined || blank)
    return (
      <div className={cn("overflow-auto p-3", className)} style={style}>
        {/* first, so a small preview that cuts the card's words still says why */}
        <p className="mb-2 text-sm text-muted-foreground">
          This page couldn't load.
        </p>
        {fallback}
      </div>
    );
  // the only scripts a page's frame runs: ours, admitted by nonce
  const can = switchable(html);
  const scripts = frameScripts(
    html,
    zoomable && fit ? "fit" : zoomable,
    outlined,
    can,
    commented,
  );
  // a page that can't switch takes a new Report style by being written again; one that can takes it as a message
  if (
    written.current?.html !== html ||
    (!can && written.current.theme.report !== theme.report)
  )
    written.current = { html, theme };
  const page = (
    <iframe
      ref={frame}
      title={title}
      sandbox={frameSandbox(scripts)}
      // a clip may go full screen from its player (FRAME_MEDIA). Any origin, as
      // the sandboxed page has none of its own (the default, the frame's src, never matches it)
      allow={scripts.includes(FRAME_MEDIA) ? "fullscreen *" : undefined}
      srcDoc={frameDoc(html, written.current.theme, scripts, nonce)}
      onLoad={() => {
        postZoom(frame.current, zoom);
        postTheme(frame.current, theme);
        if (inSafariWebApp())
          frame.current?.contentWindow?.postMessage(
            { handOffLinks: window.location.origin },
            "*",
          );
        // a new document (a first load, an edited page): its pins are gone and it starts out of Comment
        // mode; it answers whether it takes comments
        if (commented) {
          commentsNow.current?.gone(nonce);
          postComments(frame.current, nonce, {
            on: !!commentsNow.current?.on,
            pins: [],
          });
        }
      }}
      tabIndex={preview ? -1 : undefined}
      // a page shown at its own height never scrolls itself: its own scrollbar would narrow it, change its height and
      // flip the frame between two heights; without our scripts it can't say its height, so it does
      scrolling={preview ? "no" : undefined}
      className={cn(
        "border-0",
        preview ? cn("pointer-events-none", className) : "block size-full",
      )}
      style={{
        colorScheme: theme.theme,
        // behind the page while it loads, so a switching page never flashes another colour
        background: theme.vars["--bg"] ?? "#fff",
        ...(preview ? style : undefined),
      }}
    />
  );
  if (preview) return page;
  return (
    <div className={cn("relative overflow-hidden", className)} style={style}>
      {page}
    </div>
  );
}

/** A page's first-screen picture under a button that opens the page. The page itself loads only when opened; a page
 * whose picture could not be drawn shows a plain placeholder. Off-screen pictures wait until scrolled near. `live` shows
 * the page's top in a frame instead, in the dashboard's theme (the picture is always dark): only the phone card does,
 * for the few cards on its deck. */
export function HtmlPreview({
  url,
  title,
  className,
  live = false,
  onOpen,
  fallback,
}: {
  url: string;
  title: string;
  className?: string;
  live?: boolean;
  /** What a live preview shows when the page can't be drawn (HtmlPage). */
  fallback?: ReactNode;
  onOpen: () => void;
}) {
  const box = useRef<HTMLDivElement>(null);
  const [size, setSize] = useState({ width: 0, height: 0 });
  useEffect(() => {
    const el = box.current;
    if (!live || !el) return;
    const seen = new ResizeObserver(() =>
      setSize({ width: el.clientWidth, height: el.clientHeight }),
    );
    seen.observe(el);
    return () => seen.disconnect();
  }, [live]);
  const scale = Math.min(1, size.width / PHONE_WIDTH);
  // kept per url, so a page that replaces one without a picture tries its own
  const [failed, setFailed] = useState<string>();
  const noPicture = failed === url;
  return (
    <div
      ref={box}
      data-page={url}
      className={cn(
        "relative overflow-hidden bg-[var(--fd-viewer)]",
        className,
      )}
    >
      {live ? (
        size.width > 0 && (
          <HtmlPage
            url={url}
            title={title}
            preview
            fallback={fallback}
            className="absolute left-0 top-0 origin-top-left"
            style={{
              width: size.width / scale,
              height: size.height / scale,
              transform: `scale(${scale})`,
            }}
          />
        )
      ) : noPicture ? (
        <div className="absolute inset-0 flex flex-col items-center justify-center gap-2 bg-muted text-muted-foreground">
          <FileText strokeWidth={1.5} className="h-6 w-6" aria-hidden="true" />
          <span className="text-xs">Page</span>
        </div>
      ) : (
        <img
          src={`${url}/preview`}
          alt=""
          loading="lazy"
          decoding="async"
          draggable={false}
          onError={() => setFailed(url)}
          // a preview that failed while the page was still server HTML fired its error before React listened
          ref={(el) => {
            if (el?.complete && !el.naturalWidth) setFailed(url);
          }}
          className="absolute inset-0 size-full object-cover object-top"
        />
      )}
      <button
        type="button"
        onClick={onOpen}
        aria-label={`Open ${title}`}
        className="absolute inset-0"
      />
    </div>
  );
}
