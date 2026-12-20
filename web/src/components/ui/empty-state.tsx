import type * as React from "react";
import { cn } from "@/lib/cn";

export interface EmptyStateProps
  extends Omit<React.HTMLAttributes<HTMLDivElement>, "title"> {
  icon?: React.ReactNode;
  title?: React.ReactNode;
  description?: React.ReactNode;
  action?: React.ReactNode;
  size?: "sm" | "md" | "lg";
}

const SIZE_CLASSES: Record<NonNullable<EmptyStateProps["size"]>, string> = {
  sm: "rounded-xl px-4 py-5 text-[12px]",
  md: "rounded-2xl px-5 py-7 text-[12.5px]",
  lg: "rounded-2xl px-6 py-10 text-[12.5px]",
};

export function EmptyState({
  icon,
  title,
  description,
  action,
  size = "md",
  className,
  children,
  ...props
}: EmptyStateProps) {
  return (
    <div
      data-slot="empty-state"
      className={cn(
        "border border-dashed border-border bg-surface/60 text-center text-muted-foreground space-y-2",
        SIZE_CLASSES[size],
        className,
      )}
      {...props}
    >
      {icon && (
        <div className="flex justify-center text-muted-foreground/75" aria-hidden="true">
          {icon}
        </div>
      )}
      {title && (
        <div className="text-[13px] font-medium text-foreground">{title}</div>
      )}
      {description && (
        <div className="text-[12px] leading-relaxed text-muted-foreground">
          {description}
        </div>
      )}
      {children}
      {action && <div className="pt-1 flex justify-center">{action}</div>}
    </div>
  );
}
