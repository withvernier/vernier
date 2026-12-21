import {
  ChevronsDownUp,
  ChevronsUpDown,
  Columns2,
  FileCode2,
  FileText,
  Rows2,
  ShieldCheck,
  WrapText,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import { Tabs, TabsList, TabsTab } from "@/components/ui/tabs";
import { Tooltip } from "@/components/ui/tooltip";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import type { EntityDiffTarget } from "./stream-diff-pane";

export type DiffSubTab = "files" | "scenarios" | "openspec";

function DiffTargetSwitcher({
  diffTargets,
  activeTarget,
  onSelectTarget,
}: {
  diffTargets: EntityDiffTarget[];
  activeTarget: EntityDiffTarget | null;
  onSelectTarget: (targetId: string) => void;
}) {
  return (
    <SegmentedTrack
      data-diff-target-switcher="true"
      role="tablist"
      aria-label="Выбор части или коммита диффа"
      className="shrink-0"
    >
      {diffTargets.map((target) => {
        const isSelected = activeTarget?.id === target.id;
        const rangeLabel = target.base
          ? `${target.base.slice(0, 7)}..${target.head.slice(0, 7)}`
          : target.head.slice(0, 7);
        const tip = [target.label, rangeLabel, target.at].filter(Boolean).join(" · ");
        return (
          <Tooltip key={target.id} content={tip}>
            <SegmentedItem
              active={isSelected}
              role="tab"
              aria-selected={isSelected}
              data-diff-target-pill={target.partKey ?? target.id}
              onClick={() => onSelectTarget(target.id)}
            >
              {target.decision === "approve" && (
                <span className="size-1.5 rounded-full bg-success-fg shrink-0" aria-hidden="true" />
              )}
              {target.decision === "return" && (
                <span className="size-1.5 rounded-full bg-warning-fg shrink-0" aria-hidden="true" />
              )}
              {target.kind === "merge" && (
                <span className="size-1.5 rounded-full bg-l4-bar shrink-0" aria-hidden="true" />
              )}
              <span>{target.label}</span>
            </SegmentedItem>
          </Tooltip>
        );
      })}
    </SegmentedTrack>
  );
}

function DiffViewControls({
  allCollapsed,
  viewMode,
  wrapLines,
  onToggleCollapseAll,
  onViewModeChange,
  onToggleWrap,
}: {
  allCollapsed: boolean;
  viewMode: "unified" | "split";
  wrapLines: boolean;
  onToggleCollapseAll: () => void;
  onViewModeChange: (mode: "unified" | "split") => void;
  onToggleWrap: () => void;
}) {
  const tr = useT();
  const unifiedLabel = tr("sheet.diffUnified");
  const splitLabel = tr("sheet.diffSplit");
  return (
    <div className="ml-auto flex items-center gap-0.5 shrink-0">
      <Tooltip content={allCollapsed ? "Развернуть все файлы" : "Свернуть все файлы"}>
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label={allCollapsed ? "Развернуть все файлы" : "Свернуть все файлы"}
          onClick={onToggleCollapseAll}
        >
          {allCollapsed ? (
            <ChevronsUpDown className="size-3.5" />
          ) : (
            <ChevronsDownUp className="size-3.5" />
          )}
        </Button>
      </Tooltip>
      <div role="group" aria-label="Режим отображения диффа" className="inline-flex items-center gap-1">
        <Tooltip content={unifiedLabel}>
          <button
            type="button"
            aria-label={unifiedLabel}
            aria-pressed={viewMode === "unified"}
            onClick={() => onViewModeChange("unified")}
            className={cn(
              "inline-flex h-6 items-center gap-1 rounded-full border px-2 text-[11px] font-medium transition-colors cursor-pointer whitespace-nowrap",
              viewMode === "unified"
                ? "border-border-strong bg-surface text-foreground shadow-[0_1px_2px_oklch(0_0_0/5%)]"
                : "border-transparent bg-surface-subtle/60 text-muted-foreground hover:border-border-subtle hover:text-foreground",
            )}
          >
            <Rows2 className="size-3" />
            <span className="hidden @[640px]/difftoolbar:inline">{unifiedLabel}</span>
          </button>
        </Tooltip>
        <Tooltip content={splitLabel}>
          <button
            type="button"
            aria-label={splitLabel}
            aria-pressed={viewMode === "split"}
            onClick={() => onViewModeChange("split")}
            className={cn(
              "inline-flex h-6 items-center gap-1 rounded-full border px-2 text-[11px] font-medium transition-colors cursor-pointer whitespace-nowrap",
              viewMode === "split"
                ? "border-border-strong bg-surface text-foreground shadow-[0_1px_2px_oklch(0_0_0/5%)]"
                : "border-transparent bg-surface-subtle/60 text-muted-foreground hover:border-border-subtle hover:text-foreground",
            )}
          >
            <Columns2 className="size-3" />
            <span className="hidden @[640px]/difftoolbar:inline">{splitLabel}</span>
          </button>
        </Tooltip>
      </div>
      <Tooltip content={wrapLines ? "Без переноса" : "Перенос строк"}>
        <Button
          variant={wrapLines ? "secondary" : "ghost"}
          size="icon-sm"
          aria-label={wrapLines ? "Без переноса" : "Перенос строк"}
          onClick={onToggleWrap}
        >
          <WrapText className="size-3.5" />
        </Button>
      </Tooltip>
    </div>
  );
}

interface StreamDiffToolbarProps {
  subTab: DiffSubTab;
  onSubTabChange: (tab: DiffSubTab) => void;
  hasMultipleSubTabs: boolean;
  diffFilesCount: number;
  scenariosPassedCount: number;
  scenariosTotalCount: number;
  openspecFilesCount: number;
  diffTargets: EntityDiffTarget[];
  activeTarget: EntityDiffTarget | null;
  onSelectTarget: (targetId: string) => void;
  totalAdd: number;
  totalDel: number;
  planCheckChanged?: number;
  planCheckOutside?: string[] | null;
  planOutsideCount: number;
  hasPlanCheck: boolean;
  hideSummary?: boolean;
  allCollapsed: boolean;
  viewMode: "unified" | "split";
  wrapLines: boolean;
  onToggleCollapseAll: () => void;
  onViewModeChange: (mode: "unified" | "split") => void;
  onToggleWrap: () => void;
}

export function StreamDiffToolbar({
  subTab,
  onSubTabChange,
  hasMultipleSubTabs,
  diffFilesCount,
  scenariosPassedCount,
  scenariosTotalCount,
  openspecFilesCount,
  diffTargets,
  activeTarget,
  onSelectTarget,
  totalAdd,
  totalDel,
  planCheckChanged,
  planCheckOutside,
  planOutsideCount,
  hasPlanCheck,
  hideSummary = false,
  allCollapsed,
  viewMode,
  wrapLines,
  onToggleCollapseAll,
  onViewModeChange,
  onToggleWrap,
}: StreamDiffToolbarProps) {
  return (
    <div className="@container/difftoolbar shrink-0 flex flex-wrap items-center gap-x-2 gap-y-1.5 border-b border-border-subtle bg-surface/90 px-3 sm:px-4 py-1.5">
      {hasMultipleSubTabs && (
        <Tabs value={subTab} onValueChange={(v) => onSubTabChange(v as DiffSubTab)}>
          <TabsList>
            <TabsTab value="files" className="px-2 py-0.5 text-[11.5px]">
              <FileCode2 className="size-3" />
              Файлы ({diffFilesCount})
            </TabsTab>
            {scenariosTotalCount > 0 && (
              <TabsTab value="scenarios" className="px-2 py-0.5 text-[11.5px]">
                <ShieldCheck className="size-3" />
                Сценарии ({scenariosPassedCount}/{scenariosTotalCount})
              </TabsTab>
            )}
            {openspecFilesCount > 0 && (
              <TabsTab value="openspec" className="px-2 py-0.5 text-[11.5px]">
                <FileText className="size-3" />
                OpenSpec ({openspecFilesCount})
              </TabsTab>
            )}
          </TabsList>
        </Tabs>
      )}

      {diffTargets.length >= 2 && subTab === "files" && (
        <DiffTargetSwitcher
          diffTargets={diffTargets}
          activeTarget={activeTarget}
          onSelectTarget={onSelectTarget}
        />
      )}

      {!hideSummary && diffFilesCount > 0 && subTab === "files" && (
        <span className="inline-flex items-center gap-1 font-mono text-[11px] tabular-nums shrink-0">
          <span className="text-success-fg">+{totalAdd}</span>
          <span className="text-danger-fg">−{totalDel}</span>
        </span>
      )}

      {!hideSummary && hasPlanCheck && subTab === "files" && (
        <Tooltip
          content={
            planOutsideCount > 0
              ? `Файлы вне разрешённой области плана: ${(planCheckOutside ?? []).slice(0, 4).join(", ")}`
              : `Все изменённые файлы (${planCheckChanged ?? diffFilesCount}) в границах плана`
          }
        >
          <span
            data-plan-check-badge={planOutsideCount > 0 ? "drift" : "ok"}
            className={cn(
              "inline-flex shrink-0 items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] font-medium",
              planOutsideCount > 0
                ? "border-danger-border/80 bg-danger-bg/65 text-danger-fg"
                : "border-success-border/70 bg-success-bg/45 text-success-fg",
            )}
          >
            {planOutsideCount > 0 ? `≠ Вне плана (${planOutsideCount})` : "✓ В плане"}
          </span>
        </Tooltip>
      )}

      {subTab === "files" && diffFilesCount > 0 && (
        <DiffViewControls
          allCollapsed={allCollapsed}
          viewMode={viewMode}
          wrapLines={wrapLines}
          onToggleCollapseAll={onToggleCollapseAll}
          onViewModeChange={onViewModeChange}
          onToggleWrap={onToggleWrap}
        />
      )}
    </div>
  );
}
