import * as React from "react";
import { X } from "lucide-react";
import { cn } from "@/lib/cn";

/**
 * Dice UI ActionBar compound primitives for floating decision & bulk triage docks.
 * Crafted as a tactile floating glass pill with layered elevation and strict single-row geometry.
 */
export function ActionBar({
  open = true,
  className,
  children,
  ...props
}: React.ComponentProps<"div"> & {
  open?: boolean;
}) {
  if (!open) return null;

  return (
    <div
      role="toolbar"
      aria-orientation="horizontal"
      data-slot="action-bar"
      data-state="open"
      className={cn(
        "pointer-events-auto inline-flex max-w-full flex-nowrap items-center gap-1.5 sm:gap-2 overflow-x-auto no-scrollbar",
        "rounded-2xl border border-border-strong/75 bg-surface/92 px-2.5 py-1.5 text-foreground backdrop-blur-xl",
        "supports-[backdrop-filter]:bg-surface/85",
        "shadow-[0_12px_36px_-10px_oklch(0_0_0/18%),0_2px_6px_-1px_oklch(0_0_0/8%),inset_0_1px_0_oklch(1_0_0/50%)]",
        "dark:border-border-strong/85 dark:bg-surface/94",
        "dark:shadow-[0_14px_40px_-10px_oklch(0_0_0/65%),0_2px_8px_-1px_oklch(0_0_0/40%),inset_0_1px_0_oklch(1_0_0/10%)]",
        "transition-[opacity,transform] duration-200 ease-out starting:opacity-0 starting:translate-y-2 starting:scale-[0.98]",
        className,
      )}
      {...props}
    >
      {children}
    </div>
  );
}

export function ActionBarSelection({
  className,
  children,
  ...props
}: React.ComponentProps<"span">) {
  return (
    <span
      data-slot="action-bar-selection"
      className={cn(
        "inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg border border-border-subtle bg-surface-subtle/90 px-2.5 py-1 text-[12px] font-medium leading-4 tracking-[-0.005em] text-foreground tabular-nums",
        "shadow-[inset_0_1px_0_oklch(1_0_0/45%)] dark:shadow-[inset_0_1px_0_oklch(1_0_0/6%)]",
        className,
      )}
      {...props}
    >
      {children}
    </span>
  );
}

export function ActionBarGroup({
  className,
  children,
  ...props
}: React.ComponentProps<"div">) {
  return (
    <div
      role="group"
      data-slot="action-bar-group"
      className={cn("inline-flex shrink-0 flex-nowrap items-center gap-1.5", className)}
      {...props}
    >
      {children}
    </div>
  );
}

export function ActionBarSeparator({
  className,
  ...props
}: React.ComponentProps<"span">) {
  return (
    <span
      role="separator"
      aria-orientation="vertical"
      aria-hidden="true"
      data-slot="action-bar-separator"
      className={cn("mx-0.5 h-4 w-px shrink-0 bg-border-strong/65", className)}
      {...props}
    />
  );
}

export function ActionBarClose({
  onClick,
  label = "Сбросить",
  className,
  ...props
}: Omit<React.ComponentProps<"button">, "onClick"> & {
  onClick: () => void;
  label?: string;
}) {
  return (
    <button
      type="button"
      data-slot="action-bar-close"
      onClick={onClick}
      aria-label={label}
      title={label}
      className={cn(
        "inline-flex size-7 shrink-0 items-center justify-center rounded-lg text-muted-foreground",
        "transition-[background-color,color,transform] duration-150 hover:bg-surface-subtle hover:text-foreground active:scale-95",
        "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)] cursor-pointer",
        className,
      )}
      {...props}
    >
      <X className="size-3.5" />
    </button>
  );
}
