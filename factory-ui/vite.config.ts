import tailwindcss from "@tailwindcss/vite";
import { tanstackStart } from "@tanstack/react-start/plugin/vite";
import viteReact from "@vitejs/plugin-react";
import { nitro } from "nitro/vite";
import { defineConfig, type Plugin, type Rolldown } from "vite";
import { legacyFrontDeskApi } from "./src/lib/factory-auth.ts";

const SECURITY = {
  "X-Frame-Options": "DENY",
  "Content-Security-Policy": "frame-ancestors 'none'",
  "X-Content-Type-Options": "nosniff",
  "Referrer-Policy": "strict-origin-when-cross-origin",
  "Permissions-Policy":
    // the Front desk mic (dictation) needs the microphone on our own pages
    "camera=(), microphone=(self), geolocation=(), interest-cohort=()",
};
const GATE_HEADERS = { "Referrer-Policy": "no-referrer" };

// Writes /version.json naming the client entry chunk. Its content hash covers every client chunk (each import names its
// chunk's hashed file), so open tabs ask for a reload only when the browser code changed (lib/reload-on-deploy.ts).
function clientVersion(): Plugin {
  return {
    name: "client-version",
    applyToEnvironment: (env) => env.name === "client",
    generateBundle(_, bundle) {
      const entry = Object.values(bundle).find(
        (c) => c.type === "chunk" && c.isEntry,
      );
      if (!entry) throw new Error("client build has no entry chunk");
      this.emitFile({
        type: "asset",
        fileName: "version.json",
        source: JSON.stringify({ entry: `/${entry.fileName}` }),
      });
    },
  };
}

// Libraries mark their client entry points "use client"; bundling drops the directive, which is harmless there.
const quietDirectives: NonNullable<Rolldown.InputOptions["onwarn"]> = (
  warning,
  warn,
) => {
  const library = warning.id?.includes("/node_modules/");
  if (warning.code !== "MODULE_LEVEL_DIRECTIVE" || !library) warn(warning);
};

export default defineConfig({
  resolve: { tsconfigPaths: true },
  build: { rolldownOptions: { onwarn: quietDirectives } },
  // Node loads the native addon and the satori wasm at runtime (see traceDeps below).
  ssr: { external: ["@resvg/resvg-js", "satori"] },
  plugins: [
    clientVersion(),
    tailwindcss(),
    tanstackStart({ router: { quoteStyle: "double", semicolons: true } }),
    nitro({
      plugins: ["./src/server/exit-on-close.ts"],
      rolldownConfig: { onwarn: quietDirectives },
      traceDeps: ["@resvg/resvg-js", "satori", "harfbuzzjs*"],
      routeRules: {
        "/**": { headers: SECURITY },
        "/api/gate/**": { headers: GATE_HEADERS },
        [`${legacyFrontDeskApi}/**`]: { headers: GATE_HEADERS },
        "/favicon.ico": {
          headers: { "Cache-Control": "public, max-age=86400" },
        },
      },
    }),
    viteReact(),
  ],
});
