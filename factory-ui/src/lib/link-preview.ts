// Unfurlers get tags only for a marked artifact, and anyone can claim a bot name, so a preview shows only public fields.

export type LinkPreview = { title: string; kind: string; date: string };

/** The unfurlers that get a preview, by the name in their User-Agent. */
const BOTS =
  /\b(Slackbot-LinkExpanding|Slackbot|Slack-ImgProxy|Twitterbot|facebookexternalhit|Facebot|LinkedInBot|Discordbot|WhatsApp|TelegramBot|Applebot|SkypeUriPreview|redditbot|Mastodon|Bluesky)\b/i;

export const previewBot = (ua: string | null | undefined) =>
  !!ua && ua.length <= 1024 && BOTS.test(ua);

// The request URL exactly as it came: one parameter, a=<24 hex>, nothing else, no encoding or dot segments.
const ARTIFACT = /^https?:\/\/[^/?#]+\/factory\/artifacts\?a=([0-9a-f]{24})$/;
const PICTURE = /^https?:\/\/[^/?#]+\/auth\/og-artifact\?a=([0-9a-f]{24})$/;

/** The id an artifact link names, from the raw request URL; anything but the exact form names none. */
export const artifactPreviewID = (raw: string) => ARTIFACT.exec(raw)?.[1];

/** The id the preview picture names, from the raw request URL, as strictly. */
export const pictureID = (raw: string) => PICTURE.exec(raw)?.[1];

const short = (v: unknown, n: number): v is string =>
  typeof v === "string" && v.length > 0 && [...v].length <= n;

/** Only the three fields, each short; anything else is no preview. */
export function parsePreview(body: unknown): LinkPreview | undefined {
  const b = (body ?? {}) as Record<string, unknown>;
  return short(b.title, 120) && short(b.kind, 20) && short(b.date, 20)
    ? { title: b.title, kind: b.kind, date: b.date }
    : undefined;
}

/** Right-to-left scripts: satori draws them backwards (and fails on Arabic), so their picture leaves the title out. */
export const rightToLeft = (s: string) =>
  /[֐-ࣿיִ-﷿ﹰ-﻿\u{10800}-\u{10FFF}\u{1E800}-\u{1EFFF}]/u.test(s);

const ESC: Record<string, string> = {
  "&": "&amp;",
  "<": "&lt;",
  ">": "&gt;",
  '"': "&quot;",
  "'": "&#39;",
};

/** Text for an HTML attribute or element: escaped, on one line. */
export const escapeHTML = (s: string) =>
  s.replace(/[\p{Cc}\u2028\u2029]+/gu, " ").replace(/[&<>"']/g, (c) => ESC[c]);

/** The whole answer a preview bot gets: tags only, no page. */
export function previewHTML(p: LinkPreview, origin: string, id: string) {
  const title = escapeHTML(p.title);
  const description = escapeHTML(`${p.kind} · ${p.date}`);
  const link = escapeHTML(`${origin}/factory/artifacts?a=${id}`);
  const image = escapeHTML(`${origin}/auth/og-artifact?a=${id}`);
  const meta = [
    ["name", "description", description],
    ["name", "robots", "noindex, nofollow"],
    ["property", "og:title", title],
    ["property", "og:description", description],
    ["property", "og:site_name", "Factory"],
    ["property", "og:type", "website"],
    ["property", "og:url", link],
    ["property", "og:image", image],
    ["property", "og:image:width", "1200"],
    ["property", "og:image:height", "630"],
    ["property", "og:image:alt", title],
    ["name", "twitter:card", "summary_large_image"],
    ["name", "twitter:title", title],
    ["name", "twitter:description", description],
    ["name", "twitter:image", image],
  ]
    .map(([k, n, v]) => `<meta ${k}="${n}" content="${v}">`)
    .join("");
  return `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>${title}</title>${meta}</head><body></body></html>`;
}
