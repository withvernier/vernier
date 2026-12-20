import { ChevronDown, ChevronRight } from "lucide-react";
import * as React from "react";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { cn } from "@/lib/cn";

export type DisclosureSectionTone = "default" | "info" | "warning";
export type DisclosureSectionVariant = "card" | "hairline";

const TONE_STYLES: Record<
  DisclosureSectionTone,
  { container: string; header: string; bodyBorder: string }
> = {
  default: {
    container: "border-border-subtle bg-surface",
    header: "bg-surface-subtle/30 hover:bg-surface-subtle/50",
    bodyBorder: "border-t border-border-subtle",
  },
  info: {
    container: "border-info-border/75 bg-surface",
    header: "bg-info-bg/25 hover:bg-info-bg/40",
    bodyBorder: "border-t border-info-border/55",
  },
  warning: {
    container: "border-warning-border/75 bg-surface",
    header: "bg-warning-bg/25 hover:bg-warning-bg/40",
    bodyBorder: "border-t border-warning-border/55",
  },
};

/** Shared flat-row styling for items inside a divided DisclosureSection (max 1 border level). */
export const DISCLOSURE_ROW_CLASS =
  "px-3.5 py-2.5 transition-colors hover:bg-surface-subtle/45";

export interface DisclosureSectionProps
  extends Omit<React.HTMLAttributes<HTMLElement>, "title" | "children"> {
  title: React.ReactNode;
  icon?: React.ReactNode;
  count?: number | string;
  badge?: React.ReactNode;
  subtitle?: React.ReactNode;
  meta?: React.ReactNode;
  collapsedSummary?: React.ReactNode;
  headerActions?: React.ReactNode;
  defaultOpen?: boolean;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  collapsible?: boolean;
  unmountOnCollapse?: boolean;
  tone?: DisclosureSectionTone;
  /** "card" wraps in a rounded border (for canvas lists); "hairline" uses a quiet top border (ADR-0025 inside sheets). */
  variant?: DisclosureSectionVariant;
  /** Separate direct child rows with crisp hairlines (default: true). */
  divided?: boolean;
  bodyClassName?: string;
  testId?: string;
  children: React.ReactNode;
}

interface DisclosureHeaderProps {
  title: React.ReactNode;
  icon?: React.ReactNode;
  count?: number | string;
  badge?: React.ReactNode;
  subtitle?: React.ReactNode;
  meta?: React.ReactNode;
  collapsedSummary?: React.ReactNode;
  headerActions?: React.ReactNode;
  collapsible: boolean;
  isOpen: boolean;
  variant: DisclosureSectionVariant;
  headerClassName: string;
  onToggle: () => void;
}

