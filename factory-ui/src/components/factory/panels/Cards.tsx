import { ApprovalsWindow } from "../Approvals";
import type { PanelContext } from "./context";

export function Cards({ ctx }: { ctx: PanelContext }) {
  const { cards, cardsInPanel, viewer, approvals, setCards, requestChanges } =
    ctx;
  return cards ? (
    <ApprovalsWindow
      key={cards.opened}
      inPanel={cardsInPanel}
      initialCard={cards.id || undefined}
      initialChat={cards.chat}
      viewer={viewer.login}
      approvals={approvals}
      open
      onOpenChange={(o) => !o && setCards(null)}
      onShow={
        cardsInPanel
          ? (a) => {
              // the card on show is where they reopen after the panel closes and opens again; it is not named in the
              // chat's box: only Reply on the card does that
              if (a)
                setCards((c) => (c && c.id !== a.id ? { ...c, id: a.id } : c));
            }
          : undefined
      }
      onReply={cardsInPanel ? requestChanges : undefined}
    />
  ) : null;
}
