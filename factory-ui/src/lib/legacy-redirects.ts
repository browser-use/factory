const RULES = [
  [/^\/factory\/checks\/?$/, "/status"],
  [/^\/factory\/front-desk\/?$/, "/factory"],
] as const;

/** Where an old URL now lives, keeping its query string, or null when it is current. */
export function legacyRedirect(url: URL): string | null {
  const rule = RULES.find(([pattern]) => pattern.test(url.pathname));
  return rule ? rule[1] + url.search : null;
}
