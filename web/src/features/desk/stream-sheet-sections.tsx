import * as React from "react";
import { AnimatePresence, motion } from "motion/react";
import { AlertTriangle, Archive, ChevronRight, RefreshCw } from "lucide-react";
import { Button } from "@/components/ui/button";
import { VirtualList } from "@/components/ui/virtual-list";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import type { StreamRowVariant } from "./stream-entity-row";
import type { StreamGroups } from "./stream-sheet-filters";

type RenderStreamRow = (item: StreamEntity, variant: StreamRowVariant) => React.ReactNode;

const STREAM_VIRTUAL_THRESHOLD = 30;
const STREAM_ROW_ESTIMATE_PX = 68;
const STREAM_VIRTUAL_OVERSCAN = 8;

function StreamSectionRows({
  items,
  variant,
  dividerClass,
  scrollRef,
  renderRow,
}: {
  items: StreamEntity[];
  variant: StreamRowVariant;
  dividerClass: string;
  scrollRef?: React.RefObject<HTMLElement | null>;
  renderRow: RenderStreamRow;
}) {
  const getKey = React.useCallback((item: StreamEntity) => item.id, []);
  const renderItem = React.useCallback(
    (item: StreamEntity) => renderRow(item, variant),
    [renderRow, variant],
  );

  return (
    <VirtualList
      items={items}
      estimateSize={STREAM_ROW_ESTIMATE_PX}
      threshold={STREAM_VIRTUAL_THRESHOLD}
      overscan={STREAM_VIRTUAL_OVERSCAN}
      measureDynamic
      scrollRef={scrollRef}
      getItemKey={getKey}
      itemClassName={cn("border-b last:border-b-0", dividerClass)}
      renderItem={renderItem}
    />
  );
}

function StreamQuietDayBanner({ targetBranch }: { targetBranch?: string }) {
  const t = useT();
  const branch = targetBranch?.trim();
  return (
    <div
      data-stream-quiet-day="true"
      className="flex items-center justify-between gap-2 rounded-xl border border-border-subtle bg-surface-subtle/45 px-3 py-2 text-[11.5px] text-muted-foreground"
    >
      <span className="inline-flex items-center gap-1.5">
        <span className="size-1.5 rounded-full bg-success-fg" />
        <span>{t("stream.quietDay")}</span>
      </span>
      {branch && (
        <span
          title={branch}
          className="max-w-[160px] truncate font-mono text-[10.5px] text-muted-foreground/75"
        >
          {branch}
        </span>
      )}
    </div>
  );
}

function StreamEmptyOrErrorState({
  loadError,
  totalEntities,
  pendingOnly,
  hasSearch,
  hasActiveFilters,
  activeFilterCount,
  targetBranch,
  onRefresh,
  onResetFiltersAndQuery,
}: {
  loadError: boolean;
  totalEntities: number;
  pendingOnly: boolean;
  hasSearch: boolean;
  hasActiveFilters: boolean;
  activeFilterCount: number;
  targetBranch?: string;
  onRefresh?: () => void;
  onResetFiltersAndQuery: () => void;
}) {
  const t = useT();
  if (loadError) {
    return (
      <div
        role="alert"
        data-stream-empty-state="error"
        className="rounded-2xl border border-danger-border/75 bg-danger-bg/35 py-9 px-4 text-center space-y-2.5"
      >
        <div className="inline-flex items-center gap-1.5 text-[12px] font-medium text-danger-fg">
          <AlertTriangle className="size-3.5 shrink-0" />
          <span>{t("stream.loadErrorTitle")}</span>
        </div>
        <p className="text-[11px] text-muted-foreground">
          {t("stream.loadErrorHint")}
        </p>
        {onRefresh && (
          <Button variant="outline" size="xs" onClick={onRefresh}>
            <RefreshCw className="size-3" />
            {t("common.retry")}
          </Button>
        )}
      </div>
    );
  }

  if (totalEntities === 0 && !hasSearch && !hasActiveFilters) {
    const branch = targetBranch?.trim();
    return (
      <div
        data-stream-empty-state="empty-project"
        className="rounded-2xl border border-dashed border-border py-10 px-4 text-center space-y-1.5"
      >
        <p className="text-[12px] text-muted-foreground">
          {branch
            ? t("stream.emptyBranch", { branch })
            : t("stream.emptyProject")}
        </p>
      </div>
    );
  }

  const allPendingResolved =
    pendingOnly && !hasSearch && activeFilterCount === 0 && totalEntities > 0;
  return (
    <div
      data-stream-empty-state="filtered-empty"
      className="rounded-2xl border border-dashed border-border py-10 px-4 text-center space-y-2.5"
    >
      <p className="text-[12px] text-muted-foreground">
        {allPendingResolved
          ? t("stream.allDecided")
          : t("stream.noMatches")}
      </p>
      <Button variant="outline" size="xs" onClick={onResetFiltersAndQuery}>
        {t("stream.resetFilters")}
      </Button>
    </div>
  );
}

