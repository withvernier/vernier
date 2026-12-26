import * as React from "react";
import type {
  DecideBatchRequest,
  DecideBatchResponse,
  MergeBatchRequest,
  MergeBatchResponse,
  StateSnapshot,
} from "@/api/generated/model";
import type { RiskLevel } from "@/data/mock-desk-types";
import type { DeskSheet } from "@/features/desk/sliding-desk";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";
import { usePreserveSheetScroll } from "@/lib/use-sheet-scroll";
import type { DecisionLevel } from "@/lib/color-coding";
import type { StreamEntity } from "@/lib/stream-items";
import {
  countStreamBatchActions,
  StreamBatchApproveBar,
  StreamBatchControls,
  type StreamBatchState,
  useStreamBatchState,
} from "./stream-batch-panel";
import { derivePulseShiftMetrics, PulseShiftStrip } from "./pulse-shift-strip";
import { StreamEntityRow, type StreamRowVariant } from "./stream-entity-row";
import { StreamQuickLookModal } from "./stream-quick-look";
import {
  StreamSheetFilterBars,
  type StreamOriginFilter,
  type StreamScope,
  useStreamQuickLook,
  useStreamSheetFilters,
} from "./stream-sheet-filters";
import { StreamSectionsBody } from "./stream-sheet-sections";
import {
  lookupEntityActionability,
  useStreamActionability,
} from "./use-stream-actionability";

export type { StreamOriginFilter, StreamScope };

type BunImportMeta = ImportMeta & {
  require?: (specifier: string) => Record<string, unknown>;
};

const bunRequire =
  typeof window === "undefined"
    ? (import.meta as BunImportMeta).require
    : undefined;
const isBunSsr = typeof bunRequire === "function";

const LazyBatchMergeDialog = (
  typeof bunRequire === "function"
    ? bunRequire("./batch-merge-dialog").BatchMergeDialog
    : React.lazy(() =>
        import("./batch-merge-dialog").then((m) => ({
          default: m.BatchMergeDialog,
        })),
      )
) as typeof import("./batch-merge-dialog").BatchMergeDialog;

export interface DeskStreamRuntime {
  targetBranch?: string;
  loadError?: boolean;
  showBatchControls?: boolean;
  showExternalSignals?: boolean;
}

export const DeskStreamRuntimeContext =
  React.createContext<DeskStreamRuntime>({});

export interface StreamSheetProps {
  entities: StreamEntity[];
  sheets: DeskSheet[];
  focusedSheetId: string;
  activeTrailRoot?: string | null;
  savedTrailCounts?: Record<string, number>;
  remarkCounts?: Record<string, number>;
  scope: StreamScope;
  query: string;
  levels: DecisionLevel[];
  risks: RiskLevel[];
  canClose: boolean;
  isLive?: boolean;
  loadError?: boolean;
  targetBranch?: string;
  overlayOpen?: boolean;
  searchInputRef?: React.RefObject<HTMLInputElement | null>;
  onScopeChange: (s: StreamScope) => void;
  onQueryChange: (q: string) => void;
  onLevelsChange: (next: DecisionLevel[]) => void;
  onRisksChange: (next: RiskLevel[]) => void;
  onOpenEntity: (code: string) => void;
  onStackEntity: (code: string) => void;
  onFoldSheet?: () => void;
  onCloseSheet: () => void;
  onHoverSheetId?: (sheetId: string | null) => void;
  onRefresh?: () => void;
  onOpenToday?: () => void;
  onOpenChat?: () => void;
  showBatchControls?: boolean;
  showExternalSignals?: boolean;
  snapshotOverride?: StateSnapshot;
  submitMergeBatch?: (payload: MergeBatchRequest) => Promise<MergeBatchResponse>;
  submitDecisionsBatch?: (payload: DecideBatchRequest) => Promise<DecideBatchResponse>;
}

