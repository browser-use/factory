import { CARDS_SENDER, cardLineId, isPerson } from "@/lib/chat-rows";
import type { ChatItem } from "@/lib/front-desk";
import { isQuiet } from "@/lib/quick-actions";

type Protections = {
  openCards: ReadonlySet<string>;
};

export function staysStandalone(item: ChatItem, protections: Protections) {
  const card = cardLineId(item);
  return card !== undefined && protections.openCards.has(card);
}

export function tidyNotice(item: ChatItem, protections: Protections) {
  return (
    !isPerson(item) &&
    !staysStandalone(item, protections) &&
    (isQuiet(item) ||
      (item.role === "user" &&
        (item.sender === CARDS_SENDER || item.sender === "github")))
  );
}
