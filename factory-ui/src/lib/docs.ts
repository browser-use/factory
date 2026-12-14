import { factoryFileUrl } from "./factory-auth";
import { resolvePath } from "./resolve-path";

/** The Docs page: the factory's rules, skills, reference and card templates, from the Front desk service's GET /docs. */

export const DOC_GROUPS = [
  ["rules", "Rules"],
  ["skills", "Skills"],
  ["reference", "Reference"],
  ["templates", "Templates"],
] as const;
export type DocGroup = (typeof DOC_GROUPS)[number][0];

/** One file. `headings` are a Markdown file's h2 and h3, for search; its text, and a template page, are read from
 * docFileUrl. */
export type Doc = {
  path: string;
  group: DocGroup;
  name: string;
  title?: string;
  lines: number;
  modified: string;
  headings?: string[];
};

/** `version` names the files' state; a file read at it is kept by the browser until a merge changes it. */
export type DocList = { commit: string; version: string; items: Doc[] };

export const docsPath = "/admin/factory/front-desk/docs";
export const docsKey = ["factory-docs"] as const;
export const docFileKey = (path: string, version: string) =>
  ["factory-doc", path, version] as const;

/** The doc the page opens on. */
export const DEFAULT_DOC = "config/AGENTS.md";

/** A file's address. At the list's version the browser keeps the file until a merge changes the address. */
export const docFileUrl = (path: string, version = "") =>
  factoryFileUrl(
    `${docsPath}/file?${new URLSearchParams(version ? { path, v: version } : { path })}`,
  );

const isGroup = (g: unknown): g is DocGroup =>
  DOC_GROUPS.some(([k]) => k === g);

/** The service's reply with anything malformed dropped, so an older service or an empty export still draws. */
export const normalizeDocs = (body: unknown): DocList => {
  const b = (body ?? {}) as Partial<DocList>;
  const items = Array.isArray(b.items)
    ? b.items.filter(
        (d): d is Doc =>
          !!d &&
          typeof d.path === "string" &&
          typeof d.name === "string" &&
          isGroup(d.group),
      )
    : [];
  const text = (v: unknown) => (typeof v === "string" ? v : "");
  // a service from before versions names files by its commit
  const commit = text(b.commit);
  return { commit, version: text(b.version) || commit, items };
};

export type DocSearch = { path?: string };

export const parseDocSearch = (s: Record<string, unknown>): DocSearch => ({
  path:
    typeof s.path === "string" && s.path.length <= 300 && !s.path.includes("..")
      ? s.path
      : undefined,
});

/** A Markdown file's text without the front matter, which the page shows as the title and description instead. */
export const docBody = (text: string) =>
  text.replace(/^---\n[\s\S]*?\n---\n/, "");

/** A skill's folder (`skills/ship/`) for a file in it, else "". */
export const skillFolder = (path: string) =>
  /^skills\/[^/]+\//.exec(path)?.[0] ?? "";

/** A skill's file other than its SKILL.md. */
export const extraFile = (d: Doc) =>
  d.group === "skills" && !d.path.endsWith("/SKILL.md");

const dir = (path: string) => path.slice(0, path.lastIndexOf("/") + 1);

/** The listed file a link in `from` points to, with its #fragment, or null for anything else (another site, a missing
 * file). A link to a skill's folder opens its SKILL.md. */
export function docLink(
  from: string,
  href: string,
  docs: Doc[],
): { path: string; hash: string } | null {
  if (/^[a-z][a-z0-9+.-]*:/i.test(href) || href.startsWith("/")) return null;
  const [file, hash = ""] = href.split("#", 2);
  if (!file) return { path: from, hash };
  let name: string;
  try {
    name = decodeURIComponent(file);
  } catch {
    return null; // a malformed escape such as a lone %
  }
  const target = resolvePath(dir(from) + name);
  if (target == null) return null;
  const hit = docs.find(
    (d) =>
      d.path === target || d.path === `${target.replace(/\/$/, "")}/SKILL.md`,
  );
  return hit ? { path: hit.path, hash } : null;
}

/** The file an inline code name stands for, as the skills write them: a skill's name (`ship`), a file beside the current
 * one (`TICK.md`), or a file named anywhere (`AGENTS.md`, `reference.md`). */
export function docForName(from: string, name: string, docs: Doc[]) {
  const n = name.trim().replace(/^~\/(factory-live|software-factory)\//, "");
  if (!/^[\w./-]{2,80}$/.test(n)) return null;
  const skill = docs.find(
    (d) => d.group === "skills" && d.path === `skills/${n}/SKILL.md`,
  );
  if (skill) return skill;
  const beside = docs.find((d) => d.path === dir(from) + n);
  if (beside) return beside;
  const exact = docs.find((d) => d.path === n);
  if (exact) return exact;
  // a bare file name such as AGENTS.md, only when it names one file
  if (!n.includes("/")) {
    const named = docs.filter((d) => d.path.endsWith(`/${n}`) || d.path === n);
    if (named.length === 1) return named[0];
  }
  return null;
}

export type DocMatch = { doc: Doc; snippet?: string };

/** Every file whose name, title or headings hold each word of q, names first, with the heading that matched. */
export function searchDocs(docs: Doc[], q: string): DocMatch[] {
  const words = q.toLowerCase().split(/\s+/).filter(Boolean);
  if (!words.length) return docs.map((doc) => ({ doc }));
  const named: DocMatch[] = [];
  const inHeadings: DocMatch[] = [];
  for (const doc of docs) {
    const head = `${doc.name} ${doc.path} ${doc.title ?? ""}`.toLowerCase();
    const headings = doc.headings ?? [];
    const all = `${head}\n${headings.join("\n").toLowerCase()}`;
    if (!words.every((w) => all.includes(w))) continue;
    if (words.every((w) => head.includes(w))) named.push({ doc });
    else
      inHeadings.push({
        doc,
        snippet: headings.find((h) =>
          words.some((w) => h.toLowerCase().includes(w)),
        ),
      });
  }
  return [...named, ...inHeadings];
}
