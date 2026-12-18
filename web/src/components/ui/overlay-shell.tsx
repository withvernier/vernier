import * as React from "react";
import { Button } from "@/components/ui/button";
import { Kbd } from "@/components/ui/kbd";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";

export interface OverlayHeaderProps {
  icon?: React.ReactNode;
  title: string;
  meta?: React.ReactNode;
  hint?: string;
  tabs?: React.ReactNode;
  actions?: React.ReactNode;
  onClose?: () => void;
  closeLabel?: string;
  framed?: boolean;
  className?: string;
  onClick?: React.MouseEventHandler<HTMLElement>;
}

/**
 * Unified single-row Quiet Precision overlay header modeled on Knowledge Catalog.
 * Keeps frameless blurred overlays visually consistent across Штаб, Чат, Знания, Граф, and Обзор.
 */
export function OverlayHeader({
  icon,
  title,
  meta,
  hint,
  tabs,
  actions,
  onClose,
  closeLabel,
  framed = false,
  className,
  onClick,
}: OverlayHeaderProps) {
  const t = useT();
  const effectiveCloseLabel = closeLabel ?? t("common.back");
  return (
    <header
      data-slot="overlay-header"
      onClick={onClick}
      className={cn(
        "shrink-0 flex flex-wrap items-center justify-between gap-2 gap-y-1.5",
        framed
          ? "min-h-[48px] border-b border-border-subtle px-4 py-1.5"
          : "px-1 pb-3 pt-1",
        className,
      )}
    >
      <div className="flex items-center gap-2 min-w-0">
        {icon ? <span className="shrink-0 inline-flex items-center">{icon}</span> : null}
        <h2 className="text-[14px] font-semibold tracking-tight text-foreground truncate">
          {title}
        </h2>
        {meta ? <span className="shrink-0 inline-flex items-center gap-1.5">{meta}</span> : null}
        {hint ? (
          <span className="hidden lg:inline truncate text-[12px] text-muted-foreground">
            · {hint}
          </span>
        ) : null}
      </div>

      <div className="flex min-w-0 max-w-full flex-wrap items-center gap-1.5">
        {tabs}
        {actions}
        {onClose && (
          <Button variant="outline" size="xs" onClick={onClose} className="ml-0.5">
            {effectiveCloseLabel}
            <Kbd className="ml-1">Esc</Kbd>
          </Button>
        )}
      </div>
    </header>
  );
}

export interface QuietMetricItemProps extends React.HTMLAttributes<HTMLDivElement> {
  label: string;
  value: React.ReactNode;
  secondary?: React.ReactNode;
  tone?: "default" | "success" | "warning" | "danger" | "info";
  action?: React.ReactNode;
}

const METRIC_VALUE_TONE: Record<NonNullable<QuietMetricItemProps["tone"]>, string> = {
  default: "text-foreground",
  success: "text-success-fg",
  warning: "text-warning-fg",
  danger: "text-danger-fg",
  info: "text-info-fg",
};

/**
 * Compact hairline-separated metric cell inside QuietMetricStrip.
 */
export function QuietMetricItem({
  label,
  value,
  secondary,
  tone = "default",
  action,
  className,
  ...props
}: QuietMetricItemProps) {
  return (
    <div
      data-slot="quiet-metric-item"
      className={cn(
        "flex items-center gap-2 px-3 py-1.5 min-w-0",
        className,
      )}
      {...props}
    >
      <span className="text-[11px] text-muted-foreground whitespace-nowrap">{label}</span>
      <span className={cn("font-mono text-[12.5px] font-semibold tabular-nums whitespace-nowrap", METRIC_VALUE_TONE[tone])}>
        {value}
      </span>
      {secondary ? (
        <span className="font-mono text-[10.5px] text-muted-foreground whitespace-nowrap">
          {secondary}
        </span>
      ) : null}
      {action ? <span className="inline-flex items-center gap-1 shrink-0">{action}</span> : null}
    </div>
  );
}

export interface QuietMetricStripProps extends React.HTMLAttributes<HTMLDivElement> {
  trailing?: React.ReactNode;
}

/**
 * Single calm hairline-divided inline metric bar replacing heavy KPI stat boxes.
 */
export function QuietMetricStrip({
  children,
  trailing,
  className,
  ...props
}: QuietMetricStripProps) {
  return (
    <div
      data-slot="quiet-metric-strip"
      className={cn(
        "shrink-0 flex flex-wrap items-center justify-between gap-2 rounded-xl border border-border bg-surface/95 coss-panel",
        className,
      )}
      {...props}
    >
      <div className="flex flex-wrap items-center divide-x divide-border-subtle">
        {children}
      </div>
      {trailing ? (
        <div className="flex flex-wrap items-center gap-1.5 px-2.5 py-1 shrink-0">
          {trailing}
        </div>
      ) : null}
    </div>
  );
}
