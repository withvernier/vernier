import * as React from "react";
import { Button } from "@/components/ui/button";
import { useT } from "@/lib/i18n";
import { ChatActionCardList } from "./chat-action-card-message";
import { isGateDecisionCard } from "./gate-decision-card";

type CoordinatorActionCardsProps = React.ComponentProps<typeof ChatActionCardList> & {
  compact?: boolean;
};

export function CoordinatorActionCards({
  cards,
  expiredCardIds = {},
  compact = false,
  ...actions
}: CoordinatorActionCardsProps) {
  const tr = useT();
  const [filter, setFilter] = React.useState<"pending" | "all">("pending");
  const pendingCards = React.useMemo(
    () =>
      cards.filter(
        (c) =>
          c.status === "pending" ||
          (isGateDecisionCard(c) && (c.status === "auto_executed" || c.status === "veto_pending")) ||
          Boolean(expiredCardIds[c.id]),
      ),
    [cards, expiredCardIds],
  );
  const visible = compact
    ? cards
    : filter === "pending" && pendingCards.length > 0
      ? pendingCards
      : cards;

  return (
    <section data-coordinator-action-cards="true" className="space-y-2.5">
      {!compact && (
        <div className="flex flex-wrap items-center justify-between gap-2 px-0.5">
          <div className="flex items-center gap-2">
            <span className="text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
              {tr("coordinator.cardsHeading")}
            </span>
            <span className="font-mono text-[11px] text-muted-foreground">
              {tr("coordinator.cardsActiveShort", { count: pendingCards.length })}
            </span>
          </div>
          {cards.length > pendingCards.length && (
            <div className="flex items-center gap-1">
              <Button
                variant={filter === "pending" ? "secondary" : "ghost"}
                size="xs"
                onClick={() => setFilter("pending")}
              >
                {tr("coordinator.cardsActiveFilter", { count: pendingCards.length })}
              </Button>
              <Button
                variant={filter === "all" ? "secondary" : "ghost"}
                size="xs"
                onClick={() => setFilter("all")}
              >
                {tr("coordinator.cardsAllFilter", { count: cards.length })}
              </Button>
            </div>
          )}
        </div>
      )}

      {visible.length === 0 ? (
        <div className="rounded-xl border border-dashed border-border bg-surface/65 px-4 py-6 text-center text-[12px] text-muted-foreground">
          {tr("coordinator.cardsEmpty")}
        </div>
      ) : (
        <ChatActionCardList cards={visible} expiredCardIds={expiredCardIds} {...actions} />
      )}
    </section>
  );
}
