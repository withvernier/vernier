import * as React from "react";
import { useT } from "@/lib/i18n";
import { ADR_COLLAPSED_LIMIT, formatAdrTitle } from "./connections-rail-model";
import type { ConnectionCardItem } from "./desk-connection-card";
import type { SlidingDeskProps } from "./desk-props";

const DeskAdrToggleLabel = React.memo(function DeskAdrToggleLabel({
  expanded,
  hiddenCount,
}: {
  expanded: boolean;
  hiddenCount: number;
}) {
  const tr = useT();
  return (
    <span>
      {expanded
        ? tr("sheet.gitImpactCollapseAdr")
        : tr("rail.showMoreAdr", { count: hiddenCount })}
    </span>
  );
});

export function DeskAdrStack({
  cards,
  expanded,
  onToggleExpanded,
  onHoverLinkSheet,
}: {
  cards: ConnectionCardItem[];
  expanded: boolean;
  onToggleExpanded: () => void;
  onHoverLinkSheet: SlidingDeskProps["onHoverLinkSheet"];
}) {
  const hiddenCount = Math.max(0, cards.length - ADR_COLLAPSED_LIMIT);
  const visibleCards = expanded ? cards : cards.slice(0, ADR_COLLAPSED_LIMIT);

  return (
    <div
      data-adr-stack="true"
      className="overflow-hidden rounded-xl border border-border/80 bg-surface/94 divide-y divide-border-subtle"
    >
      {visibleCards.map((card) => (
        <button
          key={card.id}
          type="button"
          data-adr-row={card.badge}
          data-flow-ghost-id={card.id}
          data-flow-ghost-tone={card.tone}
          data-flow-ghost-target={card.targetId ?? card.id}
          onMouseEnter={() => onHoverLinkSheet(card.targetId ?? card.id)}
          onMouseLeave={() => onHoverLinkSheet(null)}
          onClick={card.onOpen}
          className="group flex w-full items-baseline gap-2 px-2.5 py-1.5 text-left transition-colors hover:bg-surface-subtle/80 cursor-pointer"
        >
          <span className="shrink-0 font-mono text-[10.5px] font-semibold tracking-tight text-l2-fg">
            {card.badge}
          </span>
          <span className="min-w-0 flex-1 truncate text-[11.5px] text-foreground-secondary group-hover:text-foreground">
            {formatAdrTitle(card)}
          </span>
          {card.inTrailIndex !== undefined && (
            <span className="shrink-0 rounded border border-border-subtle bg-surface-subtle px-1 py-0 font-mono text-[9.5px] text-muted-foreground">
              #{card.inTrailIndex + 1}
            </span>
          )}
        </button>
      ))}
      {hiddenCount > 0 && (
        <button
          type="button"
          data-adr-toggle="true"
          onClick={onToggleExpanded}
          className="flex w-full items-center justify-between bg-surface-subtle/60 px-2.5 py-1.5 text-left text-[11px] font-medium text-muted-foreground transition-colors hover:bg-surface-subtle hover:text-foreground cursor-pointer"
        >
          <DeskAdrToggleLabel expanded={expanded} hiddenCount={hiddenCount} />
        </button>
      )}
    </div>
  );
}
