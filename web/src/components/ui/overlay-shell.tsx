import * as React from "react";
import { Button } from "@/components/ui/button";
import { Kbd } from "@/components/ui/kbd";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";

export interface OverlaySurfaceProps extends React.HTMLAttributes<HTMLDivElement> {
  children: React.ReactNode;
}

/**
 * Unified Quiet Precision framed container for full-stage overlays
 * (Exposé, Shift/Today, Agent Chat, Knowledge, Reality Graph).
 * Replaces disconnected floating glass islands with one crisp tactile surface.
 */
export function OverlaySurface({
  className,
  children,
  ...props
}: OverlaySurfaceProps) {
  return (
    <div
      data-slot="overlay-surface"
      className={cn(
        "flex h-full min-h-0 w-full flex-col overflow-hidden rounded-[20px] border border-border-strong/75 bg-surface text-foreground",
        "shadow-[0_24px_70px_-20px_oklch(0_0_0/18%),0_4px_18px_-6px_oklch(0_0_0/8%),inset_0_1px_0_oklch(1_0_0/85%)]",
        "dark:border-border-strong/65 dark:shadow-[0_28px_84px_-18px_oklch(0_0_0/78%),0_4px_18px_-6px_oklch(0_0_0/42%),inset_0_1px_0_oklch(1_0_0/7%)]",
        className,
      )}
      {...props}
    >
      {children}
    </div>
  );
}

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
 * Unified Quiet Precision overlay header with 3 balanced zones:
 * [Identity + Meta] · [Mode Tabs] · [Actions + Esc].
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
  framed = true,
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
          ? "min-h-12 border-b border-border-subtle bg-surface px-4 sm:px-5 py-2"
          : "px-1 pb-3 pt-1",
        className,
      )}
    >
      <div className="flex items-center gap-2 min-w-0">
        {icon ? (
          <span className="shrink-0 inline-flex size-6 items-center justify-center rounded-lg bg-surface-subtle/80">
            {icon}
          </span>
        ) : null}
        <h2 className="text-[14.5px] font-semibold tracking-[-0.015em] text-foreground truncate">
          {title}
        </h2>
        {meta ? (
          <span className="shrink-0 inline-flex items-center gap-1.5">{meta}</span>
        ) : null}
        {hint ? (
          <span className="hidden xl:inline truncate text-[11.5px] text-muted-foreground/85">
            · {hint}
          </span>
        ) : null}
      </div>

      <div className="flex min-w-0 max-w-full flex-wrap items-center gap-1.5">
        {tabs}
        {tabs && (actions || onClose) ? (
          <span aria-hidden="true" className="hidden sm:inline-block mx-0.5 h-3.5 w-px bg-border-subtle" />
        ) : null}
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

/** Flush secondary control band mounted directly below OverlayHeader (search, filters, time range). */
export function OverlaySubBar({
  className,
  children,
  ...props
}: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="overlay-subbar"
      className={cn(
        "shrink-0 flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle bg-surface-subtle/35 px-4 sm:px-5 py-2",
        className,
      )}
      {...props}
    >
      {children}
    </div>
  );
}

/** Quiet bottom status & keyboard shortcut bar anchored to the bottom of OverlaySurface. */
export function OverlayFooter({
  className,
  children,
  ...props
}: React.HTMLAttributes<HTMLElement>) {
  return (
    <footer
      data-slot="overlay-footer"
      className={cn(
        "shrink-0 flex flex-wrap items-center justify-between gap-2 border-t border-border-subtle bg-surface-subtle/35 px-4 sm:px-5 py-1.5 text-[11px] text-muted-foreground",
        className,
      )}
      {...props}
    >
      {children}
    </footer>
  );
}
