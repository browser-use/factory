import { createServerFn } from "@tanstack/react-start";
import { getRequest } from "@tanstack/react-start/server";
import { logPageVisit } from "@/lib/access.server";
import { gateIdentity } from "@/lib/gate-session.server";
import { LOOK_COOKIE, parseLook } from "@/lib/appearance";
import { THEME_COOKIE, parseTheme } from "@/lib/theme";

/** Cookies the first paint depends on: the session, the theme and the look (Settings › Appearance), so a reload draws
 * the page as it was with nothing jumping. */
export const getShell = createServerFn({ method: "GET" }).handler(async () => {
  const request = getRequest();
  const gate = await gateIdentity(request);
  const cookies = new Map<string, string>();
  for (const part of (request.headers.get("cookie") ?? "").split(";")) {
    const separator = part.indexOf("=");
    if (separator > 0)
      cookies.set(
        part.slice(0, separator).trim(),
        part.slice(separator + 1).trim(),
      );
  }
  return {
    gate,
    staff:
      gate && gate !== "unavailable" && gate.state === "ok"
        ? {
            email: gate.email,
            name: gate.name,
            image: null,
            gateAdmin: gate.admin,
          }
        : null,
    theme: parseTheme(cookies.get(THEME_COOKIE)),
    look: parseLook(cookies.get(LOOK_COOKIE)),
  };
});

/** An open page calls this hourly through the request middleware. */
export const keepAlive = createServerFn({ method: "GET" }).handler(() => null);

/** Runs on entering each page and logs the view. */
export const visit = createServerFn({ method: "POST" })
  .validator((path: string) => path)
  .handler(async ({ data }) => logPageVisit(getRequest(), data));
