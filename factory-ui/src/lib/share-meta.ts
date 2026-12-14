const SITE = "Factory";

/** Link unfurlers fetch without a session, so the title comes from the URL alone, never from data. */
export function shareTitle(url: string | null) {
  if (!url) return SITE;
  try {
    const parts = new URL(url, "http://x").pathname
      .split("/")
      .filter(Boolean)
      .map((s) => decodeURIComponent(s).toLowerCase());
    return parts[0] === "factory" ? "Factory" : SITE;
  } catch {
    return SITE;
  }
}
