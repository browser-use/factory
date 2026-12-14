import { Laptop, Monitor, Smartphone, Tablet } from "lucide-react";
import type { ReactNode } from "react";
import { Badge } from "@/components/ui/badge";
import { proseAgo } from "@/lib/ago";
import { count } from "@/lib/format";
import { GROUP_BOX } from "./settings/SettingsList";

const decoded = (value: string) => {
  try {
    return decodeURIComponent(value);
  } catch {
    return value;
  }
};

export const place = ({ city, country }: { city: string; country: string }) =>
  [decoded(city), country].filter(Boolean).join(", ") || "Unknown place";

type Kind = "phone" | "tablet" | "laptop" | "desktop";

/** The device a user agent describes, for its icon and label. iPadOS Safari sends a Mac user agent, so a Mac Safari
 * session reads "Mac or iPad" unless it is this device and the browser reports touch points. */
export function deviceOf(agent: string, thisDevice = false) {
  const has = (s: string) => agent.includes(s);
  const browser =
    (
      [
        ["Edg/", "Edge"],
        ["OPR/", "Opera"],
        ["Firefox/", "Firefox"],
        ["FxiOS/", "Firefox"],
        ["CriOS/", "Chrome"],
        ["Chrome/", "Chrome"],
        ["Safari/", "Safari"],
        ["curl/", "curl"],
      ] as const
    ).find(([marker]) => has(marker))?.[1] ?? "Unknown browser";
  const touch =
    thisDevice &&
    typeof navigator !== "undefined" &&
    navigator.maxTouchPoints > 1;
  let kind: Kind = "desktop";
  let system = "Computer";
  if (has("iPhone") || (has("Android") && has("Mobile"))) {
    kind = "phone";
    system = has("iPhone") ? "iPhone" : "Android phone";
  } else if (has("iPad") || has("Android") || (has("Macintosh") && touch)) {
    kind = "tablet";
    system = has("Android") ? "Android tablet" : "iPad";
  } else if (has("Macintosh")) {
    kind = "laptop";
    system = browser === "Safari" ? "Mac or iPad" : "Mac";
  } else if (has("Windows")) system = "Windows";
  else if (has("CrOS")) system = "Chromebook";
  else if (has("Linux")) system = "Linux";
  return { kind, browser, system };
}

const KIND_ICON = {
  phone: Smartphone,
  tablet: Tablet,
  laptop: Laptop,
  desktop: Monitor,
} as const;

const initials = (email: string) =>
  email
    .split("@")[0]
    .split(/[._-]/)
    .slice(0, 2)
    .map((p) => p[0]?.toUpperCase() ?? "")
    .join("");

/** One person's card: who, how many sessions, a control for all of them, then their session rows. */
export function PersonCard({
  email,
  sessions,
  you,
  everywhere,
  children,
}: {
  email: string;
  sessions: number;
  you: boolean;
  everywhere?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section aria-label={email} className="flex flex-col">
      <header className="flex min-h-8 items-center gap-2.5 px-4 pb-1.5">
        <span
          aria-hidden
          className="flex size-6 shrink-0 items-center justify-center rounded-full bg-muted text-[length:var(--fd-text-xs)] font-medium text-foreground"
        >
          {initials(email)}
        </span>
        <h3 className="min-w-0 flex-1 truncate text-[length:var(--fd-text-sm)] font-semibold text-muted-foreground max-md:text-[length:var(--phone-small)]">
          {email}
          <span className="font-normal">
            {" · "}
            {count(sessions)} {sessions === 1 ? "session" : "sessions"}
            {you ? " · you" : ""}
          </span>
        </h3>
        {everywhere}
      </header>
      <ul className={GROUP_BOX}>{children}</ul>
    </section>
  );
}

/** One session: its device icon, browser and system, This device, place and last use, and its control. */
export function SessionRow({
  agent,
  current,
  where,
  lastUsed,
  control,
}: {
  agent: string;
  current: boolean;
  where: string;
  /** when it was last used, or nothing where the source doesn't keep it */
  lastUsed?: string;
  control?: ReactNode;
}) {
  const d = deviceOf(agent, current);
  const Icon = KIND_ICON[d.kind];
  const used = current
    ? "active now"
    : lastUsed
      ? `last active ${proseAgo(lastUsed)}`
      : "";
  return (
    <li data-row className="flex min-h-14 items-center gap-3 px-4 py-2">
      <span className="flex size-8 shrink-0 items-center justify-center rounded-[7px] bg-muted text-muted-foreground">
        <Icon className="size-[18px]" aria-hidden />
      </span>
      <div className="min-w-0 flex-1">
        <div className="flex min-w-0 items-center gap-2">
          <span className="truncate text-[length:var(--fd-t-15)] text-foreground max-md:text-[length:var(--phone-ui)]">
            {d.browser} · {d.system}
          </span>
          {current ? (
            <Badge variant="secondary" className="shrink-0">
              This device
            </Badge>
          ) : null}
        </div>
        <p
          title={[where, used].filter(Boolean).join(" · ")}
          className="line-clamp-2 min-h-[2lh] break-words text-[length:var(--fd-text-sm)] leading-snug text-muted-foreground md:line-clamp-1 md:min-h-[1lh] max-md:text-[length:var(--phone-small)]"
        >
          {[where, used].filter(Boolean).join(" · ") || "\u00a0"}
        </p>
      </div>
      {current ? null : control}
    </li>
  );
}
