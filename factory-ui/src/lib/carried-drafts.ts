/** Drafts that outlast the reload into a new build (reload-on-deploy.ts), kept in this tab's session storage and read
 * back once, as the page loads. */
export const carry = (key: string, drafts: [string, unknown][]) =>
  sessionStorage.setItem(key, JSON.stringify(drafts));

export function carried<T>(key: string): [string, T][] {
  try {
    const saved = sessionStorage.getItem(key);
    sessionStorage.removeItem(key);
    return saved ? JSON.parse(saved) : [];
  } catch {
    return []; // the server and a locked-down browser have no session storage
  }
}
