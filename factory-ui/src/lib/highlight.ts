// Syntax highlighting for code blocks in Front desk messages: only the languages the factory's messages use, so the
// page doesn't ship every grammar. Unknown or missing languages render as plain text.
import { createHighlighter } from "@tanstack/highlight/core";
import { diff } from "@tanstack/highlight/languages/diff";
import { go } from "@tanstack/highlight/languages/go";
import { js } from "@tanstack/highlight/languages/js";
import { json } from "@tanstack/highlight/languages/json";
import { python } from "@tanstack/highlight/languages/python";
import { shell } from "@tanstack/highlight/languages/shell";
import { sql } from "@tanstack/highlight/languages/sql";
import { toml } from "@tanstack/highlight/languages/toml";
import { ts } from "@tanstack/highlight/languages/ts";
import { tsx } from "@tanstack/highlight/languages/tsx";
import { yaml } from "@tanstack/highlight/languages/yaml";
import { createTanStackMarkdownHighlighter } from "@tanstack/highlight/markdown";
import { createThemeCss } from "@tanstack/highlight/theme";
import { githubDarkTheme } from "@tanstack/highlight/themes/github-dark";
import { githubLightTheme } from "@tanstack/highlight/themes/github-light";

export const highlightCode = createTanStackMarkdownHighlighter(
  createHighlighter({
    languages: [diff, go, js, json, python, shell, sql, toml, ts, tsx, yaml],
  }),
);

// The dashboard is dark unless <html data-theme="paper">; Markdown renders code blocks as pre.tm-code.
export const codeThemeCss = createThemeCss({
  light: githubLightTheme,
  dark: githubDarkTheme,
  lightSelector: 'html[data-theme="paper"] .fd-md',
  darkSelector: ".fd-md",
  codeBlockSelector: ".fd-md pre.tm-code",
  lineNumbersSelector: ".fd-md .tm-code--line-numbers",
});
