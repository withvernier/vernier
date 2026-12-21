import * as React from "react";
import { cn } from "@/lib/cn";

/**
 * Unified Swiss tactile segmented control track (`rounded-lg` outer rail, `rounded-[6px]` raised active keycap).
 * Used consistently across Diff target switcher, Unified/Split toggle, Thread sort, and filter strips.
 */
export function SegmentedTrack({
  className,
  children,
  ...props
}: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="segmented-track"
      className={cn(
        "inline-flex h-7 items-center gap-0.5 rounded-lg border p-0.5 select-none",
        "border-[color-mix(in_oklch,var(--border)_75%,transparent)] bg-[color-mix(in_oklch,var(--surface-subtle)_88%,var(--canvas))]",
        "dark:border-[color-mix(in_oklch,var(--border)_85%,transparent)] dark:bg-[color-mix(in_oklch,var(--canvas)_72%,var(--surface))]",
        className,
      )}
      {...props}
    >
      {children}
    </div>
  );
}

export function SegmentedItem({
  active,
  className,
  children,
  ...props
}: React.ButtonHTMLAttributes<HTMLButtonElement> & {
  active: boolean;
}) {
  return (
    <button
      type="button"
      data-slot="segmented-item"
      data-active={active ? "true" : "false"}
      className={cn(
        "inline-flex h-6 items-center justify-center gap-1.5 rounded-[6px] px-2.5 text-xs font-medium whitespace-nowrap",
        "transition-[background-color,color,box-shadow] duration-150 ease-[cubic-bezier(0.22,1,0.36,1)] cursor-pointer outline-none",
        "focus-visible:ring-2 focus-visible:ring-[var(--ring)]",
        "disabled:pointer-events-none disabled:opacity-45",
        active
          ? [
              "bg-surface text-foreground shadow-xs ring-1 ring-[color-mix(in_oklch,var(--border-subtle)_80%,var(--border))]",
              "dark:bg-[color-mix(in_oklch,var(--surface-subtle)_92%,var(--foreground))] dark:ring-[color-mix(in_oklch,var(--border)_90%,transparent)]",
              "dark:shadow-[0_1px_2px_color-mix(in_oklch,var(--canvas)_75%,transparent)]",
            ]
          : "text-muted-foreground hover:text-foreground",
        className,
      )}
      {...props}
    >
      {children}
    </button>
  );
}
