import { ChevronDown, ChevronRight } from "lucide-react";
import * as React from "react";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { cn } from "@/lib/cn";

export type DisclosureSectionTone = "default" | "info" | "warning";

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
  meta?: React.ReactNode;
  collapsedSummary?: React.ReactNode;
  headerActions?: React.ReactNode;
  defaultOpen?: boolean;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  collapsible?: boolean;
  unmountOnCollapse?: boolean;
  tone?: DisclosureSectionTone;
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
  meta?: React.ReactNode;
  collapsedSummary?: React.ReactNode;
  headerActions?: React.ReactNode;
  collapsible: boolean;
  isOpen: boolean;
  headerClassName: string;
  onToggle: () => void;
}

function DisclosureHeader({
  title,
  icon,
  count,
  badge,
  meta,
  collapsedSummary,
  headerActions,
  collapsible,
  isOpen,
  headerClassName,
  onToggle,
}: DisclosureHeaderProps) {
  const chevron = isOpen ? (
    <ChevronDown className="size-3.5 shrink-0 text-muted-foreground" />
  ) : (
    <ChevronRight className="size-3.5 shrink-0 text-muted-foreground" />
  );

  const labelContent = (
    <span className="flex min-w-0 items-center gap-1.5">
      {icon && <span className="shrink-0 opacity-80">{icon}</span>}
      <span className="truncate text-[12px] font-medium text-foreground-secondary">
        {title}
      </span>
      {count !== undefined && (
        <span
          data-disclosure-count={String(count)}
          className="shrink-0 rounded-md bg-surface-subtle/80 px-1.5 py-0.5 font-mono text-[10.5px] leading-none text-muted-foreground tabular-nums"
        >
          {count}
        </span>
      )}
      {badge && <span className="shrink-0">{badge}</span>}
      {!isOpen && collapsedSummary && (
        <span className="min-w-0 truncate text-[11px] text-muted-foreground">
          ({collapsedSummary})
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
        "flex min-h-[34px] items-center gap-2 px-3 py-1.5 transition-colors",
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
 * Calm single-border disclosure group primitive modeled on History.
 * Enforces a single outer border with flat hairline-divided rows inside (no card-in-card).
 */
export function DisclosureSection({
  title,
  icon,
  count,
  badge,
  meta,
  collapsedSummary,
  headerActions,
  defaultOpen = true,
  open: controlledOpen,
  onOpenChange,
  collapsible = true,
  unmountOnCollapse = false,
  tone = "default",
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

  const handleToggle = React.useCallback(() => {
    if (!collapsible) return;
    const next = !isOpen;
    if (!isControlled) setUncontrolledOpen(next);
    onOpenChange?.(next);
  }, [collapsible, isControlled, isOpen, onOpenChange]);

  return (
    <section
      data-disclosure-section="true"
      data-disclosure-open={isOpen ? "true" : "false"}
      data-testid={testId}
      className={cn("overflow-hidden rounded-xl border", styles.container, className)}
      {...rest}
    >
      <DisclosureHeader
        title={title}
        icon={icon}
        count={count}
        badge={badge}
        meta={meta}
        collapsedSummary={collapsedSummary}
        headerActions={headerActions}
        collapsible={collapsible}
        isOpen={isOpen}
        headerClassName={styles.header}
        onToggle={handleToggle}
      />

      <SmoothCollapse open={isOpen}>
        <div
          data-disclosure-body="true"
          className={cn(
            styles.bodyBorder,
            divided && "divide-y divide-border-subtle",
            bodyClassName,
          )}
        >
          {(!unmountOnCollapse || isOpen) && children}
        </div>
      </SmoothCollapse>
    </section>
  );
}