function resolveStreamBatchSlots({
  batchState,
  hasWaiting,
  onOpenMergeDialog,
}: {
  batchState: StreamBatchState;
  hasWaiting: boolean;
  onOpenMergeDialog: () => void;
}) {
  const actionCount = countStreamBatchActions(batchState);
  if (actionCount === 0) {
    return {
      waitingHeaderAction: null,
      waitingSubbarControls: null,
      fallbackBatchControls: null,
    };
  }
  if (!hasWaiting) {
    return {
      waitingHeaderAction: null,
      waitingSubbarControls: null,
      fallbackBatchControls: (
        <StreamBatchControls
          batchState={batchState}
          placement="subbar"
          onOpenMergeDialog={onOpenMergeDialog}
        />
      ),
    };
  }
  if (actionCount === 1) {
    return {
      waitingHeaderAction: (
        <StreamBatchControls
          batchState={batchState}
          placement="inline"
          onOpenMergeDialog={onOpenMergeDialog}
        />
      ),
      waitingSubbarControls: null,
      fallbackBatchControls: null,
    };
  }
  return {
    waitingHeaderAction: null,
    waitingSubbarControls: (
      <StreamBatchControls
        batchState={batchState}
        placement="subbar"
        onOpenMergeDialog={onOpenMergeDialog}
      />
    ),
    fallbackBatchControls: null,
  };
}

function useStreamSheetModel(props: StreamSheetProps) {
  const { entities, sheets, focusedSheetId, isLive = false, overlayOpen = false } = props;
  const runtime = React.useContext(DeskStreamRuntimeContext);
  const targetBranch = props.targetBranch ?? runtime.targetBranch;
  const loadError = props.loadError ?? runtime.loadError ?? false;
  const showBatchControls =
    props.showBatchControls ?? runtime.showBatchControls ?? true;
  const showExternalSignals =
    props.showExternalSignals ?? runtime.showExternalSignals ?? true;
  const [mergeDialogOpen, setMergeDialogOpen] = React.useState(false);
  const handleOpenMergeDialog = React.useCallback(() => setMergeDialogOpen(true), []);
  const streamScrollElRef = React.useRef<HTMLDivElement | null>(null);
  const streamListRef = useScrollFadeCallback<HTMLDivElement>("y", { fadeSize: 32 }, streamScrollElRef);
  usePreserveSheetScroll("stream:root", streamScrollElRef);
  const batchState = useStreamBatchState(isLive, entities, props.snapshotOverride);
  const actionability = useStreamActionability({ isLive });
  const { hoveredCodeRef, quickLookEntity, closeQuickLook } = useStreamQuickLook(entities, overlayOpen, props.onOpenEntity);
  const deferredQuery = React.useDeferredValue(props.query);
  const filters = useStreamSheetFilters({
    entities,
    actionabilityByKey: actionability.byKey,
    scope: props.scope,
    query: deferredQuery,
    levels: props.levels,
    risks: props.risks,
    loadError,
    onScopeChange: props.onScopeChange,
    onQueryChange: props.onQueryChange,
    onLevelsChange: props.onLevelsChange,
    onRisksChange: props.onRisksChange,
  });
  const handleRefresh = React.useMemo(() => {
    if (!props.onRefresh) return undefined;
    const onRefresh = props.onRefresh;
    return () => {
      onRefresh();
      if (isLive) void actionability.refetch();
    };
  }, [props.onRefresh, isLive, actionability.refetch]);
  const focusedSheet = React.useMemo(
    () => sheets.find((s) => s.id === focusedSheetId) ?? sheets[sheets.length - 1],
    [sheets, focusedSheetId],
  );
  const openSheetByCode = React.useMemo(() => {
    const map = new Map<string, { idx: number; id: string }>();
    for (let i = 0; i < sheets.length; i += 1) {
      const s = sheets[i];
      if (
        (s.kind === "entity" || s.kind === "diff" || s.kind === "spec") &&
        !map.has(s.code)
      ) {
        map.set(s.code, { idx: i, id: s.id });
      }
    }
    return map;
  }, [sheets]);
  const focusedCode =
    focusedSheet &&
    (focusedSheet.kind === "entity" ||
      focusedSheet.kind === "diff" ||
      focusedSheet.kind === "spec")
      ? focusedSheet.code
      : undefined;
  const batchSlots = showBatchControls
    ? resolveStreamBatchSlots({
        batchState,
        hasWaiting: filters.groups.waiting.length > 0,
        onOpenMergeDialog: handleOpenMergeDialog,
      })
    : {
        waitingHeaderAction: null,
        waitingSubbarControls: null,
        fallbackBatchControls: null,
      };
  const visibleGroups = React.useMemo(
    () =>
      showExternalSignals
        ? filters.groups
        : { ...filters.groups, external: [] },
    [showExternalSignals, filters.groups],
  );
  const pulseMetrics = React.useMemo(
    () =>
      derivePulseShiftMetrics({
        entities,
        waitingItems: filters.groups.waiting,
        inWorkItems: filters.groups.inWork,
        mergeBatchCount: showBatchControls
          ? (batchState.compatibleMergeBatch?.items.length ?? 0)
          : 0,
        activeCollisionsByCode: filters.activeCollisionsByCode,
      }),
    [
      entities,
      filters.groups.waiting,
      filters.groups.inWork,
      showBatchControls,
      batchState.compatibleMergeBatch?.items.length,
      filters.activeCollisionsByCode,
    ],
  );
  return {
    isLive, targetBranch, loadError, showBatchControls, showExternalSignals,
    mergeDialogOpen, setMergeDialogOpen,
    streamScrollElRef, streamListRef, batchState, hoveredCodeRef, quickLookEntity,
    closeQuickLook, deferredQuery, filters, visibleGroups, handleRefresh, openSheetByCode,
    focusedCode, batchSlots, pulseMetrics,
    actionabilityByKey: actionability.byKey,
    actionabilityRev: actionability.rev,
  };
}

