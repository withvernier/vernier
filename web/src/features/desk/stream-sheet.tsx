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
import { useStreamActionability } from "./use-stream-actionability";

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
  const batchSlots = resolveStreamBatchSlots({
    batchState,
    hasWaiting: filters.groups.waiting.length > 0,
    onOpenMergeDialog: handleOpenMergeDialog,
  });
  return {
    isLive, targetBranch, loadError, mergeDialogOpen, setMergeDialogOpen,
    streamScrollElRef, streamListRef, batchState, hoveredCodeRef, quickLookEntity,
    closeQuickLook, deferredQuery, filters, handleRefresh, focusedSheet, batchSlots,
  };
}

/**
 * Reality-grounded StreamSheet with waiting queue, external signals,
 * active agent work, warm recent tail, and collapsed archive.
 */
export const StreamSheet = React.memo(function StreamSheet(props: StreamSheetProps) {
  const { entities, sheets, activeTrailRoot, savedTrailCounts, remarkCounts } = props;
  const { onOpenEntity, onStackEntity, onHoverSheetId } = props;
  const m = useStreamSheetModel(props);

  const renderRow = React.useCallback(
    (item: StreamEntity, variant: StreamRowVariant) => (
      <StreamEntityRow
        key={item.code}
        item={item}
        variant={variant}
        entities={entities}
        sheets={sheets}
        focusedSheet={m.focusedSheet}
        activeTrailRoot={activeTrailRoot}
        savedTrailCounts={savedTrailCounts}
        remarkCounts={remarkCounts}
        activeCollisionsByCode={m.filters.activeCollisionsByCode}
        batchState={m.batchState}
        query={m.deferredQuery}
        hoveredCodeRef={m.hoveredCodeRef}
        onOpenEntity={onOpenEntity}
        onStackEntity={onStackEntity}
        onHoverSheetId={onHoverSheetId}
      />
    ),
    [
      entities, sheets, m.focusedSheet, activeTrailRoot, savedTrailCounts, remarkCounts,
      m.filters.activeCollisionsByCode, m.batchState, m.deferredQuery, m.hoveredCodeRef,
      onOpenEntity, onStackEntity, onHoverSheetId,
    ],
  );

  return (
    <div className="flex h-full min-h-0 flex-col overflow-hidden">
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

      <div ref={m.streamListRef} data-stream-scroll="true" className="min-h-0 flex-1 overflow-y-auto px-3 py-3 pb-8 space-y-3">
        <StreamSectionsBody
          isQuietDay={m.filters.isQuietDay}
          isLive={m.isLive}
          loadError={m.loadError}
          targetBranch={m.targetBranch}
          totalEntities={entities.length}
          waitingHeaderAction={m.batchSlots.waitingHeaderAction}
          waitingSubbarControls={m.batchSlots.waitingSubbarControls}
          batchControls={m.batchSlots.fallbackBatchControls}
          groups={m.filters.groups}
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

      <StreamBatchApproveBar
        batchState={m.batchState}
        onRefresh={m.handleRefresh}
        submitDecisionsBatch={props.submitDecisionsBatch}
      />
      {(m.mergeDialogOpen || isBunSsr) && (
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
