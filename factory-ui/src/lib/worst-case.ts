/**
 * Dev-only worst-case data (Emil Kowalski's break-ui skill): `?data=worst|empty|one` swaps what the Factory API answers
 * in this tab, at the fetch boundary, so every page renders long links, CJK, emoji, one-letter and empty titles, huge
 * counts, empty lists or single items through its real components. The root route imports this only when
 * `import.meta.env.DEV`, so production builds never carry it. It rewrites answers in the browser only: a hard reload
 * first shows the server-rendered data, and the polled reads swap in the test data within seconds.
 */

export type DataMode = "demo" | "worst" | "empty" | "one";

const MODES: [DataMode, string][] = [
  ["demo", "Demo data"],
  ["worst", "Worst case"],
  ["empty", "Empty"],
  ["one", "One"],
];

// realistic values, each one breaking something different (break-ui CATALOG): a long title, a one-word title, an
// unbroken link, CJK, emoji, a long name with diacritics and an email, and an empty field
const WORST = [
  "Investigate why frontdesk-service pool connections exhaust during worker restarts in several regions after a deployment",
  "Fix",
  "https://factory.example.com/example/reports/a-long-unbroken-link-for-layout-testing",
  "修复欧盟区域的计费缓存问题：顾客付款后余额没有更新",
  "🚀 Make keyboard shortcuts easier to discover 🎉🎉",
  "Aleksandra Wiśniewska-Kowalczyk's export-button layout preview waits on alice@example.com",
  "",
];
const LONG_NAME = "aleksandra-wisniewska-kowalczyk";
// the display fields of list items; ids, states and times stay as the API sent them so every link and key still works
const TEXT_FIELDS = [
  "title",
  "summary",
  "body",
  "label",
  "task_title",
  "question",
  "headline",
] as const;
const PEOPLE_FIELDS = ["asker", "owner", "by", "sender_name"] as const;

export function dataMode(search = location.search): DataMode {
  const m = new URLSearchParams(search).get("data");
  return MODES.some(([k]) => k === m) ? (m as DataMode) : "demo";
}

type Json = unknown;

function worstItem(item: Record<string, Json>, i: number) {
  for (const k of TEXT_FIELDS)
    if (typeof item[k] === "string")
      item[k] = WORST[(i + TEXT_FIELDS.indexOf(k)) % WORST.length];
  for (const k of PEOPLE_FIELDS)
    if (typeof item[k] === "string" && i % 3 === 1) item[k] = LONG_NAME;
}

/** Rewrites one API answer for the mode: every array of objects in it, and the counts beside them. */
export function rewrite(mode: DataMode, body: Json): Json {
  if (mode === "demo" || !body || typeof body !== "object") return body;
  if (Array.isArray(body)) {
    const list =
      mode === "empty" ? [] : mode === "one" ? body.slice(0, 1) : body;
    list.forEach((item, i) => {
      if (item && typeof item === "object" && !Array.isArray(item)) {
        if (mode === "worst") worstItem(item as Record<string, Json>, i);
        rewriteFields(mode, item as Record<string, Json>);
      }
    });
    return list;
  }
  rewriteFields(mode, body as Record<string, Json>);
  return body;
}

function rewriteFields(mode: DataMode, o: Record<string, Json>) {
  for (const [k, v] of Object.entries(o)) {
    if (Array.isArray(v) || (v && typeof v === "object"))
      o[k] = rewrite(mode, v);
    else if (
      typeof v === "number" &&
      (k === "total" || k === "unread" || k === "count")
    )
      o[k] = mode === "empty" ? 0 : mode === "one" ? 1 : 12840;
  }
}

// only the Front desk lists are test data (/api/gate/fd/); sign-in, passkeys and sessions never pass through here, and
// the page's own layout and the viewer's desks keep their shape
const SHAPE_ONLY = /\/fd\/(layout|desks)\b/;

function installFetch(mode: DataMode) {
  const original = window.fetch;
  window.fetch = async (...args: Parameters<typeof fetch>) => {
    const res = await original(...args);
    const url = String(args[0] instanceof Request ? args[0].url : args[0]);
    if (!res.ok || !url.includes("/api/gate/fd/") || SHAPE_ONLY.test(url))
      return res;
    if (!res.headers.get("content-type")?.includes("application/json"))
      return res;
    const body = rewrite(mode, await res.clone().json());
    return new Response(JSON.stringify(body), {
      status: res.status,
      statusText: res.statusText,
      headers: res.headers,
    });
  };
}

/** The Demo / Worst case / Empty / One switch, plain chrome at the bottom centre; a pick reloads with ?data=. */
function mountToggle(mode: DataMode) {
  const bar = document.createElement("div");
  bar.setAttribute("role", "group");
  bar.setAttribute("aria-label", "Test data (dev only)");
  bar.style.cssText =
    "position:fixed;left:50%;bottom:12px;transform:translateX(-50%);z-index:2147483647;display:flex;gap:2px;padding:2px;border-radius:999px;background:#d4d4d4;font:12px system-ui,sans-serif";
  for (const [m, label] of MODES) {
    const b = document.createElement("button");
    b.type = "button";
    b.textContent = label;
    b.setAttribute("aria-pressed", String(m === mode));
    b.style.cssText = `border:0;border-radius:999px;padding:4px 10px;cursor:pointer;color:#171717;background:${m === mode ? "#fff" : "transparent"}`;
    b.onclick = () => {
      const url = new URL(location.href);
      if (m === "demo") url.searchParams.delete("data");
      else url.searchParams.set("data", m);
      location.assign(url);
    };
    bar.append(b);
  }
  document.body.append(bar);
}

export function mount() {
  if (!import.meta.env.DEV) return;
  const mode = dataMode();
  if (mode !== "demo") installFetch(mode);
  mountToggle(mode);
}
