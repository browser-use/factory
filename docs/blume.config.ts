import { defineConfig } from "blume";

export default defineConfig({
  title: "factory",
  description: "How factory runs a team of Claude Code and Codex agents: Front desk, sessions, cards, the agent broker and hosted Macs.",
  content: { root: "pages" },
  theme: { accent: "orange", mode: "system", toggle: false },
  deployment: {
    site: "https://browser-use.github.io",
    base: "/factory",
  },
});