export function StreamWaitingSection({
  items,
  headerBatchAction,
  subbarBatchControls,
  scrollRef,
  renderRow,
  onOpenEntity,
}: {
  items: StreamEntity[];
  headerBatchAction?: React.ReactNode;
  subbarBatchControls?: React.ReactNode;
  scrollRef?: React.RefObject<HTMLElement | null>;
  renderRow: RenderStreamRow;
  onOpenEntity: (code: string) => void;
}) {
  const t = useT();
  if (items.length === 0) return null;
  const waitingLabel = t("stream.sectionWaiting");
  return (
    <section
      aria-label={waitingLabel}
      className="overflow-hidden rounded-2xl border border-warning-border/75 bg-surface shadow-[0_2px_10px_-6px_oklch(0_0_0/10%)]"
    >
      <div className="flex items-center justify-between gap-2 border-b border-warning-border/45 bg-warning-bg/35 px-3.5 py-2">
        <div className="flex min-w-0 items-center gap-1.5">
          <span className="size-1.5 shrink-0 rounded-full bg-warning-fg" />
          <span className="truncate text-[11px] font-semibold tracking-tight text-warning-fg">
            {waitingLabel}
          </span>
          <span className="font-mono text-[10.5px] font-medium text-warning-fg/80 tabular-nums">
            {items.length}
          </span>
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          {headerBatchAction}
          <button
            type="button"
            data-stream-triage-btn="true"
            onClick={() => onOpenEntity(items[0].code)}
            className="h-[22px] rounded-md border border-warning-border/75 bg-surface/85 px-1.5 py-0 text-[10px] font-medium text-warning-fg transition-colors hover:bg-surface cursor-pointer whitespace-nowrap"
          >
            {t("stream.triageBtn")}
          </button>
        </div>
      </div>
      {subbarBatchControls}
      <StreamSectionRows
        items={items}
        variant="waiting"
        dividerClass="border-border-subtle/75"
        scrollRef={scrollRef}
        renderRow={renderRow}
      />
    </section>
  );
}

function StreamInWorkSection({
  items,
  scrollRef,
  renderRow,
}: {
  items: StreamEntity[];
  scrollRef?: React.RefObject<HTMLElement | null>;
  renderRow: RenderStreamRow;
}) {
  const t = useT();
  if (items.length === 0) return null;
  const inWorkLabel = t("stream.sectionInWork");
  const liveWorkerCount = items.filter((item) => item.runs.length > 0).length;
  return (
    <section
      aria-label={inWorkLabel}
      className="overflow-hidden rounded-2xl border border-border/85 bg-surface shadow-[0_1px_3px_oklch(0_0_0/4%)]"
    >
      <div className="flex items-center justify-between border-b border-border-subtle/80 bg-surface-subtle/45 px-3.5 py-2">
        <div className="flex items-center gap-1.5">
          {liveWorkerCount > 0 && (
            <span className="relative flex size-1.5 shrink-0" aria-hidden="true">
              <span className="absolute inline-flex size-full animate-ping rounded-full bg-info-fg/70 opacity-75" />
              <span className="relative inline-flex size-1.5 rounded-full bg-info-fg" />
            </span>
          )}
          <span className="text-[11px] font-semibold tracking-tight text-muted-foreground">
            {inWorkLabel}
          </span>
          {liveWorkerCount > 0 && (
            <span className="rounded-md border border-info-border/70 bg-info-bg/50 px-1.5 py-0 font-mono text-[9.5px] font-medium text-info-fg tabular-nums">
              {t("stream.activeCount", { count: liveWorkerCount })}
            </span>
          )}
        </div>
        <span className="font-mono text-[10.5px] text-muted-foreground/80">
          {items.length}
        </span>
      </div>
      <StreamSectionRows
        items={items}
        variant="work"
        dividerClass="border-border-subtle/75"
        scrollRef={scrollRef}
        renderRow={renderRow}
      />
    </section>
  );
}

