import * as React from "react";
import { cva, type VariantProps } from "class-variance-authority";
import { cn } from "@/lib/cn";

const badgeVariants = cva(
  [
    "inline-flex shrink-0 items-center gap-1.5 border py-0.5",
    "text-[11px] font-medium leading-4 tracking-[-0.005em] whitespace-nowrap",
    "transition-colors duration-150 select-none",
    "[&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-3",
  ],
  {
    variants: {
      variant: {
        default: "border-foreground/20 bg-surface-subtle text-foreground font-semibold",
        neutral: "border-border-subtle bg-surface-subtle text-foreground-secondary",
        outline: "border-border bg-surface text-foreground-secondary",
        success: "border-success-border bg-success-bg text-success-fg",
        warning: "border-warning-border bg-warning-bg text-warning-fg",
        danger: "border-danger-border bg-danger-bg text-danger-fg",
        info: "border-info-border bg-info-bg text-info-fg",
      },
      mono: {
        true: "rounded-md px-1.5 font-mono text-[11px] tracking-tight tabular-nums",
        false: "rounded-full px-2",
      },
    },
    defaultVariants: {
      variant: "neutral",
      mono: false,
    },
  },
);

export interface BadgeProps
  extends React.HTMLAttributes<HTMLSpanElement>,
    VariantProps<typeof badgeVariants> {
  dot?: boolean;
  pulse?: boolean;
}

export function Badge({
  className,
  variant,
  mono,
  dot = false,
  pulse = false,
  children,
  ...props
}: BadgeProps) {
  return (
    <span
      data-slot="badge"
      className={cn(badgeVariants({ variant, mono }), className)}
      {...props}
    >
      {dot && (
        <span className="relative flex size-1.5 shrink-0" aria-hidden="true">
          {pulse && (
            <span className="absolute inline-flex size-full animate-ping rounded-full bg-current opacity-60" />
          )}
          <span className="relative inline-flex size-1.5 rounded-full bg-current" />
        </span>
      )}
      {children}
    </span>
  );
}

export { badgeVariants };