type StreamSheetModel = ReturnType<typeof useStreamSheetModel>;

function useStreamRowRenderer(props: StreamSheetProps, m: StreamSheetModel) {
  const { activeTrailRoot, savedTrailCounts, remarkCounts } = props;
  const { onOpenEntity, onStackEntity, onHoverSheetId } = props;
  const { selectionActive, greenByTaskCode, selectedIds, toggleGreenRequests } = m.batchState;

  return React.useCallback(
    (item: StreamEntity, variant: StreamRowVariant) => {
      const openInfo = m.openSheetByCode.get(item.code);
      const isActiveVariant = variant !== "archive" && variant !== "recent";
      const greenBatchEntries =
        m.showBatchControls && variant === "waiting" && selectionActive
          ? greenByTaskCode.get(item.code)
          : undefined;
      const groupProgress =
        item.kind === "group" && item.taskItem
          ? (m.filters.groupProgressByParentId.get(item.taskItem.id) ?? null)
          : undefined;
      return (
        <StreamEntityRow
          key={item.code}
          item={item}
          variant={variant}
          actionability={lookupEntityActionability(item, m.actionabilityByKey)}
          actionabilityRev={m.actionabilityRev}
          groupProgress={groupProgress}
          openSheetIdx={openInfo?.idx ?? -1}
          openSheetId={openInfo?.id}
          isFocused={m.focusedCode === item.code}
          savedTrailCount={
            activeTrailRoot !== item.code
              ? (savedTrailCounts?.[item.code] ?? 0)
              : 0
          }
          draftRemarks={remarkCounts?.[item.code] ?? 0}
          itemCollisions={
            isActiveVariant
              ? m.filters.activeCollisionsByCode.get(item.code)
              : undefined
          }
          greenBatchEntries={greenBatchEntries}
          batchSelectedIds={greenBatchEntries?.length ? selectedIds : undefined}
          onToggleGreenRequests={toggleGreenRequests}
          query={m.deferredQuery}
          hoveredCodeRef={m.hoveredCodeRef}
          onOpenEntity={onOpenEntity}
          onStackEntity={onStackEntity}
          onHoverSheetId={onHoverSheetId}
        />
      );
    },
    [
      m.openSheetByCode, m.focusedCode, activeTrailRoot, savedTrailCounts, remarkCounts,
      m.actionabilityByKey, m.actionabilityRev,
      m.filters.groupProgressByParentId, m.filters.activeCollisionsByCode,
      m.showBatchControls, selectionActive, greenByTaskCode, selectedIds, toggleGreenRequests,
      m.deferredQuery, m.hoveredCodeRef, onOpenEntity, onStackEntity, onHoverSheetId,
    ],
  );
}

