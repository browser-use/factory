import { createFileRoute } from "@tanstack/react-router";

// Tabs opened before the client-entry check (lib/reload-on-deploy.ts) still ask here and compare the answer with their
// commit id: this answer differs, so each offers one reload into the new check.
export const Route = createFileRoute("/api/version")({
  server: {
    handlers: {
      GET: () =>
        Response.json(
          { id: "see /version.json" },
          { headers: { "Cache-Control": "no-store" } },
        ),
    },
  },
});
