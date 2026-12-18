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
        "inline-flex items-center gap-0.5 rounded-lg border border-border-subtle bg-surface-subtle/75 p-0.5 select-none",
        "shadow-[inset_0_1px_1.5px_oklch(0_0_0/3%)] dark:bg-black/24 dark:border-white/[0.07] dark:shadow-[inset_0_1px_2px_oklch(0_0_0/35%)]",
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
        "inline-flex h-6 items-center justify-center gap-1 rounded-[6px] px-2 text-[11px] font-medium whitespace-nowrap",
        "transition-[background-color,color,box-shadow] duration-150 ease-[cubic-bezier(0.22,1,0.36,1)] cursor-pointer outline-none",
        "focus-visible:ring-2 focus-visible:ring-[var(--ring)]",
        active
          ? "bg-surface text-foreground shadow-[0_1px_2px_oklch(0_0_0/8%),0_0_0_1px_var(--border-subtle)] dark:bg-white/[0.095] dark:shadow-[0_1px_3px_oklch(0_0_0/36%),inset_0_1px_0_oklch(1_0_0/11%)]"
          : "text-muted-foreground hover:text-foreground",
        className,
      )}
      {...props}
    >
      {children}
    </button>
  );
}
