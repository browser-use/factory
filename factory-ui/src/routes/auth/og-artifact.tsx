import { createFileRoute } from "@tanstack/react-router";
import { Resvg } from "@resvg/resvg-js";
import geistMono from "@/assets/GeistMono-Medium.ttf?inline";
import geistSemiBold from "@/assets/Geist-SemiBold.ttf?inline";
import { drawPreview, type PictureFonts } from "@/lib/artifact-picture";
import { pictureID } from "@/lib/link-preview";
import { fetchLinkPreview } from "@/lib/link-preview.server";

// Inlined at build time, so the function needs no file on disk.
const inline = (url: string) =>
  Uint8Array.from(atob(url.split(",")[1]), (c) => c.charCodeAt(0)).buffer;
const fonts: PictureFonts = [
  { name: "Geist", data: inline(geistSemiBold), weight: 600, style: "normal" },
  { name: "GeistMono", data: inline(geistMono), weight: 500, style: "normal" },
];

const none = () =>
  new Response(null, { status: 404, headers: { "Cache-Control": "no-store" } });

// This public route draws text only from the gate preview for the id and answers an empty 404 without one.
export const Route = createFileRoute("/auth/og-artifact")({
  server: {
    handlers: {
      GET: async ({ request }) => {
        const id = pictureID(request.url);
        const p = id && (await fetchLinkPreview(request, id));
        if (!p) return none();
        let png: Uint8Array;
        try {
          png = new Resvg((await drawPreview(p, fonts)).svg).render().asPng();
        } catch {
          return none();
        }
        return new Response(new Uint8Array(png), {
          headers: {
            "Content-Type": "image/png",
            "Cache-Control": "public, max-age=300",
            "X-Content-Type-Options": "nosniff",
          },
        });
      },
    },
  },
});
