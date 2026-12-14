import { getCookie } from "@tanstack/react-start/server";

/** A request cookie, read while the server renders; nothing outside a request, such as in a test. */
export function cookie(name: string) {
  try {
    return getCookie(name);
  } catch {
    return undefined;
  }
}
