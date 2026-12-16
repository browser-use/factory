import { definePlugin } from "nitro";

// Once the server has closed on SIGTERM or SIGINT, exit: an idle handle left by server rendering would otherwise keep
// the process alive until the service manager kills it.
export default definePlugin((nitroApp) => {
  if (import.meta.dev) return;
  nitroApp.hooks.hook("close", () => {
    setTimeout(() => process.exit(0), 0).unref();
  });
});