function DisclosureHeader({
  title,
  icon,
  count,
  badge,
  subtitle,
  meta,
  collapsedSummary,
  headerActions,
  collapsible,
  isOpen,
  variant,
  headerClassName,
  onToggle,
}: DisclosureHeaderProps) {
  const isHairline = variant === "hairline";
  const chevron = isOpen ? (
    <ChevronDown className="size-3.5 shrink-0 text-muted-foreground" />
  ) : (
    <ChevronRight className="size-3.5 shrink-0 text-muted-foreground" />
  );

  const labelContent = (
    <span className="flex min-w-0 items-center gap-1.5">
      {icon && <span className="shrink-0 opacity-75">{icon}</span>}
      <span
        className={cn(
          Boolean(subtitle) || (!isOpen && Boolean(collapsedSummary))
            ? "shrink-0"
            : "truncate",
          isHairline
            ? "text-[11px] font-semibold uppercase tracking-[0.06em] text-muted-foreground"
            : "text-[12px] font-medium text-foreground-secondary",
        )}
      >
        {title}
      </span>
      {count !== undefined && (
        <span
          data-disclosure-count={String(count)}
          className="inline-flex h-5 shrink-0 items-center rounded-md bg-surface-subtle px-1.5 font-mono text-[11px] font-medium leading-none text-muted-foreground tabular-nums"
        >
          {count}
        </span>
      )}
      {badge && <span className="shrink-0">{badge}</span>}
      {subtitle && (
        <span className="flex min-w-0 items-center gap-1.5 truncate text-[11.5px] font-normal text-muted-foreground">
          {subtitle}
        </span>
      )}
      {!isOpen && collapsedSummary && (
        <span className="min-w-0 truncate text-[11.5px] font-normal text-muted-foreground">
          {isHairline ? `· ${collapsedSummary}` : `(${collapsedSummary})`}
        </span>
      )}
    </span>
  );

  const metaContent = meta ? (
    <span className="flex shrink-0 flex-wrap items-center gap-1.5 font-mono text-[10.5px] text-muted-foreground tabular-nums">
      {meta}
    </span>
  ) : null;

  return (
    <div
      className={cn(
        "flex items-center gap-2 transition-colors",
        isHairline
          ? "min-h-[38px] px-3.5 py-2.5 hover:bg-surface-hover/45"
          : "min-h-[34px] px-3 py-1.5",
        headerClassName,
      )}
    >
      {collapsible ? (
        <button
          type="button"
          onClick={onToggle}
          aria-expanded={isOpen}
          className="flex min-w-0 flex-1 items-center justify-between gap-2 rounded-md text-left text-muted-foreground transition-colors hover:text-foreground cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)]"
        >
          {labelContent}
          <span className="flex shrink-0 items-center gap-2">
            {metaContent}
            {!headerActions && chevron}
          </span>
        </button>
      ) : (
        <div className="flex min-w-0 flex-1 items-center justify-between gap-2">
          {labelContent}
          {metaContent}
        </div>
      )}
      {headerActions && (
        <div className="flex shrink-0 items-center gap-1.5">{headerActions}</div>
      )}
      {collapsible && headerActions && (
        <button
          type="button"
          tabIndex={-1}
          aria-hidden="true"
          onClick={onToggle}
          className="shrink-0 rounded p-0.5 text-muted-foreground transition-colors hover:text-foreground cursor-pointer"
        >
          {chevron}
        </button>
      )}
    </div>
  );
}

/**
 * Calm single-border or hairline disclosure section primitive.
 * Use variant="hairline" inside sheets (ADR-0025: zero card-in-card borders).
 */
export function DisclosureSection({
  title,
  icon,
  count,
  badge,
  subtitle,
  meta,
  collapsedSummary,
  headerActions,
  defaultOpen = true,
  open: controlledOpen,
  onOpenChange,
  collapsible = true,
  unmountOnCollapse = false,
  tone = "default",
  variant = "card",
  divided = true,
  bodyClassName,
  className,
  testId,
  children,
  ...rest
}: DisclosureSectionProps) {
  const [uncontrolledOpen, setUncontrolledOpen] = React.useState(defaultOpen);
  const isControlled = controlledOpen !== undefined;
  const isOpen = collapsible ? (isControlled ? controlledOpen : uncontrolledOpen) : true;
  const styles = TONE_STYLES[tone];
  const isHairline = variant === "hairline";

  const handleToggle = React.useCallback(() => {
    if (!collapsible) return;
    const next = !isOpen;
    if (!isControlled) setUncontrolledOpen(next);
    onOpenChange?.(next);
  }, [collapsible, isControlled, isOpen, onOpenChange]);

  return (
    <section
      data-disclosure-section="true"
      data-disclosure-variant={variant}
      data-disclosure-open={isOpen ? "true" : "false"}
      data-testid={testId}
      className={cn(
        isHairline
          ? "overflow-hidden rounded-xl border border-border/60 bg-surface-subtle/35"
          : cn("overflow-hidden rounded-xl border", styles.container),
        className,
      )}
      {...rest}
    >
      <DisclosureHeader
        title={title}
        icon={icon}
        count={count}
        badge={badge}
        subtitle={subtitle}
        meta={meta}
        collapsedSummary={collapsedSummary}
        headerActions={headerActions}
        collapsible={collapsible}
        isOpen={isOpen}
        variant={variant}
        headerClassName={isHairline ? "" : styles.header}
        onToggle={handleToggle}
      />

      <SmoothCollapse open={isOpen}>
        <div
          data-disclosure-body="true"
          className={cn(
            isHairline
              ? "border-t border-border/50 px-3.5 py-2.5"
              : styles.bodyBorder,
            divided && "divide-y divide-border-subtle/60",
            bodyClassName,
          )}
        >
          {(!unmountOnCollapse || isOpen) && children}
        </div>
      </SmoothCollapse>
    </section>
  );
}
