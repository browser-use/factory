import { createFileRoute } from "@tanstack/react-router";
import FrontDesk from "@/components/factory/FrontDesk";

// The desk is drawn in the browser only: what it shows first (the desks, tasks and chat restored from IndexedDB) can never
// be in the server HTML, so a server render of it would differ from the first browser render (React #418). The page reads
// its cards itself, as the live stream opens: the HTML never waits for them (web-desk-light: the cards read held every
// open's HTML up to half a second).
export const Route = createFileRoute("/factory/")({
  ssr: "data-only",
  head: () => ({ meta: [{ title: "Overview" }] }),
  component: FrontDesk,
});
