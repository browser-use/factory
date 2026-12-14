// Docs checks: every page has an SVG diagram, and a pull request that changes code a page describes (covers.json)
// changes that page too. Usage: node check.mjs [changed-file ...] (paths from the repo root).
import { existsSync, readFileSync, readdirSync } from "node:fs";

const dir = new URL(".", import.meta.url);
const pages = readdirSync(new URL("pages/", dir)).filter((f) => f.endsWith(".md"));
const covers = JSON.parse(readFileSync(new URL("covers.json", dir), "utf8"));
const changed = process.argv.slice(2);
const problems = [];

for (const page of pages) {
  const text = readFileSync(new URL(`pages/${page}`, dir), "utf8");
  const diagrams = [...text.matchAll(/!\[[^\]]+\]\(\.\/diagrams\/([^)\s]+\.svg)\)/g)].map((m) => m[1]);
  if (diagrams.length === 0) problems.push(`docs/pages/${page} has no diagram (![alt](./diagrams/<name>.svg))`);
  for (const d of diagrams) if (!existsSync(new URL(`pages/diagrams/${d}`, dir))) problems.push(`docs/pages/${page} shows diagrams/${d}, which does not exist`);
}
for (const [page, paths] of Object.entries(covers)) {
  if (!pages.includes(page)) problems.push(`covers.json names docs/pages/${page}, which does not exist`);
  for (const p of paths) if (!existsSync(new URL(`../${p}`, dir))) problems.push(`covers.json names ${p}, which does not exist`);
  const hits = changed.filter((f) => paths.some((p) => f.startsWith(p)));
  if (hits.length > 0 && !changed.includes(`docs/pages/${page}`)) {
    problems.push(`${hits.join(", ")} changed: check docs/pages/${page} still holds (edit it, or add the docs-checked label)`);
  }
}
for (const p of problems) console.error(p);
process.exit(problems.length > 0 ? 1 : 0);
