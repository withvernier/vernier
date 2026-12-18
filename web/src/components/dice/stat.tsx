import * as React from "react";
import { cva, type VariantProps } from "class-variance-authority";
import { cn } from "@/lib/cn";

export const statIndicatorVariants = cva(
  [
    "inline-flex size-7 shrink-0 items-center justify-center rounded-lg border",
    "shadow-[inset_0_1px_0_oklch(1_0_0/45%)] dark:shadow-[inset_0_1px_0_oklch(1_0_0/8%)]",
    "transition-colors duration-150 [&_svg]:size-3.5 [&_svg]:shrink-0",
  ],
  {
    variants: {
      variant: {
        neutral: "border-border-subtle bg-surface-subtle text-muted-foreground",
        info: "border-info-border bg-info-bg text-info-fg",
        success: "border-success-border bg-success-bg text-success-fg",
        warning: "border-warning-border bg-warning-bg text-warning-fg",
        danger: "border-danger-border bg-danger-bg text-danger-fg",
      },
    },
    defaultVariants: {
      variant: "neutral",
    },
  },
);

/**
 * Dice UI Stat compound primitives for crisp KPI cards in Today / Inbox Zero views.
 */
export function Stat({
  className,
  ...props
}: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="stat"
      className={cn(
        "group/stat relative flex flex-col gap-1.5 rounded-2xl border border-border bg-surface p-4 coss-panel",
        "transition-[border-color,box-shadow] duration-200 hover:border-border-strong",
        className,
      )}
      {...props}
    />
  );
}

export function StatHeader({
  className,
  ...props
}: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="stat-header"
      className={cn("flex items-center justify-between gap-2.5", className)}
      {...props}
    />
  );
}

export function StatLabel({
  className,
  ...props
}: React.ComponentProps<"span">) {
  return (
    <span
      data-slot="stat-label"
      className={cn(
        "text-[11px] font-medium uppercase tracking-[0.06em] text-muted-foreground",
        className,
      )}
      {...props}
    />
  );
}

export function StatIndicator({
  variant = "neutral",
  className,
  ...props
}: React.ComponentProps<"span"> &
  VariantProps<typeof statIndicatorVariants>) {
  const resolvedVariant = variant ?? "neutral";

  return (
    <span
      data-slot="stat-indicator"
      data-variant={resolvedVariant}
      className={cn(
        statIndicatorVariants({ variant: resolvedVariant }),
        className,
      )}
      {...props}
    />
  );
}

export function StatValue({
  className,
  ...props
}: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="stat-value"
      className={cn(
        "mt-0.5 font-mono text-[26px] font-semibold leading-none tracking-[-0.03em] text-foreground tabular-nums",
        className,
      )}
      {...props}
    />
  );
}

export function StatDescription({
  className,
  ...props
}: React.ComponentProps<"p">) {
  return (
    <p
      data-slot="stat-description"
      className={cn(
        "mt-0.5 text-[12px] leading-snug text-muted-foreground",
        className,
      )}
      {...props}
    />
  );
}