function StreamSimpleSection({
  label,
  items,
  variant,
  scrollRef,
  renderRow,
  sectionClass,
  headerClass,
  titleClass,
  countClass,
  dividerClass,
}: {
  label: string;
  items: StreamEntity[];
  variant: StreamRowVariant;
  scrollRef?: React.RefObject<HTMLElement | null>;
  renderRow: RenderStreamRow;
  sectionClass: string;
  headerClass: string;
  titleClass: string;
  countClass: string;
  dividerClass: string;
}) {
  if (items.length === 0) return null;
  return (
    <section aria-label={label} className={sectionClass}>
      <div className={headerClass}>
        <span className={titleClass}>{label}</span>
        <span className={countClass}>{items.length}</span>
      </div>
      <StreamSectionRows
        items={items}
        variant={variant}
        dividerClass={dividerClass}
        scrollRef={scrollRef}
        renderRow={renderRow}
      />
    </section>
  );
}

function StreamArchiveSection({
  restArchive,
  isArchiveExpanded,
  scrollRef,
  renderRow,
  onToggleArchive,
}: {
  restArchive: StreamEntity[];
  isArchiveExpanded: boolean;
  scrollRef?: React.RefObject<HTMLElement | null>;
  renderRow: RenderStreamRow;
  onToggleArchive: () => void;
}) {
  const t = useT();
  if (restArchive.length === 0) return null;
  const archiveLabel = t("stream.sectionArchive");
  return (
    <section
      aria-label={archiveLabel}
      className="overflow-hidden rounded-2xl border border-border-subtle bg-surface-subtle/35 transition-colors"
    >
      <button
        type="button"
        onClick={onToggleArchive}
        className="flex w-full items-center justify-between px-3.5 py-2.5 text-left hover:bg-surface-subtle/70 transition-colors cursor-pointer"
      >
        <span className="flex items-center gap-1.5 text-[11.5px] font-medium text-muted-foreground">
          <ChevronRight
            className={cn(
              "size-3.5 transition-transform duration-150",
              isArchiveExpanded && "rotate-90",
            )}
          />
          <Archive className="size-3 text-muted-foreground/75" />
          <span>{archiveLabel}</span>
        </span>
        <span className="font-mono text-[10.5px] text-muted-foreground/80">
          {restArchive.length}
        </span>
      </button>

      <AnimatePresence initial={false}>
        {isArchiveExpanded && (
          <motion.div
            key="archive-list"
            initial={{ height: 0, opacity: 0 }}
            animate={{ height: "auto", opacity: 1 }}
            exit={{ height: 0, opacity: 0 }}
            transition={{ duration: 0.18, ease: [0.22, 1, 0.36, 1] }}
            className="overflow-hidden border-t border-border-subtle/75 bg-surface/85"
          >
            <StreamSectionRows
              items={restArchive}
              variant="archive"
              dividerClass="border-border-subtle/60"
              scrollRef={scrollRef}
              renderRow={renderRow}
            />
          </motion.div>
        )}
      </AnimatePresence>
    </section>
  );
}

export interface StreamSectionsBodyProps {
  isQuietDay: boolean;
  loadError?: boolean;
  targetBranch?: string;
  totalEntities: number;
  waitingHeaderAction?: React.ReactNode;
  waitingSubbarControls?: React.ReactNode;
  batchControls?: React.ReactNode;
  groups: StreamGroups;
  isArchiveExpanded: boolean;
  totalMatched: number;
  pendingOnly: boolean;
  hasSearch: boolean;
  hasActiveFilters: boolean;
  activeFilterCount?: number;
  scrollRef?: React.RefObject<HTMLElement | null>;
  renderRow: RenderStreamRow;
  onOpenEntity: (code: string) => void;
  onToggleArchive: () => void;
  onResetFiltersAndQuery: () => void;
  onRefresh?: () => void;
}

