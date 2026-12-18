import * as React from "react";
import { cn } from "@/lib/cn";

/**
 * Dice UI BadgeOverflow primitive: renders a clean capped list of badges/chips
 * with an interactive "+N ещё" / "Свернуть" trigger pill to expand or collapse in place.
 */
export function BadgeOverflow<T>({
  items,
  max = 8,
  getKey,
  renderBadge,
  className,
  moreLabel = (n) => `+${n} ещё`,
  lessLabel = "Свернуть",
}: {
  items: T[];
  max?: number;
  getKey: (item: T, index: number) => string;
  renderBadge: (item: T, index: number) => React.ReactNode;
  className?: string;
  moreLabel?: (hiddenCount: number) => string;
  lessLabel?: string;
}) {
  const [expanded, setExpanded] = React.useState(false);

  if (items.length === 0) return null;

  const clampedMax = Math.max(0, Math.floor(max));
  const hiddenCount = Math.max(0, items.length - clampedMax);
  const visible = expanded ? items : items.slice(0, clampedMax);

  return (
    <div
      data-slot="badge-overflow"
      data-expanded={expanded ? "true" : "false"}
      className={cn("flex flex-wrap items-center gap-1.5", className)}
    >
      {visible.map((item, idx) => (
        <span
          key={getKey(item, idx)}
          data-slot="badge-overflow-item"
          className="inline-flex max-w-full"
        >
          {renderBadge(item, idx)}
        </span>
      ))}
      {hiddenCount > 0 && (
        <button
          type="button"
          data-slot="badge-overflow-trigger"
          aria-expanded={expanded}
          onClick={() => setExpanded((prev) => !prev)}
          className={cn(
            "inline-flex items-center rounded-md border border-border-subtle bg-surface-subtle/80 px-2 py-0.5",
            "font-mono text-[10.5px] font-medium leading-4 tabular-nums text-muted-foreground",
            "shadow-[inset_0_1px_0_oklch(1_0_0/40%)] dark:shadow-[inset_0_1px_0_oklch(1_0_0/6%)]",
            "transition-[background-color,border-color,color,transform] duration-150",
            "hover:border-border-strong hover:bg-surface-hover hover:text-foreground active:scale-[0.98]",
            "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)] cursor-pointer",
          )}
        >
          {expanded ? lessLabel : moreLabel(hiddenCount)}
        </button>
      )}
    </div>
  );
}
