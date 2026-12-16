import { definePlugin } from "nitro";

// Once the server has closed on SIGTERM or SIGINT, exit: an idle handle left by server rendering would otherwise keep
// the process alive until the service manager kills it.
export default definePlugin((nitroApp) => {
  if (import.meta.dev) return;
  // Nitro runs close hooks in order and this is the app's only one; a hook added later must finish before this exit.
  nitroApp.hooks.hook("close", () => {
    setTimeout(() => process.exit(0), 0).unref();
  });
});