/**
 * Reality-grounded StreamSheet with waiting queue, external signals,
 * active agent work, warm recent tail, and collapsed archive.
 */
export const StreamSheet = React.memo(function StreamSheet(props: StreamSheetProps) {
  const m = useStreamSheetModel(props);
  const renderRow = useStreamRowRenderer(props, m);

  return (
    <div
      data-stream-batch-controls={m.showBatchControls ? "visible" : "hidden"}
      className="flex h-full min-h-0 flex-col overflow-hidden"
    >
      <StreamSheetFilterBars
        filters={m.filters}
        query={props.query}
        levels={props.levels}
        risks={props.risks}
        canClose={props.canClose}
        searchInputRef={props.searchInputRef}
        onScopeChange={props.onScopeChange}
        onQueryChange={props.onQueryChange}
        onLevelsChange={props.onLevelsChange}
        onRisksChange={props.onRisksChange}
        onFoldSheet={props.onFoldSheet}
        onCloseSheet={props.onCloseSheet}
      />

      {!m.loadError && (props.entities.length > 0 || Boolean(props.onOpenToday) || Boolean(props.onOpenChat)) && (
        <PulseShiftStrip
          activeRunsCount={m.pulseMetrics.activeRunsCount}
          waitingCount={m.pulseMetrics.waitingCount}
          mergeReadyCount={m.pulseMetrics.mergeReadyCount}
          collisionCount={m.pulseMetrics.collisionCount}
          firstActiveCode={m.pulseMetrics.firstActiveCode}
          onOpenChat={props.onOpenChat}
          onOpenToday={props.onOpenToday}
          onOpenEntity={props.onOpenEntity}
        />
      )}

      <div ref={m.streamListRef} data-stream-scroll="true" className="min-h-0 flex-1 overflow-y-auto px-3 py-3 pb-8 space-y-3">
        <StreamSectionsBody
          isQuietDay={m.filters.isQuietDay}
          isLive={m.isLive && m.showExternalSignals}
          loadError={m.loadError}
          targetBranch={m.targetBranch}
          totalEntities={props.entities.length}
          waitingHeaderAction={m.batchSlots.waitingHeaderAction}
          waitingSubbarControls={m.batchSlots.waitingSubbarControls}
          batchControls={m.batchSlots.fallbackBatchControls}
          groups={m.visibleGroups}
          isArchiveExpanded={m.filters.isArchiveExpanded}
          totalMatched={m.filters.totalMatched}
          pendingOnly={m.filters.pendingOnly}
          hasSearch={m.filters.hasSearch}
          hasActiveFilters={m.filters.hasActiveFilters}
          activeFilterCount={m.filters.activeFilterCount}
          scrollRef={m.streamScrollElRef}
          renderRow={renderRow}
          onOpenEntity={props.onOpenEntity}
          onToggleArchive={m.filters.toggleArchive}
          onResetFiltersAndQuery={m.filters.resetFiltersAndQuery}
          onRefresh={m.handleRefresh}
        />
      </div>

      {m.showBatchControls && (
        <StreamBatchApproveBar
          batchState={m.batchState}
          onRefresh={m.handleRefresh}
          submitDecisionsBatch={props.submitDecisionsBatch}
        />
      )}
      {m.showBatchControls && (m.mergeDialogOpen || isBunSsr) && (
        <React.Suspense fallback={null}>
          <LazyBatchMergeDialog
            open={m.mergeDialogOpen}
            onOpenChange={m.setMergeDialogOpen}
            batch={m.batchState.compatibleMergeBatch}
            rev={m.batchState.rev}
            onRefresh={m.handleRefresh}
            submitMergeBatch={props.submitMergeBatch}
          />
        </React.Suspense>
      )}
      <StreamQuickLookModal
        entity={m.quickLookEntity}
        onClose={m.closeQuickLook}
        onOpenEntity={props.onOpenEntity}
        onStackEntity={props.onStackEntity}
      />
    </div>
  );
});
