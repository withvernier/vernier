import * as React from "react";
import { cn } from "@/lib/cn";

export interface KbdProps extends React.HTMLAttributes<HTMLElement> {
  variant?: "default" | "inverted";
}

export function Kbd({
  className,
  variant = "default",
  ...props
}: KbdProps) {
  return (
    <kbd
      data-slot="kbd"
      data-variant={variant}
      className={cn(
        "inline-flex h-[19px] min-w-[19px] shrink-0 select-none items-center justify-center rounded-[5px]",
        "border px-1 font-mono text-[10.5px] font-medium leading-none tracking-tight",
        variant === "inverted"
          ? "border-foreground/18 bg-surface/85 text-foreground-secondary shadow-none dark:border-foreground/18 dark:bg-surface/65 dark:text-foreground-secondary dark:shadow-none"
          : [
              "border-border bg-surface text-muted-foreground",
              "shadow-[0_1.5px_0_var(--border-strong),inset_0_1px_0_oklch(1_0_0/70%)]",
              "dark:bg-surface-subtle/80 dark:shadow-[0_1.5px_0_oklch(0_0_0/60%),inset_0_1px_0_oklch(1_0_0/8%)]",
            ],
        className,
      )}
      {...props}
    />
  );
}
