import * as React from "react";
import { cva, type VariantProps } from "class-variance-authority";
import { cn } from "@/lib/cn";

export const statusVariants = cva(
  [
    "inline-flex items-center gap-1.5 rounded-full border px-2 py-0.5",
    "text-[11px] font-medium leading-4 tracking-[-0.005em] whitespace-nowrap select-none",
    "shadow-[inset_0_1px_0_oklch(1_0_0/40%)] dark:shadow-[inset_0_1px_0_oklch(1_0_0/6%)]",
    "transition-colors duration-150",
  ],
  {
    variants: {
      variant: {
        success: "border-success-border bg-success-bg text-success-fg",
        warning: "border-warning-border bg-warning-bg text-warning-fg",
        danger: "border-danger-border bg-danger-bg text-danger-fg",
        info: "border-info-border bg-info-bg text-info-fg",
        neutral: "border-border bg-surface-subtle text-foreground-secondary",
      },
    },
    defaultVariants: {
      variant: "neutral",
    },
  },
);

/**
 * Dice UI Status pill with OKLCH semantic tokens and optional live radar ping.
 */
export function Status({
  variant = "neutral",
  ping = false,
  className,
  children,
  ...props
}: React.ComponentProps<"span"> &
  VariantProps<typeof statusVariants> & {
    ping?: boolean;
  }) {
  const resolvedVariant = variant ?? "neutral";

  return (
    <span
      data-slot="status"
      data-variant={resolvedVariant}
      className={cn(statusVariants({ variant: resolvedVariant }), className)}
      {...props}
    >
      <span
        aria-hidden="true"
        data-slot="status-indicator"
        className="relative flex size-1.5 shrink-0 items-center justify-center"
      >
        {ping && (
          <span className="absolute inline-flex size-full animate-ping rounded-full bg-current opacity-65 motion-reduce:animate-none" />
        )}
        <span className="relative inline-flex size-1.5 rounded-full bg-current" />
      </span>
      <span data-slot="status-label">{children}</span>
    </span>
  );
}
