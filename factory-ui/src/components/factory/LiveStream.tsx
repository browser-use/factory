import { useLocation } from "@tanstack/react-router";
import { useTasksStream } from "@/lib/front-desk-stream";
import { inFactory } from "@/lib/kx-nav";

/** The live stream, open on every Factory page so a page switch keeps it and the cards and their chats stay current
 * everywhere, not only on the Front desk. */
export default function LiveStream() {
  const path = useLocation({ select: (l) => l.pathname });
  return inFactory(path) ? <Open /> : null;
}

function Open() {
  useTasksStream();
  return null;
}
