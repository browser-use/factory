// The picture an artifact link preview shows.
import satori from "satori";
import { type LinkPreview, rightToLeft } from "@/lib/link-preview";
import { FactoryMark } from "@/lib/og-mark";

type Font = {
  name: string;
  data: ArrayBuffer | Buffer;
  weight: 500 | 600;
  style: "normal";
};
/** Geist SemiBold and Geist Mono Medium, as the route inlines them. */
export type PictureFonts = [Font, Font];

const MAX_CHARS = 110;
const clamp = (t: string) => {
  const c = [...t];
  return c.length > MAX_CHARS
    ? `${c
        .slice(0, MAX_CHARS - 1)
        .join("")
        .trimEnd()}…`
    : t;
};
// emoji have no glyphs here; they stay in the text Slack shows beside the picture
const withoutEmoji = (t: string) =>
  t
    .replace(
      /\p{Extended_Pictographic}|\u200d|\ufe0f|[\u{1F3FB}-\u{1F3FF}]/gu,
      "",
    )
    .replace(/\s+/g, " ")
    .trim();

const frame = {
  width: "100%",
  height: "100%",
  display: "flex",
  flexDirection: "column" as const,
  justifyContent: "space-between",
  padding: 80,
  background: "#0a0a0a",
  color: "#ededed",
  fontFamily: "Geist",
};

// The picture shows the mark and "Factory", the title, the kind and the date.
function TitleFirst({ title, kind, date }: LinkPreview) {
  const size = Math.min(
    104,
    Math.max(56, Math.floor(1500 / Math.max(8, [...title].length))),
  );
  return (
    <div style={frame}>
      <div style={{ display: "flex", alignItems: "center", gap: 20 }}>
        <FactoryMark size={56} />
        <div style={{ fontSize: 34, color: "#a1a1a1" }}>Factory</div>
      </div>
      <div
        style={{
          display: "flex",
          fontSize: size,
          letterSpacing: "-0.03em",
          lineHeight: 1.08,
          wordBreak: "break-word",
          maxHeight: 360,
          overflow: "hidden",
        }}
      >
        {title}
      </div>
      <div
        style={{
          display: "flex",
          alignItems: "center",
          gap: 20,
          fontFamily: "GeistMono",
          fontSize: 28,
          color: "#a1a1a1",
        }}
      >
        <div
          style={{
            display: "flex",
            padding: "8px 18px",
            border: "2px solid #333",
            borderRadius: 999,
            color: "#ededed",
          }}
        >
          {kind}
        </div>
        <div style={{ display: "flex" }}>{date}</div>
      </div>
    </div>
  );
}

// For a title this font cannot draw (right-to-left, or a script it lacks): the kind and date only.
function KindAndDate({ kind, date }: LinkPreview) {
  return (
    <div style={frame}>
      <FactoryMark size={88} />
      <div style={{ display: "flex", flexDirection: "column", gap: 18 }}>
        <div style={{ fontSize: 132, letterSpacing: "-0.04em", lineHeight: 1 }}>
          {kind}
        </div>
        <div
          style={{
            display: "flex",
            fontFamily: "GeistMono",
            fontSize: 34,
            color: "#a1a1a1",
          }}
        >{`Factory · ${date}`}</div>
      </div>
    </div>
  );
}

/** The picture: only the fields the lookup returned. A glyph the fonts lack, or any drawing error, falls back to the
 * picture without the title. */
export async function drawPreview(
  p: LinkPreview,
  fonts: PictureFonts,
): Promise<{ svg: string; titled: boolean }> {
  const title = clamp(withoutEmoji(p.title));
  if (title && !rightToLeft(title)) {
    let missing = false;
    try {
      const svg = await satori(<TitleFirst {...p} title={title} />, {
        width: 1200,
        height: 630,
        fonts,
        loadAdditionalAsset: async () => {
          missing = true;
          return [];
        },
      });
      if (!missing) return { svg, titled: true };
    } catch {
      // drawn below without the title
    }
  }
  const svg = await satori(<KindAndDate {...p} />, {
    width: 1200,
    height: 630,
    fonts,
  });
  return { svg, titled: false };
}
