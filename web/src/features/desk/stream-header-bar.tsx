import * as React from "react";
import { Popover } from "@base-ui/react/popover";
import {
  Layers,
  PanelLeftClose,
  Search,
  SlidersHorizontal,
  X,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import { Tooltip } from "@/components/ui/tooltip";
import type { RiskLevel } from "@/data/mock-desk-types";
import { cn } from "@/lib/cn";
import {
  LEVEL_COLOR,
  LEVEL_TOOLTIP,
  RISK_COLOR,
  type DecisionLevel,
} from "@/lib/color-coding";
import { type MessageKey, useT } from "@/lib/i18n";
import type { StreamOriginFilter, StreamScope } from "./stream-sheet";

const DECISION_LEVELS: DecisionLevel[] = ["L1", "L2", "L3", "L4"];
const RISK_LEVELS: RiskLevel[] = ["low", "medium", "high"];
const ORIGIN_OPTIONS: { id: StreamOriginFilter; labelKey: MessageKey }[] = [
  { id: "all", labelKey: "stream.filterOriginAll" },
  { id: "internal", labelKey: "stream.filterOriginInternal" },
  { id: "external", labelKey: "stream.filterOriginExternal" },
];

function FilterLevelRiskFields({
  levels,
  risks,
  discrepancyOnly,
  onToggleLevel,
  onToggleRisk,
  onToggleDiscrepancyOnly,
}: {
  levels: DecisionLevel[];
  risks: RiskLevel[];
  discrepancyOnly: boolean;
  onToggleLevel: (lvl: DecisionLevel) => void;
  onToggleRisk: (rk: RiskLevel) => void;
  onToggleDiscrepancyOnly: () => void;
}) {
  const t = useT();
  return (
    <>
      <div className="space-y-1.5">
        <span className="block text-[10.5px] font-semibold uppercase tracking-wider text-muted-foreground">
          {t("stream.filterLevelHeading")}
        </span>
        <div className="grid grid-cols-2 gap-1.5">
          {DECISION_LEVELS.map((lvl) => {
            const lc = LEVEL_COLOR[lvl];
            const active = levels.includes(lvl);
            return (
              <button
                key={lvl}
                type="button"
                title={LEVEL_TOOLTIP[lvl]}
                onClick={() => onToggleLevel(lvl)}
                className={cn(
                  "inline-flex items-center gap-1.5 rounded-lg border px-2 py-1.5 text-left text-[11px] font-medium transition-colors cursor-pointer",
                  active
                    ? lc.pill
                    : "border-border-subtle bg-surface-subtle/40 text-foreground-secondary hover:border-border hover:bg-surface-subtle",
                )}
              >
                <span className={cn("size-1.5 shrink-0 rounded-full", lc.dot)} />
                <span className="font-mono text-[10.5px] font-semibold shrink-0">{lc.gateCode}</span>
                <span className="truncate text-[10.5px] opacity-85">{lc.short}</span>
              </button>
            );
          })}
        </div>
      </div>

      <div className="space-y-1.5">
        <span className="block text-[10.5px] font-semibold uppercase tracking-wider text-muted-foreground">
          {t("stream.filterRiskHeading")}
        </span>
        <div className="flex flex-wrap gap-1.5">
          {RISK_LEVELS.map((rk) => {
            const rc = RISK_COLOR[rk];
            const active = risks.includes(rk);
            return (
              <button
                key={rk}
                type="button"
                onClick={() => onToggleRisk(rk)}
                className={cn(
                  "inline-flex items-center gap-1.5 rounded-lg border px-2 py-1 text-[11px] font-medium transition-colors cursor-pointer",
                  active
                    ? "border-border-strong bg-surface-subtle text-foreground"
                    : "border-border-subtle bg-surface text-muted-foreground hover:border-border hover:text-foreground",
                )}
              >
                <span className={cn("size-1.5 rounded-full", rc.dot)} />
                {rc.short}
              </button>
            );
          })}
        </div>
        <button
          type="button"
          onClick={onToggleDiscrepancyOnly}
          className={cn(
            "flex w-full items-center justify-between rounded-lg border px-2.5 py-1.5 text-[11.5px] font-medium transition-colors cursor-pointer",
            discrepancyOnly
              ? "border-danger-border bg-danger-bg/60 text-danger-fg"
              : "border-border-subtle bg-surface text-foreground-secondary hover:border-border hover:bg-surface-subtle/60",
          )}
        >
          <span className="inline-flex items-center gap-1.5">
            <span className="font-mono font-bold text-danger-fg">≠</span>
            <span>{t("stream.filterDiscrepancyOnly")}</span>
          </span>
          <span className="font-mono text-[10px]">
            {discrepancyOnly ? t("stream.toggleOn") : t("stream.toggleOff")}
          </span>
        </button>
      </div>
    </>
  );
}

function StreamFilterPopover({
  filterOpen,
  onFilterOpenChange,
  activeFilterCount,
  hasActiveFilters,
  originFilter,
  onOriginFilterChange,
  levels,
  risks,
  discrepancyOnly,
  onToggleLevel,
  onToggleRisk,
  onToggleDiscrepancyOnly,
  onResetAllFilters,
}: {
  filterOpen: boolean;
  onFilterOpenChange: (open: boolean) => void;
  activeFilterCount: number;
  hasActiveFilters: boolean;
  originFilter: StreamOriginFilter;
  onOriginFilterChange: (next: StreamOriginFilter) => void;
  levels: DecisionLevel[];
  risks: RiskLevel[];
  discrepancyOnly: boolean;
  onToggleLevel: (lvl: DecisionLevel) => void;
  onToggleRisk: (rk: RiskLevel) => void;
  onToggleDiscrepancyOnly: () => void;
  onResetAllFilters: () => void;
}) {
  const t = useT();
  return (
    <Popover.Root open={filterOpen} onOpenChange={onFilterOpenChange}>
      <Popover.Trigger
        type="button"
        data-stream-filter-trigger="true"
        aria-label={t("stream.filtersAriaLabel")}
        onMouseDown={(e) => e.stopPropagation()}
        className={cn(
          "inline-flex h-7 items-center gap-1.5 rounded-lg border px-2 text-[11.5px] font-medium transition-colors cursor-pointer select-none",
          activeFilterCount > 0 || filterOpen
            ? "border-border-strong bg-surface-subtle text-foreground"
            : "border-transparent text-muted-foreground hover:border-border-subtle hover:bg-surface-subtle/60 hover:text-foreground",
        )}
      >
        <SlidersHorizontal className="size-3.5" />
        <span>{t("stream.filterBtn")}</span>
        {activeFilterCount > 0 && (
          <span className="inline-flex h-4 min-w-4 items-center justify-center rounded-full bg-foreground px-1 font-mono text-[9.5px] font-semibold text-surface">
            {activeFilterCount}
          </span>
        )}
      </Popover.Trigger>

      <Popover.Portal>
        <Popover.Positioner sideOffset={6} align="end" className="z-50 outline-none">
          <Popover.Popup
            data-stream-filter-popover="true"
            className={cn(
              "w-[276px] origin-[var(--transform-origin)] rounded-xl border border-border bg-surface p-3 text-foreground shadow-xl outline-none space-y-3",
              "dark:shadow-[0_16px_40px_-8px_oklch(0_0_0/65%),inset_0_1px_0_oklch(1_0_0/6%)]",
              "transition-[opacity,scale,transform] duration-150 ease-[cubic-bezier(0.22,1,0.36,1)]",
              "data-[starting-style]:opacity-0 data-[starting-style]:scale-[0.96]",
              "data-[ending-style]:opacity-0 data-[ending-style]:scale-[0.97]",
            )}
          >
            <div className="space-y-1.5">
              <div className="flex items-center justify-between">
                <span className="text-[10.5px] font-semibold uppercase tracking-wider text-muted-foreground">
                  {t("stream.filterSourceHeading")}
                </span>
                {hasActiveFilters && (
                  <button
                    type="button"
                    onClick={onResetAllFilters}
                    className="text-[11px] font-medium text-muted-foreground hover:text-foreground transition-colors cursor-pointer"
                  >
                    {t("stream.filterReset")}
                  </button>
                )}
              </div>
              <div className="grid grid-cols-3 gap-1 rounded-lg border border-border-subtle bg-surface-subtle/60 p-0.5">
                {ORIGIN_OPTIONS.map((opt) => {
                  const active = originFilter === opt.id;
                  return (
                    <button
                      key={opt.id}
                      type="button"
                      onClick={() => onOriginFilterChange(opt.id)}
                      className={cn(
                        "rounded-md px-2 py-1 text-[11px] font-medium transition-colors cursor-pointer",
                        active
                          ? "bg-surface text-foreground shadow-[0_1px_2px_oklch(0_0_0/8%)]"
                          : "text-muted-foreground hover:text-foreground",
                      )}
                    >
                      {t(opt.labelKey)}
                    </button>
                  );
                })}
              </div>
            </div>

            <FilterLevelRiskFields
              levels={levels}
              risks={risks}
              discrepancyOnly={discrepancyOnly}
              onToggleLevel={onToggleLevel}
              onToggleRisk={onToggleRisk}
              onToggleDiscrepancyOnly={onToggleDiscrepancyOnly}
            />
          </Popover.Popup>
        </Popover.Positioner>
      </Popover.Portal>
    </Popover.Root>
  );
}

interface StreamHeaderBarProps {
  internalPendingTotal: number;
  pendingOnly: boolean;
  filterOpen: boolean;
  onFilterOpenChange: (open: boolean) => void;
  activeFilterCount: number;
  hasActiveFilters: boolean;
  originFilter: StreamOriginFilter;
  onOriginFilterChange: (next: StreamOriginFilter) => void;
  levels: DecisionLevel[];
  risks: RiskLevel[];
  discrepancyOnly: boolean;
  canClose: boolean;
  onScopeChange: (s: StreamScope) => void;
  onToggleLevel: (lvl: DecisionLevel) => void;
  onToggleRisk: (rk: RiskLevel) => void;
  onToggleDiscrepancyOnly: () => void;
  onResetAllFilters: () => void;
  onFoldSheet?: () => void;
  onCloseSheet: () => void;
}

export function StreamHeaderBar({
  internalPendingTotal, pendingOnly, filterOpen, onFilterOpenChange, activeFilterCount,
  hasActiveFilters, originFilter, onOriginFilterChange, levels, risks, discrepancyOnly,
  canClose, onScopeChange, onToggleLevel, onToggleRisk, onToggleDiscrepancyOnly,
  onResetAllFilters, onFoldSheet, onCloseSheet,
}: StreamHeaderBarProps) {
  const t = useT();
  return (
    <header className="shrink-0 flex h-[48px] items-center justify-between gap-2 border-b border-border-subtle px-4">
      <div className="flex items-center gap-2 min-w-0">
        <Layers className="size-4 text-muted-foreground shrink-0" />
        <span className="text-[14px] font-semibold text-foreground">{t("nav.stream")}</span>
        {internalPendingTotal > 0 && (
          <Tooltip content={pendingOnly ? t("stream.showAllTooltip") : t("stream.onlyPendingTooltip")}>
            <button
              type="button"
              onClick={() => onScopeChange(pendingOnly ? "active" : "pending")}
              className={cn(
                "inline-flex h-5 min-w-5 items-center justify-center rounded-full px-1.5 font-mono text-[10.5px] font-medium transition-colors cursor-pointer",
                pendingOnly
                  ? "bg-warning-fg text-canvas"
                  : "bg-warning-bg text-warning-fg hover:bg-warning-border/40",
              )}
            >
              {internalPendingTotal}
            </button>
          </Tooltip>
        )}
      </div>

      <div className="flex items-center gap-1 shrink-0">
        <StreamFilterPopover
          filterOpen={filterOpen}
          onFilterOpenChange={onFilterOpenChange}
          activeFilterCount={activeFilterCount}
          hasActiveFilters={hasActiveFilters}
          originFilter={originFilter}
          onOriginFilterChange={onOriginFilterChange}
          levels={levels}
          risks={risks}
          discrepancyOnly={discrepancyOnly}
          onToggleLevel={onToggleLevel}
          onToggleRisk={onToggleRisk}
          onToggleDiscrepancyOnly={onToggleDiscrepancyOnly}
          onResetAllFilters={onResetAllFilters}
        />

        {onFoldSheet && (
          <Tooltip content={t("common.foldSheetTooltip")}>
            <Button
              variant="ghost"
              size="icon-sm"
              data-fold-trigger="true"
              aria-label={t("stream.foldStreamAria")}
              onMouseDown={(e) => e.stopPropagation()}
              onClick={(e) => {
                e.stopPropagation();
                onFoldSheet();
              }}
            >
              <PanelLeftClose className="size-3.5" />
            </Button>
          </Tooltip>
        )}

        {canClose && (
          <Tooltip content={t("stream.hideStreamTooltip")}>
            <Button
              variant="ghost"
              size="icon-sm"
              data-sheet-close="true"
              aria-label={t("stream.hideStreamAria")}
              onMouseDown={(e) => e.stopPropagation()}
              onClick={(e) => {
                e.stopPropagation();
                onCloseSheet();
              }}
            >
              <X className="size-3.5" />
            </Button>
          </Tooltip>
        )}
      </div>
    </header>
  );
}

interface StreamSearchBarProps {
  searchInputRef?: React.RefObject<HTMLInputElement | null>;
  query: string;
  onQueryChange: (q: string) => void;
  hasActiveFilters: boolean;
  pendingOnly: boolean;
  originFilter: StreamOriginFilter;
  levels: DecisionLevel[];
  risks: RiskLevel[];
  discrepancyOnly: boolean;
  onScopeChange: (s: StreamScope) => void;
  onOriginFilterChange: (next: StreamOriginFilter) => void;
  onLevelsChange: (next: DecisionLevel[]) => void;
  onRisksChange: (next: RiskLevel[]) => void;
  onClearDiscrepancy: () => void;
}

export function StreamSearchBar({
  searchInputRef, query, onQueryChange, hasActiveFilters, pendingOnly, originFilter,
  levels, risks, discrepancyOnly, onScopeChange, onOriginFilterChange, onLevelsChange,
  onRisksChange, onClearDiscrepancy,
}: StreamSearchBarProps) {
  const t = useT();
  return (
    <div className="shrink-0 space-y-2 border-b border-border-subtle px-3.5 py-2.5">
      <div className="relative flex items-center">
        <Search className="pointer-events-none absolute left-2.5 size-3.5 text-muted-foreground" />
        <input
          ref={searchInputRef}
          value={query}
          onChange={(e) => onQueryChange(e.target.value)}
          placeholder={t("stream.searchThreadsPlaceholder")}
          className="h-8 w-full rounded-xl border border-border-subtle bg-surface-subtle/55 pl-8 pr-7 text-[12px] text-foreground placeholder:text-muted-foreground focus:border-border-strong focus:bg-surface focus:outline-none transition-colors"
        />
        {query && (
          <button
            type="button"
            onClick={() => onQueryChange("")}
            className="absolute right-2 text-muted-foreground hover:text-foreground cursor-pointer"
            aria-label={t("stream.clearSearchAria")}
          >
            <X className="size-3" />
          </button>
        )}
      </div>

      {hasActiveFilters && (
        <div className="flex flex-wrap items-center gap-1">
          {pendingOnly && (
            <button
              type="button"
              onClick={() => onScopeChange("active")}
              className="inline-flex items-center gap-1 rounded-full border border-warning-border bg-warning-bg px-2 py-0.5 text-[10.5px] font-medium text-warning-fg cursor-pointer"
            >
              {t("stream.chipPendingOnly")}
              <X className="size-2.5" />
            </button>
          )}
          {originFilter !== "all" && (
            <button
              type="button"
              onClick={() => onOriginFilterChange("all")}
              className="inline-flex items-center gap-1 rounded-full border border-border bg-surface-subtle px-2 py-0.5 text-[10.5px] font-medium text-foreground cursor-pointer"
            >
              {originFilter === "internal"
                ? t("stream.filterOriginInternal")
                : t("stream.filterOriginExternal")}
              <X className="size-2.5" />
            </button>
          )}
          {levels.map((lvl) => (
            <button
              key={lvl}
              type="button"
              title={LEVEL_TOOLTIP[lvl]}
              onClick={() => onLevelsChange(levels.filter((x) => x !== lvl))}
              className={cn(
                "inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[10.5px] font-medium cursor-pointer",
                LEVEL_COLOR[lvl].pill,
              )}
            >
              {LEVEL_COLOR[lvl].gateCode}
              <X className="size-2.5" />
            </button>
          ))}
          {risks.map((rk) => (
            <button
              key={rk}
              type="button"
              onClick={() => onRisksChange(risks.filter((x) => x !== rk))}
              className="inline-flex items-center gap-1 rounded-full border border-border bg-surface-subtle px-2 py-0.5 text-[10.5px] font-medium text-foreground cursor-pointer"
            >
              <span className={cn("size-1.5 rounded-full", RISK_COLOR[rk].dot)} />
              {RISK_COLOR[rk].short}
              <X className="size-2.5" />
            </button>
          ))}
          {discrepancyOnly && (
            <button
              type="button"
              onClick={onClearDiscrepancy}
              className="inline-flex items-center gap-1 rounded-full border border-danger-border bg-danger-bg/60 px-2 py-0.5 text-[10.5px] font-medium text-danger-fg cursor-pointer"
            >
              {t("stream.chipDiscrepancies")}
              <X className="size-2.5" />
            </button>
          )}
        </div>
      )}
    </div>
  );
}
