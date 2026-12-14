// A URL path segment that is a route name or an opaque id: letters, digits and
// dashes, with at least one letter. No underscore — no route in this app uses
// one, and allowing it would readmit a Stripe-shaped `cus_…`. Requiring a
// letter keeps out an all-digit run, which is a phone number as easily as an
// id. Addresses fail anyway on `@`, `.`, or the `%` of an encoded one.
const PATH_SEGMENT = /^(?=[a-z0-9-]{1,64}$)[a-z0-9-]*[a-z][a-z0-9-]*$/i;

/** Access logs keep route names and ids; anything else (an address, a domain) becomes `<id>`. */
export function sanitizePathname(pathname: string): string {
  // Proxied API paths could carry anything; the route family is enough for an access line.
  if (pathname.startsWith("/api/admin-proxy/"))
    return "/api/admin-proxy/<proxied>";
  return pathname
    .split("/")
    .map((s) => (s === "" || PATH_SEGMENT.test(s) ? s : "<id>"))
    .join("/");
}
