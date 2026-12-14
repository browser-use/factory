import { createFileRoute } from "@tanstack/react-router";
import { Resvg } from "@resvg/resvg-js";
import satori from "satori";
import geistSemiBold from "@/assets/Geist-SemiBold.ttf?inline";
import { FactoryMark } from "@/lib/og-mark";
import { shareTitle } from "@/lib/share-meta";

// Inlined at build time, so the function needs no file on disk.
const font = Uint8Array.from(atob(geistSemiBold.split(",")[1]), (c) =>
  c.charCodeAt(0),
).buffer;

// Public (the request middleware skips /auth): the text is derived from the path param, never from data.
export const Route = createFileRoute("/auth/og")({
  server: {
    handlers: {
      GET: async ({ request }) => {
        const title = shareTitle(new URL(request.url).searchParams.get("p"));
        const size = Math.min(
          150,
          Math.max(64, Math.floor(1900 / title.length)),
        );
        const svg = await satori(
          <div
            style={{
              width: "100%",
              height: "100%",
              display: "flex",
              flexDirection: "column",
              justifyContent: "space-between",
              padding: 88,
              background: "#0a0a0a",
              color: "#ededed",
              fontFamily: "Geist",
            }}
          >
            <FactoryMark size={88} />
            <div
              style={{
                fontSize: size,
                letterSpacing: "-0.03em",
                lineHeight: 1.05,
                wordBreak: "break-word",
              }}
            >
              {title}
            </div>
          </div>,
          {
            width: 1200,
            height: 630,
            fonts: [
              { name: "Geist", data: font, weight: 600, style: "normal" },
            ],
          },
        );
        const png = new Resvg(svg).render().asPng();
        return new Response(new Uint8Array(png), {
          headers: {
            "Content-Type": "image/png",
            // the image depends only on the URL
            "Cache-Control":
              "public, immutable, no-transform, max-age=31536000",
          },
        });
      },
    },
  },
});