export function StreamSectionsBody({
  isQuietDay,
  loadError = false,
  targetBranch,
  totalEntities,
  waitingHeaderAction,
  waitingSubbarControls,
  batchControls,
  groups,
  isArchiveExpanded,
  totalMatched,
  pendingOnly,
  hasSearch,
  hasActiveFilters,
  activeFilterCount = 0,
  scrollRef,
  renderRow,
  onOpenEntity,
  onToggleArchive,
  onResetFiltersAndQuery,
  onRefresh,
}: StreamSectionsBodyProps) {
  const t = useT();
  const recentLabel = targetBranch?.trim()
    ? t("stream.sectionRecentInBranch", { branch: targetBranch.trim() })
    : t("stream.sectionRecentCompleted");
  return (
    <>
      {isQuietDay && !loadError && (
        <StreamQuietDayBanner targetBranch={targetBranch} />
      )}
      {groups.waiting.length === 0 && batchControls && (
        <div className="overflow-hidden rounded-2xl border border-border-subtle/80 bg-surface">
          {batchControls}
        </div>
      )}
      <StreamWaitingSection
        items={groups.waiting}
        headerBatchAction={waitingHeaderAction}
        subbarBatchControls={waitingSubbarControls}
        scrollRef={scrollRef}
        renderRow={renderRow}
        onOpenEntity={onOpenEntity}
      />
      <StreamSimpleSection
        label={t("stream.sectionExternal")}
        items={groups.external}
        variant="external"
        scrollRef={scrollRef}
        renderRow={renderRow}
        sectionClass="overflow-hidden rounded-2xl border border-border/85 bg-surface shadow-[0_1px_3px_oklch(0_0_0/4%)]"
        headerClass="flex items-center justify-between border-b border-border-subtle/80 bg-surface-subtle/45 px-3.5 py-2"
        titleClass="text-[11px] font-semibold tracking-tight text-muted-foreground"
        countClass="font-mono text-[10.5px] text-muted-foreground/80"
        dividerClass="border-border-subtle/75"
      />
      <StreamInWorkSection
        items={groups.inWork}
        scrollRef={scrollRef}
        renderRow={renderRow}
      />
      <StreamSimpleSection
        label={t("stream.sectionMaintenance")}
        items={groups.maintenance}
        variant="maintenance"
        scrollRef={scrollRef}
        renderRow={renderRow}
        sectionClass="overflow-hidden rounded-2xl border border-border-subtle bg-surface/90"
        headerClass="flex items-center justify-between border-b border-border-subtle/70 bg-surface-subtle/35 px-3.5 py-1.5"
        titleClass="text-[10.5px] font-medium tracking-tight text-muted-foreground"
        countClass="font-mono text-[10px] text-muted-foreground/75"
        dividerClass="border-border-subtle/70"
      />
      <StreamSimpleSection
        label={recentLabel}
        items={groups.recentTail}
        variant="recent"
        scrollRef={scrollRef}
        renderRow={renderRow}
        sectionClass="overflow-hidden rounded-2xl border border-border-subtle bg-surface/75"
        headerClass="flex items-center justify-between border-b border-border-subtle/70 bg-surface-subtle/30 px-3.5 py-1.5"
        titleClass="text-[10.5px] font-medium tracking-tight text-muted-foreground"
        countClass="font-mono text-[10px] text-muted-foreground/75"
        dividerClass="border-border-subtle/60"
      />
      <StreamArchiveSection
        restArchive={groups.restArchive}
        isArchiveExpanded={isArchiveExpanded}
        scrollRef={scrollRef}
        renderRow={renderRow}
        onToggleArchive={onToggleArchive}
      />
      {(totalMatched === 0 || (loadError && totalEntities === 0)) && (
        <StreamEmptyOrErrorState
          loadError={loadError}
          totalEntities={totalEntities}
          pendingOnly={pendingOnly}
          hasSearch={hasSearch}
          hasActiveFilters={hasActiveFilters}
          activeFilterCount={activeFilterCount}
          targetBranch={targetBranch}
          onRefresh={onRefresh}
          onResetFiltersAndQuery={onResetFiltersAndQuery}
        />
      )}
    </>
  );
}
