import type { QueryClient } from "@tanstack/react-query";
import { useEffect, useSyncExternalStore } from "react";
import { createListeners } from "@/lib/listeners";
import {
  cardDraftsHold,
  cardDraftTexts,
  carryCardDrafts,
  dropCarriedCardDrafts,
} from "./card-drafts";
import {
  carryDrafts,
  draftsHold,
  draftTexts,
  dropCarriedDrafts,
} from "./front-desk-draft";

// Whether this bundle is out of date. The page never reloads by itself: it says so (NewVersion) and the person reloads.
let outdated = false;
const { subscribe, emit } = createListeners();
export function markOutdated() {
  if (outdated) return;
  outdated = true;
  emit();
}
export const isOutdated = () => outdated;
/** Module state outlives a test; each test starts from an up-to-date tab. */
export const resetOutdatedForTests = () => {
  outdated = false;
};

// The build's client entry (version.json, written by vite.config.ts). Its hashed name changes when any client code
// changes, and only then, so a deploy of server code, settings or another part of the repo never asks for a reload.
/** The client entry this tab loaded, from its own module script; undefined in dev, where scripts aren't built assets. */
export const loadedEntry = () =>
  typeof document === "undefined"
    ? undefined
    : (document
        .querySelector<HTMLScriptElement>(
          'script[type="module"][src^="/assets/"]',
        )
        ?.getAttribute("src") ?? undefined);

// An error page or an answer without an entry is a failed check, never a new build. Without cookies, because Vercel's
// __vdpl cookie (skew protection) sends an open tab's requests to the deployment it loaded from, which only ever names itself.
export const fetchEntry = async () => {
  const res = await fetch("/version.json", {
    cache: "no-store",
    credentials: "omit",
  });
  const { entry } = (await res.json()) as { entry?: unknown };
  if (!res.ok || typeof entry !== "string") throw new Error("no client entry");
  return entry;
};

/** Marks the tab out of date when the deployed client entry differs from this tab's; a failed check changes nothing. */
export async function checkDeployed(
  running: string,
  fetchDeployed = fetchEntry,
) {
  const deployed = await fetchDeployed().catch(() => running);
  if (deployed !== running) markOutdated();
}

const typed = (kept: string[] = []) =>
  [...document.querySelectorAll<HTMLInputElement>("textarea, input")].some(
    (el) =>
      el.type !== "hidden" &&
      el.type !== "checkbox" &&
      el.type !== "radio" &&
      el.value.trim() &&
      !kept.includes(el.value),
  );

/** Reloads with the chat drafts kept. False, with nothing done, when that would lose something, such as files, a message
 * being sent or text typed outside the chats, unless the person says to reload anyway. */
export function reloadNow(client: QueryClient, anyway: boolean) {
  const kept = [...draftTexts(), ...cardDraftTexts()];
  const lost =
    client.isMutating() > 0 || draftsHold() || cardDraftsHold() || typed(kept);
  if (lost && !anyway) return false;
  try {
    carryDrafts();
    carryCardDrafts();
  } catch {
    // no room or no session storage: nothing is kept, not even in part
    dropCarriedDrafts();
    dropCarriedCardDrafts();
    if (!anyway) return false;
  }
  location.reload();
  return true;
}

// A tab or installed app left open across a deploy that changed the client keeps its old bundle. Check every minute while
// it is on the screen and when it comes back to it (pageshow too: a page restored from the back-forward cache). Returns whether a newer build is out, which the page shows with a Reload button (NewVersion).
export function useOutdated() {
  useEffect(() => {
    const running = loadedEntry();
    if (!running) return;
    const check = () => {
      if (document.visibilityState === "visible") void checkDeployed(running);
    };
    const timer = setInterval(check, 60_000);
    document.addEventListener("visibilitychange", check);
    window.addEventListener("pageshow", check);
    return () => {
      clearInterval(timer);
      document.removeEventListener("visibilitychange", check);
      window.removeEventListener("pageshow", check);
    };
  }, []);
  return useSyncExternalStore(subscribe, isOutdated, () => false);
}
